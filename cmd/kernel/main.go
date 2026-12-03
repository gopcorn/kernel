// cmd/kernel/main.go

// Command kernel is the program you run. It builds a Kernel, starts it and
// serves HTTP until it is told to stop.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gopcorn/kernel/adapters/postgres"
	"github.com/gopcorn/kernel/adapters/redis"
	"github.com/gopcorn/kernel/kernel"
	goredis "github.com/redis/go-redis/v9"
)

// version is set at build time: go build -ldflags "-X main.version=v1.2.3".
var version = "dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "kernel:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("kernel", flag.ContinueOnError)
	addr := fs.String("addr", ":8080", "address to listen on")
	showVersion := fs.Bool("version", false, "print the version and exit")
	socket := fs.String("socket", "", "Unix socket for a features process (empty = in-process features only)")
	expect := fs.Int("expect", 1, "how many features must say hello on the socket before the kernel starts")
	wait := fs.Duration("wait", 30*time.Second, "how long to wait for those features")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		fmt.Println(version)
		return nil
	}

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	adminToken := os.Getenv("KERNEL_ADMIN_TOKEN")
	if adminToken == "" {
		log.Warn("KERNEL_ADMIN_TOKEN is not set; the admin API will refuse everyone")
	}

	// ctx is the program's context: it is cancelled when run returns, which stops the outbox relay.
	ctx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()

	opts := []kernel.Option{
		kernel.WithLogger(log),
		kernel.WithAdminToken(adminToken),
		kernel.WithAuthenticate(authConfig{
			JWTSecret: []byte(os.Getenv("KERNEL_JWT_SECRET")),
			Issuer:    os.Getenv("KERNEL_JWT_ISSUER"),
			UserToken: os.Getenv("KERNEL_USER_TOKEN"),
		}.authenticator()),
	}
	if len(os.Getenv("KERNEL_JWT_SECRET")) > 0 && len(os.Getenv("KERNEL_JWT_SECRET")) < 32 {
		return errors.New("KERNEL_JWT_SECRET must be at least 32 bytes")
	}
	flagsFile := os.Getenv("KERNEL_FLAGS_FILE")
	if flagsFile != "" {
		opts = append(opts, kernel.WithFlagStore(kernel.NewFileFlags(flagsFile)))
	}
	if url := os.Getenv("DATABASE_URL"); url != "" {
		pool, err := postgres.Open(ctx, url, 10)
		if err != nil {
			return fmt.Errorf("postgres: %w", err)
		}
		defer pool.Close()
		store := postgres.New(pool)
		if err := store.SetupOutbox(ctx); err != nil {
			return err
		}
		outbox := postgres.NewOutbox(store, slog.Default())
		go outbox.Run(ctx, time.Second) // stops when ctx is cancelled
		opts = append(opts, kernel.WithStorage(store), kernel.WithBus(outbox))
		if flagsFile == "" { // shared, durable flags are the default with a database
			flags := postgres.NewFlags(store)
			if err := flags.Setup(ctx); err != nil {
				return err
			}
			opts = append(opts, kernel.WithFlagStore(flags))
		}
	}
	if url := os.Getenv("REDIS_URL"); url != "" {
		opt, err := goredis.ParseURL(url)
		if err != nil {
			return fmt.Errorf("redis: %w", err)
		}
		rdb := goredis.NewClient(opt)
		defer rdb.Close()
		opts = append(opts, kernel.WithCache(redis.New(rdb)))
	}
	k := kernel.New(opts...)
	// Features are added here, with k.Use(...), or arrive over the socket.
	if *socket != "" {
		stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		s := &socketServer{k: k, hellos: make(chan remoteFeature, *expect)}
		gs, err := listenSocket(*socket, s, log)
		if err != nil {
			return fmt.Errorf("socket: %w", err)
		}
		defer gs.GracefulStop()
		log.Info("waiting for features", "socket", *socket, "expect", *expect)
		if err := awaitFeatures(stop, k, s, *expect, *wait); err != nil {
			return err
		}
	}
	if err := k.Start(); err != nil {
		return fmt.Errorf("start: %w", err)
	}

	srv := k.Server(*addr)
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("listening", "addr", *addr, "version", version)

	// Wait for Ctrl-C or SIGTERM, then stop accepting and let requests finish.
	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	select {
	case err := <-errc:
		return err
	case <-stop.Done():
	}
	ctx, done := context.WithTimeout(context.Background(), 15*time.Second)
	defer done()
	if err := srv.Shutdown(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("shutdown: %w", err)
	}
	log.Info("stopped")
	return nil
}
