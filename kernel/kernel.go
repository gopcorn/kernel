// kernel/kernel.go

// Package kernel routes every call to a feature operation, in a fixed order of checks.
package kernel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gopcorn/kernel/kernel/config"
	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/memory"
	"github.com/gopcorn/kernel/sdk/runner"
)

// entry is what the kernel keeps about one feature.
type entry struct {
	ops        map[string]sdk.Op       // filled during startup, never changed afterwards
	spaces     map[string]sdk.KeySpace // the cache key spaces the feature declared
	migrations fs.FS                   // the feature's SQL files; nil if it has none
	version    string                  // from sdk.Versioned, or ""
	generation int                     // 1 when loaded; Replace adds one each time
	meta       map[string]string       // from the optional Meta method of the feature, for example "process"
	guarded    map[string]guardedOp    // ops that read headers or have guards
}

// guardedOp is what the kernel prepared for an op's headers and guards.
type guardedOp struct {
	read    []string     // every header the op or its guards read, canonical
	forward []string     // the headers a features process may receive
	guards  []*liveGuard // ready to run: secrets already read; ReloadSecrets can replace each one
	sees    [][]string   // for each guard, the headers it may see
}

// Kernel holds the loaded features and the limits Dispatch applies.
type Kernel struct {
	trustedProxies []netip.Prefix // see WithTrustedProxies
	instanceID     string         // see WithInstanceID; the host name when not set
	hostname       string
	features       map[string]*entry
	featMu         sync.RWMutex // features changes only in load and Replace; every read takes the read lock
	timeoutNs      atomic.Int64 // the handler timeout; the admin API can change it (see limits.go)
	maxBody        int
	enabled        func(feature string) bool // New points this at the flag store; tests may replace it
	log            *slog.Logger

	flags       FlagStore       // where flags are saved
	flagMu      sync.RWMutex    // guards flagState
	flagState   map[string]bool // feature name -> on or off; a feature with no entry is on
	adminTokens []AdminToken    // scoped admin credentials (see WithAdminTokens)
	auditSink   AuditSink       // nil means "write to the log"
	authn       Authenticate    // decides who is calling; the default says "anonymous"
	mux         *http.ServeMux  // everything: Handler
	publicMux   *http.ServeMux  // operations, /healthz, /readyz: PublicHandler
	adminMux    *http.ServeMux  // /admin/*, /metrics, /healthz: AdminHandler

	// Until phases 8 and 9, every feature shares these in-memory adapters.
	storage Storage
	cache   sdk.Cache
	bus     sdk.Bus

	subMu sync.Mutex
	subs  map[string]*subscription // feature and topic -> its current handlers

	replaceMu sync.Mutex // Replace runs one at a time

	recent              auditRing            // the last audit events, for the admin page
	stream              streamHub            // the readers of GET /admin/stream
	adminUse            adminUse             // last use and revocation of admin tokens, failed sign-ins
	rateBackend         RateBackend          // shared counters for the rate limits; nil means local counters
	replay              ReplayStore          // makes signed callback URLs work once
	alerts              alertSet             // rules from WithAlerts, for /admin/alerts
	failed              failures             // the last failed calls, for /admin/failures
	calls               callGraph            // feature-to-feature calls, for /admin/calls
	scoped              scopedCalls          // calls between features to operations that require scopes
	rateFailClosed      bool                 // a failed rate backend answers 503 instead of using local counters
	rateBackendFailures atomic.Int64         // calls that could not reach the rate backend
	rateFailLogged      atomic.Int64         // when the last such failure was logged, in Unix nanoseconds
	lock                adminLock            // blocks an address after repeated failed admin sign-ins
	events              EventSource          // set by WithEventSource
	storInfo            StorageInfoFunc      // set by WithStorageInfo
	keys                KeySource            // set by WithKeySource
	secFacts            func() SecurityFacts // set by WithSecurityFacts

	providers map[reflect.Type]provider  // typed services, by interface type
	edges     map[string]map[string]bool // consumer feature -> features it requires

	metrics        *metrics // call counts, see metrics.go
	samples        *sampler // the short history, see timeseries.go
	samplerOnce    sync.Once
	sampleStop     chan struct{}
	sampleStopOnce sync.Once
	startedAt      time.Time
	metricSources  []MetricsSource // extra lines for /metrics (WithMetrics)
	metricsPath    string          // where /metrics is served; WithMetricsPath
	metricsOff     bool            // WithoutMetrics
	build          buildInfo       // WithBuildInfo
	dupMu          sync.Mutex
	dupWarned      map[string]bool // metric names already reported as repeated
	inFlight       atomic.Int64    // requests running now
	maxInFlight    atomic.Int64    // 0 means no limit; see WithMaxInFlight

	sealed bool // true once Start has loaded every feature

	locker       sdk.Locker    // WithLocker
	localLock    bool          // no WithLocker: the lock is in this process
	runnerCfg    runner.Config // WithRunners
	runnerFeat   []sdk.Runner  // features that are Runners, collected by load
	runnerName   []string
	runners      *runner.Supervisor         // set by Start
	workflows    sdk.WorkflowEngine         // WithWorkflows
	remoteWF     map[string]WorkflowControl // engines of features processes, by process
	wfMu         sync.Mutex
	wfDecls      []sdk.WorkflowDecl // declared by features in Init
	remoteMu     sync.Mutex
	remote       map[string]remoteReport             // runner reports of features processes, by process
	logBufSize   int                                 // WithLogBuffer; 0 means no buffer
	logBufShared bool                                // WithLogBuffers: the logger is already wrapped
	logBuf       *logRing                            // the buffer, when it is on
	logMask      func([]string, slog.Attr) slog.Attr // WithLogMask
	logFile      *logFileReader                      // WithLogFile; nil means no file backend
	logLevel     *slog.LevelVar                      // WithLogLevel; nil means the level cannot be changed while running
	cfg          *config.Config                      // WithConfig; nil means every feature gets the zero value of its config

	tenantFlags map[string]map[string]bool // feature -> tenant -> on; guarded by flagMu
	opsOff      map[string]bool            // "feature.op" -> switched off; guarded by flagMu
	rollout     map[string]int             // feature -> percent of callers; guarded by flagMu

	now        func() time.Time            // the clock; tests replace it
	getenv     func(string) (string, bool) // where guard secrets are read; os.LookupEnv
	policyPath string                      // WithPolicyFile; "" means no policy
	policy     atomic.Pointer[policyState] // nil until a policy is loaded
	policyMu   sync.Mutex                  // one policy reload at a time
	protected  map[string]bool             // headers sign-in uses (WithProtectedHeaders)
	limiter    atomic.Pointer[limiter]     // nil means no rate limiting; the admin API can replace it
	breakers   *breakerSet                 // nil means no circuit breakers
	tracer     Tracer                      // never nil: a no-op unless WithTracer
	checks     []namedCheck                // readiness checks
	ready      atomic.Bool                 // true once Start has finished
	draining   atomic.Bool                 // true after Drain
}

// Option changes one setting of a new Kernel.
type Option func(*Kernel)

// WithTimeout sets how long one handler may run.
func WithTimeout(d time.Duration) Option { return func(k *Kernel) { k.timeoutNs.Store(int64(d)) } }

// WithMaxBody sets the largest request body, in bytes.
func WithMaxBody(n int) Option { return func(k *Kernel) { k.maxBody = n } }

// WithLogger sets the logger. The default is slog.Default().
func WithLogger(l *slog.Logger) Option { return func(k *Kernel) { k.log = l } }

// WithFlagStore sets where feature flags are saved. The default is in memory.
func WithFlagStore(s FlagStore) Option { return func(k *Kernel) { k.flags = s } }

// WithAuthenticate sets the function that works out who is calling.
func WithAuthenticate(a Authenticate) Option { return func(k *Kernel) { k.authn = a } }

// MetricsSource adds its own lines to GET /metrics, in the Prometheus text
// format. auth.Chain is one: it reports sign-ins per provider.
type MetricsSource interface {
	WritePrometheus(w io.Writer)
}

// WithMetrics adds sources whose metrics GET /metrics also shows.
func WithMetrics(sources ...MetricsSource) Option {
	return func(k *Kernel) { k.metricSources = append(k.metricSources, sources...) }
}

// WithLocker sets the lock that exclusive runners use to run on one kernel
// instance at a time: adapters/postgres.NewLocker or adapters/redis.NewLocker.
// Without it the kernel uses an in-process lock, which only keeps one runner
// per process.
func WithLocker(l sdk.Locker) Option { return func(k *Kernel) { k.locker = l } }

// WithRunners sets how the kernel restarts the Runners of features: the
// restart policy, the pauses between starts and the stop timeout. See the
// runners: section of the config.
func WithRunners(c runner.Config) Option { return func(k *Kernel) { k.runnerCfg = c } }

// WithConfig gives the kernel the loaded config. Each feature reads its own
// part with Host.Config (the section features.<name>).
func WithConfig(c *config.Config) Option { return func(k *Kernel) { k.cfg = c } }

// WithLatencyBuckets sets the bounds, in seconds, of the histogram
// kernel_request_duration_seconds. They must be positive and ascending. Call it
// before any request is served.
func WithLatencyBuckets(bounds ...float64) Option {
	return func(k *Kernel) {
		if len(bounds) > 0 {
			k.metrics = newMetrics(append([]float64(nil), bounds...))
		}
	}
}

// ValidBuckets checks bounds for WithLatencyBuckets: at least one, all positive, ascending.
func ValidBuckets(bounds []float64) error {
	if len(bounds) == 0 {
		return fmt.Errorf("buckets: give at least one bound")
	}
	prev := 0.0
	for _, b := range bounds {
		if b <= prev {
			return fmt.Errorf("buckets: bounds must be positive and ascending, got %g after %g", b, prev)
		}
		prev = b
	}
	return nil
}

// WithMetricsPath serves /metrics at another path, for example "/-/metrics".
func WithMetricsPath(path string) Option { return func(k *Kernel) { k.metricsPath = path } }

// WithoutMetrics turns the metrics endpoint off.
func WithoutMetrics() Option { return func(k *Kernel) { k.metricsOff = true } }

type buildInfo struct{ version, config string }

// WithInstanceID names this kernel among several that run side by side. It shows in
// /admin/info and as the instance label of kernel_build_info, so a fleet
// dashboard or a log search can tell the kernels apart. Without it the name is
// the host name, which is unique for each pod or machine. See ValidInstanceID.
func WithInstanceID(id string) Option { return func(k *Kernel) { k.instanceID = id } }

var instanceIDRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)

// ValidInstanceID reports whether id is a good instance id: 1 to 64 letters, digits and . _ : -
func ValidInstanceID(id string) bool { return instanceIDRE.MatchString(id) }

// WithBuildInfo adds kernel_build_info, so that a dashboard shows which version
// and which config hash each kernel runs.
func WithBuildInfo(version, configHash string) Option {
	// A release tag is "kernel/v1.2.3"; the version is "v1.2.3".
	version = strings.TrimPrefix(version, "kernel/")
	return func(k *Kernel) { k.build = buildInfo{version, configHash} }
}

// MetricsHandler serves only the metrics, with the same admin token check
// (scope metrics) as /metrics on the admin address. Put it on its own listener
// when the scraper should not reach the rest of the admin API.
func (k *Kernel) MetricsHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+k.metricsRoute(), k.adminOnly("metrics", k.prometheus))
	return mux
}

// MetricsServer is like AdminServer, but it serves only the metrics.
func (k *Kernel) MetricsServer(addr string) *http.Server {
	return k.serverFor(addr, k.MetricsHandler())
}

func (k *Kernel) metricsRoute() string {
	if k.metricsPath == "" {
		return "/metrics"
	}
	return k.metricsPath
}

// WithMaxInFlight limits how many HTTP requests run at once. Beyond that the
// kernel answers 503 straight away instead of queueing without end.
func WithMaxInFlight(n int) Option {
	return func(k *Kernel) { k.maxInFlight.Store(int64(n)) }
}

// New builds a Kernel. Defaults: 10 second timeout, 1 MiB body, every feature on.
func New(opts ...Option) *Kernel {
	k := &Kernel{
		features:  map[string]*entry{},
		subs:      map[string]*subscription{},
		metrics:   newMetrics(nil),
		providers: map[reflect.Type]provider{},
		edges:     map[string]map[string]bool{},
		maxBody:   1 << 20,
		log:       slog.Default(),
		storage:   &memoryStorage{},
		cache:     memory.NewCache(time.Now),
		bus:       memory.NewBus(),

		now:         time.Now,
		startedAt:   time.Now(),
		getenv:      LookupSecret,
		protected:   map[string]bool{"Authorization": true, "Cookie": true, "Proxy-Authorization": true},
		tracer:      noopTracer{},
		tenantFlags: map[string]map[string]bool{},
		opsOff:      map[string]bool{},
		rollout:     map[string]int{},
		flags:       NewMemoryFlags(),
		flagState:   map[string]bool{},
		authn:       func(*http.Request) sdk.Caller { return sdk.Caller{} },
		mux:         http.NewServeMux(),
		publicMux:   http.NewServeMux(),
		adminMux:    http.NewServeMux(),
	}
	k.timeoutNs.Store(int64(10 * time.Second))
	k.enabled = k.flagEnabled
	for _, opt := range opts {
		opt(k)
	}
	k.hostname, _ = os.Hostname()
	if k.instanceID == "" {
		k.instanceID = k.hostname
	}
	if !ValidInstanceID(k.instanceID) { // a host name with odd characters, or no host name at all
		var b [4]byte
		_, _ = rand.Read(b[:])
		k.instanceID = "kernel-" + hex.EncodeToString(b[:])
	}
	k.log = slog.New(requestIDHandler{k.log.Handler(), k.traceID}) // every log line carries the request ID, and the trace ID when there is one
	if k.logBufSize > 0 && !k.logBufShared {
		k.logBuf = newLogRing(k.logBufSize)
		k.log = slog.New(&logBufHandler{inner: k.log.Handler(), ring: k.logBuf, mask: k.logMask, trace: k.traceID})
		k.log.Info("log buffer on", "size", k.logBufSize)
	}
	if k.replay == nil {
		k.replay = newMemoryReplay(k.now)
	}
	if k.locker == nil {
		k.locker, k.localLock = memory.NewLocker(), true
	}
	k.metricSources = append(k.metricSources, runnerMetrics{k})
	k.routes()
	return k
}

// Handler is the kernel's HTTP surface. Phase 5 puts the admin API on it.
func (k *Kernel) Handler() http.Handler { return k.mux }

// PublicHandler serves the operations (/v1/...), /healthz and /readyz, and
// nothing else. Use it with AdminHandler on another listener, so that the admin
// API and /metrics are not on the public port.
func (k *Kernel) PublicHandler() http.Handler { return k.publicMux }

// AdminHandler serves the admin API (/admin/...), /metrics and
// /healthz, and nothing else.
func (k *Kernel) AdminHandler() http.Handler { return k.adminMux }

// route registers a URL on the combined handler and on one of the two
// split handlers.
func (k *Kernel) route(split *http.ServeMux, pattern string, h http.HandlerFunc) {
	k.mux.HandleFunc(pattern, h)
	split.HandleFunc(pattern, h)
}

// routes registers every URL the kernel answers.
func (k *Kernel) routes() {
	adm, pub := k.adminMux, k.publicMux
	k.route(adm, "GET /admin/features", k.adminOnly("read", k.listFeatures))
	k.route(adm, "PUT /admin/features/{name}", k.adminOnly("flags:write", k.setFeature))
	k.route(adm, "GET /admin/alerts", k.adminOnly("read", k.showAlerts))
	k.route(adm, "GET /admin/failures", k.adminOnly("read", k.showFailures))
	k.route(adm, "GET /admin/stream", k.adminOnly("read", k.streamAdmin))
	k.route(adm, "GET /admin/calls", k.adminOnly("read", k.showCalls))
	k.route(adm, "PUT /admin/operations/{feature}/{op}", k.adminOnly("flags:write", k.setOperation))
	k.route(adm, "PUT /admin/features/{name}/tenants/{tenant}", k.adminOnly("flags:write", k.setTenantFlag))
	k.route(adm, "GET /admin/info", k.adminOnly("read", k.info))
	k.route(adm, "GET /admin/catalog", k.adminOnly("read", k.catalog))
	k.route(adm, "GET /admin/policy", k.adminOnly("read", k.showPolicy))
	k.route(adm, "GET /admin/whoami", k.whoami)
	k.route(adm, "POST /admin/policy/reload", k.adminOnly("policy:write", k.reloadPolicy))
	if !k.metricsOff {
		k.route(adm, "GET "+k.metricsRoute(), k.adminOnly("metrics", k.prometheus))
	}
	k.route(adm, "GET /admin/processes", k.adminOnly("read", k.listProcesses))
	k.route(adm, "GET /admin/audit", k.adminOnly("read", k.showAudit))
	k.route(adm, "GET /admin/events", k.adminOnly("read", k.showEvents))
	k.route(adm, "POST /admin/events/replay", k.adminOnly("events:write", k.replayEvents))
	k.route(adm, "GET /admin/storage", k.adminOnly("read", k.showStorage))
	k.route(adm, "GET /admin/security", k.adminOnly("read", k.showSecurity))
	k.route(adm, "GET /admin/tokens", k.adminOnly("tokens:read", k.listTokens))
	k.route(adm, "POST /admin/tokens/{name}/revoke", k.adminOnly("tokens:write", k.revokeToken))
	k.route(adm, "GET /admin/keys", k.adminOnly("keys:read", k.listKeys))
	k.route(adm, "POST /admin/keys/{name}/revoke", k.adminOnly("keys:write", k.revokeKey))
	k.route(adm, "GET /admin/limits", k.adminOnly("read", k.showLimits))
	k.route(adm, "PUT /admin/limits", k.adminOnly("limits:write", k.setLimits))
	k.route(adm, "GET /admin/metrics", k.adminOnly("metrics", k.showMetrics))
	k.route(adm, "GET /admin/timeseries", k.adminOnly("metrics", k.showTimeSeries))
	k.route(adm, "GET /admin/workflows", k.adminOnly("workflows:read", k.listWorkflows))
	k.route(adm, "GET /admin/workflows/{id}", k.adminOnly("workflows:read", k.describeWorkflow))
	k.route(adm, "POST /admin/workflows/{id}/signal/{name}", k.adminOnly("workflows:write", k.signalWorkflow))
	k.route(adm, "POST /admin/workflows/{id}/terminate", k.adminOnly("workflows:write", k.terminateWorkflow))
	k.route(adm, "GET /admin/runners", k.adminOnly("runners:read", k.listRunners))
	k.route(adm, "GET /admin/log-level", k.adminOnly("read", k.showLogLevel))
	k.route(adm, "GET /admin/logs", k.adminOnly("log:read", k.showLogs))
	k.route(adm, "PUT /admin/log-level", k.adminOnly("log:write", k.setLogLevel))
	k.route(pub, "POST /v1/{feature}/{op}", k.serveOp)
	// Health checks are on both: a load balancer uses the public port, and an
	// operator who reaches only the admin port still sees them.
	k.mux.HandleFunc("GET /healthz", k.healthz)
	k.mux.HandleFunc("GET /readyz", k.readyz)
	pub.HandleFunc("GET /healthz", k.healthz)
	pub.HandleFunc("GET /readyz", k.readyz)
	adm.HandleFunc("GET /healthz", k.healthz)
	adm.HandleFunc("GET /readyz", k.readyz)
}

// Use loads one feature. Tests call it directly; Start loads every registered
// feature together. Any mistake becomes an error that names the feature.
func (k *Kernel) Use(f sdk.Feature) error {
	if k.sealed {
		return fmt.Errorf("feature %s: cannot load after Start", f.Name())
	}
	return k.load(f)
}

// Start loads every feature that registered itself with sdk.Register, in name
// order, then seals the kernel: after this nothing writes to k.features again.
func (k *Kernel) Start() error {
	if err := k.LoadFlags(context.Background()); err != nil {
		return fmt.Errorf("load flags: %w", err)
	}
	if err := k.load(sdk.Registered()...); err != nil {
		return err
	}
	if k.policyPath != "" { // after every feature is loaded, so unknown operations are caught
		if _, err := k.loadPolicy(); err != nil {
			return err
		}
	}
	if err := k.prepareStorage(context.Background()); err != nil {
		return err
	}
	k.sealed = true
	if err := k.startWorkflows(); err != nil {
		return err
	}
	k.startRunners()
	k.startSampler()
	k.ready.Store(true)
	return nil
}

// load runs the two passes. Pass one lets every feature say what it provides.
// Pass two calls Init, so a Require inside any Init finds its provider
// whatever the name order. If anything fails, none of these features stay loaded.
func (k *Kernel) load(fs ...sdk.Feature) (err error) {
	hosts := make([]*scopedHost, 0, len(fs))
	defer func() {
		if err != nil {
			for _, h := range hosts {
				k.forget(h.name)
			}
		}
	}()

	for _, f := range fs {
		name := f.Name()
		if k.feature(name) != nil {
			return fmt.Errorf("feature %s: loaded twice", name)
		}
		e := &entry{ops: map[string]sdk.Op{}, spaces: map[string]sdk.KeySpace{}, guarded: map[string]guardedOp{}}
		if v, ok := f.(sdk.Versioned); ok {
			e.version = v.Version()
		}
		e.generation, e.meta = 1, metaOf(f)
		k.featMu.Lock()
		k.features[name] = e
		k.featMu.Unlock()
		h := newScopedHost(k, name, e)
		hosts = append(hosts, h)

		if p, ok := f.(sdk.Provides); ok {
			if err := guarded(name, "provide", func() error { return p.Provide(h) }); err != nil {
				return err
			}
		}
	}
	for i, f := range fs {
		h := hosts[i]
		if err := guarded(h.name, "init", func() error { return f.Init(h) }); err != nil {
			return err
		}
	}
	if err := k.checkCycles(); err != nil {
		return err
	}
	for _, f := range fs {
		if r, ok := f.(sdk.Runner); ok {
			k.runnerFeat = append(k.runnerFeat, r)
			k.runnerName = append(k.runnerName, f.Name())
		}
	}
	return nil
}

// guarded runs fn. A panic (a duplicate operation, a Require nobody
// provides) becomes an ordinary error naming the feature and the step.
func guarded(feature, step string, fn func() error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("feature %s: %s: %v", feature, step, p)
		}
	}()
	if err := fn(); err != nil {
		return fmt.Errorf("feature %s: %s: %w", feature, step, err)
	}
	return nil
}
