// cmd/kernel/main.go

// Command kernel is the program you run. It builds a Kernel, starts it and
// serves HTTP until it is told to stop.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/gopcorn/kernel/adapters/logging"
	"github.com/gopcorn/kernel/adapters/mariadb"
	"github.com/gopcorn/kernel/adapters/postgres"
	"github.com/gopcorn/kernel/adapters/prometheus"
	"github.com/gopcorn/kernel/adapters/redis"
	"github.com/gopcorn/kernel/adapters/temporalcfg"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk/runner"
)

// version is set at build time: go build -ldflags "-X main.version=v1.2.3".
// It must stay a constant string for -X to work. When it is not set, init (in
// buildversion.go) takes the version of the kernel module that the program was
// built with, which "go install" records.
var version = "dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "kernel:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	// The config comes first: the settings in it supply the defaults of the flags below.
	cfgPath := configPathFromArgs(args)
	cfg, cfgErr := loadConfig(cfgPath, os.Environ())
	if cfgErr == nil {
		if _, err := applySettings(cfg, os.LookupEnv, func(k, v string) error { return os.Setenv(k, v) }, sealedBuild()); err != nil {
			cfgErr = fmt.Errorf("config: %w", err)
		}
	}
	fs := flag.NewFlagSet("kernel", flag.ContinueOnError)
	addr := fs.String("addr", envOr("KERNEL_ADDR", ":8080"), "address to listen on (default: $KERNEL_ADDR or :8080)")
	showVersion := fs.Bool("version", false, "print the version and the hash of the config, and exit")
	fs.String("config", cfgPath, "YAML file with settings, on top of the one compiled into the binary (default: $KERNEL_CONFIG)")
	checkConfig := fs.Bool("check-config", false, "check the config as the kernel would at startup, print ok, and exit")
	printConfig := fs.Bool("print-config", false, "print every config value and the layer it came from (secrets hidden), and exit")
	adminAddr := fs.String("admin-addr", os.Getenv("KERNEL_ADMIN_ADDR"), "address for the admin API and /metrics (default: $KERNEL_ADMIN_ADDR; empty = on the main address)")
	socket := fs.String("socket", os.Getenv("KERNEL_SOCKET"), "Unix socket for a features process (default: $KERNEL_SOCKET; empty = no features process)")
	expect := fs.Int("expect", 0, "how many features must say hello on the socket before the kernel starts (0 = all features of the first features process)")
	wait := fs.Duration("wait", 30*time.Second, "how long to wait for those features")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		if cfgErr != nil {
			fmt.Println(version)
		} else {
			fmt.Printf("%s (config %s)%s\n", version, cfg.Hash(), withoutBatteries())
		}
		return nil
	}
	if cfgErr != nil {
		return cfgErr
	}
	if err := validateConfig(cfg); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if *checkConfig {
		fmt.Printf("config ok (%s)\n", cfg.Hash())
		return nil
	}
	if *printConfig {
		fmt.Printf("# layers, lowest first: %s\n", strings.Join(cfg.Sources(), ", "))
		cfg.Print(os.Stdout, fileSettings...)
		return nil
	}

	if err := applyFileSettings(); err != nil {
		return err
	}
	cert, clientCA, err := tlsSettings(os.Getenv, *adminAddr) // before anything starts, so a mistake stops the kernel at once
	if err != nil {
		return err
	}
	// KERNEL_ENV=production refuses an unsafe setup; any other value leaves things as they were.
	production, err := checkEnvironment(os.Getenv, facts{tls: cert != nil, adminSeparate: *adminAddr != "", socket: *socket, config: configProblems(cfg, os.Getenv)})
	if err != nil {
		return err
	}
	// The logger comes from the log: section and KERNEL_LOG_* variables. With neither it is
	// JSON on stderr at level info, as it always was.
	var logCfg logging.Config
	if err := cfg.Section("log", &logCfg); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if err := logCfg.ApplyEnv(os.Getenv); err != nil {
		return err
	}
	lg, err := logging.New(logCfg, os.Stdout, os.Stderr)
	if err != nil {
		return err
	}
	defer lg.Close()
	logBuf, err := logBufferSize(os.Getenv, production)
	if err != nil {
		return err
	}
	// The buffer wraps the base logger here, so it also keeps the lines logged before the kernel exists.
	buf := kernel.NewLogBuffer(logBuf)
	log := lg.Logger
	if buf != nil {
		log = slog.New(buf.Handler(lg.Handler(), lg.Mask))
		log.Info("log buffer on", "size", logBuf)
	}
	slog.SetDefault(log) // so that the adapters, which log with slog.Default(), follow the same settings
	var audit io.Writer
	if lg.Audit != nil {
		audit = lg.Audit
	}
	hupLogs := make(chan os.Signal, 1) // logrotate moves the file, then sends SIGHUP: write to the new one
	signal.Notify(hupLogs, syscall.SIGHUP)
	go func() {
		for range hupLogs {
			if err := lg.Reopen(); err != nil {
				log.Error("log files were not reopened", "err", err)
			}
		}
	}()
	adminToken := os.Getenv("KERNEL_ADMIN_TOKEN")
	if err := checkAdminToken(adminToken); err != nil {
		return err
	}
	if adminToken == "" {
		log.Warn("KERNEL_ADMIN_TOKEN is not set; the admin API will refuse everyone except the tokens in KERNEL_ADMIN_TOKENS_FILE")
	} else {
		log.Warn("KERNEL_ADMIN_TOKEN is deprecated: it holds every scope and never expires. Use KERNEL_ADMIN_TOKENS_FILE with scoped tokens that expire")
	}

	if production { // limits that an operator did not set get generous defaults; "off" turns one off
		for _, d := range applyProductionDefaults(os.Getenv, os.Setenv) {
			log.Info("production mode: default limit set", "setting", d)
		}
	}

	// ctx is the program's context: it is cancelled when run returns, which stops the outbox relay.
	ctx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()

	// Sign-in comes from KERNEL_AUTH_CONFIG (or the older KERNEL_JWT_* and
	// KERNEL_USER_TOKEN variables); adding a provider needs no code change.
	chain, err := setupAuth(ctx, log, os.Getenv)
	if err != nil {
		return fmt.Errorf("sign-in: %w", err)
	}
	opts := []kernel.Option{
		kernel.WithLogger(log),
		kernel.WithLogBuffers(buf), // dev only; nil in production
		kernel.WithConfig(cfg),
		kernel.WithLogLevel(lg.Level),
		kernel.WithAdminTokens(kernel.AdminToken{Name: "admin", Token: adminToken, Scopes: []string{"*"}}),
		kernel.WithAuthenticate(chain.Authenticate),
		kernel.WithMetrics(chain),
		kernel.WithProtectedHeaders(chain.CredentialHeaders()...), // no op may read an API key or gateway identity
	}
	if production { // no log buffer: GET /admin/logs reads the end of the log file, when there is one
		opts = append(opts, kernel.WithLogFile(logFileSource(logCfg)))
	}
	// Operators can make operations stricter without a release; see https://gopcorn.github.io/security/.
	if path := os.Getenv("KERNEL_POLICY_FILE"); path != "" {
		opts = append(opts, kernel.WithPolicyFile(path))
	}
	if id := os.Getenv("KERNEL_INSTANCE_ID"); id != "" {
		if !kernel.ValidInstanceID(id) {
			return fmt.Errorf("KERNEL_INSTANCE_ID %q must have 1 to 64 letters, digits, . _ : or -", id)
		}
		opts = append(opts, kernel.WithInstanceID(id))
	}
	if list := os.Getenv("KERNEL_TRUSTED_PROXIES"); list != "" {
		nets, err := kernel.ParseTrustedProxies(list)
		if err != nil {
			return fmt.Errorf("KERNEL_TRUSTED_PROXIES: %w", err)
		}
		opts = append(opts, kernel.WithTrustedProxies(nets...))
		log.Info("trusted proxies set: X-Forwarded-For is read from them", "networks", len(nets))
	}
	if opt, err := alertOption(log); err != nil {
		return err
	} else if opt != nil {
		opts = append(opts, opt)
	}
	opsOpts, closeOps, err := operations(ctx, log, adminToken, audit)
	if err != nil {
		return err
	}
	defer closeOps()
	opts = append(opts, opsOpts...)
	flagsFile := os.Getenv("KERNEL_FLAGS_FILE")
	if flagsFile != "" {
		opts = append(opts, kernel.WithFlagStore(kernel.NewFileFlags(flagsFile)))
	}
	var outbox eventOutbox  // set when the storage has an outbox: Postgres, or MariaDB with KERNEL_MARIADB_OUTBOX=on
	var info storageInfo    // what the admin page shows about storage
	var isolation string    // "role", "user" or "shared": how feature SQL is kept apart
	var kref *kernel.Kernel // set after kernel.New, for the admin hooks
	info.features = func() []string {
		if kref == nil {
			return nil
		}
		return kref.FeatureNames()
	}
	chosen := 0
	for _, name := range []string{"DATABASE_URL", "MARIADB_DSN", "SQLITE_DIR", "MONGODB_URI"} {
		if os.Getenv(name) != "" {
			chosen++
		}
	}
	if chosen > 1 {
		return errors.New("set only one storage: DATABASE_URL (Postgres), MARIADB_DSN (MariaDB/MySQL), SQLITE_DIR (SQLite) or MONGODB_URI (MongoDB)")
	}
	if err := setupOtherStorage(ctx, log, flagsFile, &opts); err != nil {
		return err
	}
	if dsn := os.Getenv("MARIADB_DSN"); dsn != "" {
		db, err := mariadb.Open(ctx, dsn, 10)
		if err != nil {
			return fmt.Errorf("mariadb: %w", err)
		}
		defer db.Close()
		store := mariadb.New(db)
		var maOutbox *mariadb.Outbox // set when KERNEL_MARIADB_OUTBOX=on, for the metrics
		info.maria, info.mariaPng, isolation = store, func(c context.Context) error { return db.PingContext(c) }, "shared"
		// Each feature gets its own database user for its SQL, so one feature cannot
		// read the tables of another. The account in MARIADB_DSN needs CREATE USER
		// and GRANT OPTION. KERNEL_MARIADB_SQL=shared runs feature SQL with that
		// account instead, as earlier versions did.
		switch os.Getenv("KERNEL_MARIADB_SQL") {
		case "", "isolated":
			if err := store.IsolateSQL(dsn); err != nil {
				return fmt.Errorf("mariadb: %w", err)
			}
			if host := os.Getenv("KERNEL_MARIADB_USER_HOST"); host != "" {
				if err := store.SetUserHost(host); err != nil {
					return fmt.Errorf("mariadb: KERNEL_MARIADB_USER_HOST: %w", err)
				}
			}
			if secret := os.Getenv("KERNEL_MARIADB_SECRET"); secret != "" {
				if err := store.DerivePasswords([]byte(secret)); err != nil {
					return fmt.Errorf("mariadb: KERNEL_MARIADB_SECRET: %w", err)
				}
			} else {
				log.Warn("the database passwords of the features are stored in plain text in kernel_system.feature_users: set KERNEL_MARIADB_SECRET (32 characters or more) to derive them instead")
			}
			isolation = "user"
			defer store.Close()
		case "shared":
			log.Warn("KERNEL_MARIADB_SQL=shared is deprecated and will be removed in the next major version: the SQL of a feature runs with the kernel account, so features can read each other's tables")
		default:
			return errors.New("KERNEL_MARIADB_SQL must be isolated or shared")
		}
		opts = append(opts, kernel.WithStorage(store),
			kernel.WithReadinessCheck("mariadb", func(ctx context.Context) error { return db.PingContext(ctx) }))
		if flagsFile == "" {
			flags := mariadb.NewFlags(store)
			if err := flags.Setup(ctx); err != nil {
				return err
			}
			opts = append(opts, kernel.WithFlagStore(flags))
		}
		switch v := os.Getenv("KERNEL_MARIADB_OUTBOX"); v {
		case "on":
			// Needs MariaDB 10.6 or newer (FOR UPDATE SKIP LOCKED). Off by default until it has run in your setup.
			if err := store.SetupOutbox(ctx); err != nil {
				return err
			}
			mo := mariadb.NewOutbox(store, slog.Default())
			maOutbox = mo
			outbox = mariaOutbox{mo}
			opts = append(opts, kernel.WithBus(outbox))
		case "", "off":
			log.Warn("MariaDB has no durable outbox unless KERNEL_MARIADB_OUTBOX=on: events use the in-memory bus and can be lost when the process stops")
		default:
			return errors.New("KERNEL_MARIADB_OUTBOX must be on or off")
		}
		opts = append(opts, kernel.WithMetrics(mariadb.NewMetrics(db, maOutbox)))
	}
	if url := os.Getenv("DATABASE_URL"); url != "" {
		pool, err := postgres.Open(ctx, url, 10)
		if err != nil {
			return fmt.Errorf("postgres: %w", err)
		}
		defer pool.Close()
		store := postgres.New(pool)
		info.pg, info.pgPing, isolation = store, func(c context.Context) error { return pool.Ping(c) }, "role"
		if err := store.SetupOutbox(ctx); err != nil {
			return err
		}
		pgo := postgres.NewOutbox(store, slog.Default())
		outbox = pgOutbox{pgo}
		opts = append(opts, kernel.WithMetrics(postgres.NewMetrics(pool, pgo)))
		opts = append(opts, kernel.WithLocker(postgres.NewLocker(pool))) // exclusive runners
		opts = append(opts, kernel.WithStorage(store), kernel.WithBus(outbox),
			kernel.WithReadinessCheck("postgres", func(ctx context.Context) error { return pool.Ping(ctx) }))
		if flagsFile == "" { // shared, durable flags are the default with a database
			flags := postgres.NewFlags(store)
			if err := flags.Setup(ctx); err != nil {
				return err
			}
			opts = append(opts, kernel.WithFlagStore(flags))
		}
	}
	// Valkey speaks the Redis protocol, so one adapter serves both.
	cacheURL := os.Getenv("REDIS_URL")
	if v := os.Getenv("VALKEY_URL"); v != "" {
		if os.Getenv("KERNEL_RATE_LIMIT_SCOPE") == "shared" && cacheURL == "" {
			return errors.New("KERNEL_RATE_LIMIT_SCOPE=shared needs REDIS_URL or VALKEY_URL: the counters live there")
		}
		if cacheURL != "" {
			return errors.New("set only one of REDIS_URL and VALKEY_URL")
		}
		cacheURL = v
	}
	switch v := os.Getenv("KERNEL_CALLBACK_REPLAY"); v {
	case "", "process":
	case "shared":
		if cacheURL == "" {
			return errors.New("KERNEL_CALLBACK_REPLAY=shared needs REDIS_URL or VALKEY_URL: the records of used callback URLs live there")
		}
	default:
		return errors.New("KERNEL_CALLBACK_REPLAY must be process or shared")
	}
	if cacheURL != "" {
		rdb, err := redis.Open(cacheURL)
		if err != nil {
			return fmt.Errorf("cache: %w", err)
		}
		defer rdb.Close()
		opts = append(opts, kernel.WithReadinessCheck("cache", func(ctx context.Context) error { return rdb.Ping(ctx).Err() }))
		if v := os.Getenv("KERNEL_CALLBACK_REPLAY"); v == "shared" { // one record of used callback URLs for all kernels
			opts = append(opts, kernel.WithReplayStore(redis.NewReplayStore(rdb)))
		}
		opts = append(opts, kernel.WithCache(redis.New(rdb)), kernel.WithMetrics(redis.NewMetrics(rdb)))
		if os.Getenv("DATABASE_URL") == "" { // Postgres is the first choice for the lock of an exclusive runner
			opts = append(opts, kernel.WithLocker(redis.NewLocker(rdb)))
		}
		info.cache, info.cacheKind = func(c context.Context) error { return rdb.Ping(c).Err() }, "redis"
		switch scope := os.Getenv("KERNEL_RATE_LIMIT_SCOPE"); scope {
		case "shared":
			opts = append(opts, kernel.WithRateBackend(redis.NewRateLimiter(rdb)))
			switch v := os.Getenv("KERNEL_RATE_LIMIT_ON_FAILURE"); v {
			case "", "local":
			case "closed":
				opts = append(opts, kernel.WithRateBackendFailClosed())
			default:
				return fmt.Errorf("KERNEL_RATE_LIMIT_ON_FAILURE %q must be local or closed", v)
			}
		case "", "process":
		default:
			return errors.New("KERNEL_RATE_LIMIT_SCOPE must be process or shared")
		}
	}
	bus, err := setupEvents(ctx, log, outbox, &opts)
	if err != nil {
		return err
	}
	if bus != nil {
		opts = append(opts, kernel.WithMetrics(bus))
	}
	if bus != nil || outbox != nil {
		opts = append(opts, kernel.WithEventSource(eventSource{outbox: outbox, bus: bus}))
	}
	if bus != nil {
		info.broker = "broker"
	}
	opts = append(opts, kernel.WithStorageInfo(info.status), kernel.WithKeySource(keySource{chain}),
		kernel.WithSecurityFacts(func() kernel.SecurityFacts {
			return kernel.SecurityFacts{TLS: cert != nil, AdminSeparate: *adminAddr != "", ClientCert: clientCA != "",
				SocketPrivate: *socket != "" && runtime.GOOS == "linux", SignIn: os.Getenv("KERNEL_AUTH_CONFIG") != "",
				StorageIsolation: isolation}
		}))
	// Metrics: /metrics is on the admin address; the metrics: section can change its path, add a
	// listener of its own, set the latency buckets, and switch the go_* and process_* metrics.
	var metricsCfg prometheus.Config
	if err := cfg.Section("metrics", &metricsCfg); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if err := metricsCfg.ApplyEnv(os.Getenv); err != nil {
		return err
	}
	opts = append(opts, kernel.WithBuildInfo(version, cfg.Hash()))
	var runnersCfg runner.Config
	if err := cfg.Section("runners", &runnersCfg); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if err := runnersCfg.ApplyEnv(os.Getenv); err != nil {
		return err
	}
	if runnersCfg.StopTimeout == 0 {
		runnersCfg.StopTimeout = 10 * time.Second // inside the shutdown window (the library default is 30s)
	}
	opts = append(opts, kernel.WithRunners(runnersCfg))
	// Temporal: when enabled, the kernel runs the workflows that features declare.
	var temporalCfg temporalcfg.Config
	if err := cfg.Section("temporal", &temporalCfg); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if err := temporalCfg.ApplyEnv(os.Getenv); err != nil {
		return err
	}
	if temporalCfg.Enabled {
		if err := setupTemporal(temporalCfg, log, &opts); err != nil {
			return err
		}
		if !temporalCfg.TLS.Enabled { // production mode refuses this (see configProblems)
			log.Warn("the connection to Temporal is not encrypted: set temporal.tls.enabled")
		}
	}
	if !metricsCfg.On() {
		opts = append(opts, kernel.WithoutMetrics())
	} else {
		if metricsCfg.Path != "" {
			opts = append(opts, kernel.WithMetricsPath(metricsCfg.Path))
		}
		if len(metricsCfg.Buckets) > 0 {
			opts = append(opts, kernel.WithLatencyBuckets(metricsCfg.Buckets...))
		}
		if metricsCfg.RuntimeOn() {
			opts = append(opts, kernel.WithMetrics(prometheus.New(prometheus.Options{Runtime: true})))
		}
	}
	k := kernel.New(opts...)
	kref = k
	// SIGHUP reads the secrets of the guards again (NAME_FILE variables), so that a
	// secret can change without a restart. Sign-in keys and certificates have their own reload on SIGHUP.
	hupSecrets := make(chan os.Signal, 1)
	signal.Notify(hupSecrets, syscall.SIGHUP)
	go func() {
		for range hupSecrets {
			if err := k.ReloadSecrets(); err != nil {
				log.Error("secrets were not reloaded; the old ones stay in use", "err", err)
			} else {
				log.Info("guard secrets reloaded")
			}
		}
	}()
	// Features are added here, with k.Use(...), or arrive over the socket.
	if *socket != "" {
		stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		s := &socketServer{k: k, hellos: make(chan remoteFeature, max(*expect, 64))}
		if path := os.Getenv("KERNEL_SOCKET_TOKEN_FILE"); path != "" {
			if s.secret, err = loadSocketSecret(path); err != nil {
				return err
			}
		}
		uids, err := parseUIDs(os.Getenv("KERNEL_SOCKET_UIDS"))
		if err != nil {
			return err
		}
		gs, err := listenSocket(*socket, s, log, uids...)
		if err != nil {
			return fmt.Errorf("socket: %w", err)
		}
		defer gs.GracefulStop()
		k.AddReadinessCheck("features", s.checkReachable)
		log.Info("waiting for features", "socket", *socket, "expect", *expect)
		if err := awaitFeatures(stop, k, s, *expect, *wait); err != nil {
			return err
		}
	}
	if err := k.Start(); err != nil {
		return fmt.Errorf("start: %w", err)
	}

	var servers []*http.Server
	if *adminAddr != "" {
		servers = append(servers, k.PublicServer(*addr), k.AdminServer(*adminAddr))
	} else {
		servers = append(servers, k.Server(*addr))
	}
	if metricsCfg.On() && metricsCfg.Address != "" {
		servers = append(servers, k.MetricsServer(metricsCfg.Address))
	}
	if cert != nil {
		for n, srv := range servers {
			ca := ""
			if *adminAddr != "" && n == 1 { // only the admin listener asks for a client certificate
				ca = clientCA
			}
			if srv.TLSConfig, err = serverTLS(cert, ca); err != nil {
				return err
			}
		}
		hup := make(chan os.Signal, 1)
		signal.Notify(hup, syscall.SIGHUP)
		go reloadOnHUP(cert, hup, log)
	}
	errc := make(chan error, len(servers))
	for _, srv := range servers {
		go func(srv *http.Server) {
			if cert != nil {
				errc <- srv.ListenAndServeTLS("", "")
			} else {
				errc <- srv.ListenAndServe()
			}
		}(srv)
	}
	log.Info("listening", "addr", *addr, "admin_addr", *adminAddr, "tls", cert != nil, "version", version)
	if cert == nil {
		log.Warn("the kernel serves plain HTTP: put TLS in front of it, or set KERNEL_TLS_CERT and KERNEL_TLS_KEY")
	}

	// Wait for Ctrl-C or SIGTERM, then stop accepting and let requests finish.
	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	select {
	case err := <-errc:
		return err
	case <-stop.Done():
	}
	// Drain: report not ready so the load balancer stops sending new work, wait
	// for it to notice, then stop accepting and let running requests finish.
	k.Drain()
	delay := 5 * time.Second
	if v := os.Getenv("KERNEL_DRAIN_DELAY"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			log.Warn("KERNEL_DRAIN_DELAY is not a duration; using 5s", "value", v)
		} else {
			delay = d
		}
	}
	log.Info("draining", "delay", delay)
	time.Sleep(delay)
	ctx, done := context.WithTimeout(context.Background(), 15*time.Second)
	defer done()
	for _, srv := range servers {
		if err := srv.Shutdown(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("shutdown: %w", err)
		}
	}
	// Runners were asked to stop when the drain began; wait for them.
	if err := k.StopRunners(ctx); err != nil {
		log.Error("shutdown", "err", err)
	}
	log.Info("stopped")
	return nil
}

// withoutBatteries says which batteries were left out of this binary with
// -tags without_NAME, as " without: kafka, otel", or "" when none were.
func withoutBatteries() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	var out []string
	for _, st := range bi.Settings {
		if st.Key != "-tags" {
			continue
		}
		for _, tag := range strings.Split(st.Value, ",") {
			if name, ok := strings.CutPrefix(strings.TrimSpace(tag), "without_"); ok {
				out = append(out, name)
			}
		}
	}
	if len(out) == 0 {
		return ""
	}
	sort.Strings(out)
	return " without: " + strings.Join(out, ", ")
}
