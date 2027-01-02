// Package runner supervises the Runners of features: it starts each one, stops
// it on request, restarts it after a failure with a growing pause, and keeps its
// state for the admin API, readiness and metrics.
//
// The kernel uses it for features in its own process, and client.Run for the
// features of a features process. It imports only the sdk.
package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// Config is the runners: section of the config file.
type Config struct {
	Restart     sdk.RestartPolicy `yaml:"restart"`      // on_failure (default), always or never
	BackoffMin  time.Duration     `yaml:"backoff_min"`  // first pause before a restart; default 1s
	BackoffMax  time.Duration     `yaml:"backoff_max"`  // longest pause; default 1m
	StableAfter time.Duration     `yaml:"stable_after"` // a run this long resets the pause; default 1m
	StopTimeout time.Duration     `yaml:"stop_timeout"` // wait after cancelling a runner; default 30s
	LockTTL     time.Duration     `yaml:"lock_ttl"`     // exclusive runners: how long a lock outlives a crashed holder; default 15s
	LockRetry   time.Duration     `yaml:"lock_retry"`   // exclusive runners: how often a standby instance tries to take over; default 3s
	// PerFeature overrides Restart and StopTimeout for one feature.
	PerFeature map[string]Override `yaml:"per_feature"`
}

// Override changes the settings of one feature's runner.
type Override struct {
	Restart     sdk.RestartPolicy `yaml:"restart"`
	StopTimeout time.Duration     `yaml:"stop_timeout"`
}

// Defaults fills in what is empty.
func (c Config) Defaults() Config {
	if c.Restart == "" {
		c.Restart = sdk.OnFailure
	}
	if c.BackoffMin <= 0 {
		c.BackoffMin = time.Second
	}
	if c.BackoffMax <= 0 {
		c.BackoffMax = time.Minute
	}
	if c.StableAfter <= 0 {
		c.StableAfter = time.Minute
	}
	if c.StopTimeout <= 0 {
		c.StopTimeout = 30 * time.Second
	}
	if c.LockTTL <= 0 {
		c.LockTTL = 15 * time.Second
	}
	if c.LockRetry <= 0 {
		c.LockRetry = 3 * time.Second
	}
	return c
}

// Validate checks the values; the config loader calls it.
func (c *Config) Validate() error {
	if !c.Restart.Valid() {
		return fmt.Errorf("restart %q must be on_failure, always or never", c.Restart)
	}
	if c.BackoffMin < 0 || c.BackoffMax < 0 || c.StableAfter < 0 || c.StopTimeout < 0 || c.LockTTL < 0 || c.LockRetry < 0 {
		return errors.New("durations cannot be negative")
	}
	if c.BackoffMin > 0 && c.BackoffMax > 0 && c.BackoffMin > c.BackoffMax {
		return errors.New("backoff_min cannot be longer than backoff_max")
	}
	for name, o := range c.PerFeature {
		if !o.Restart.Valid() {
			return fmt.Errorf("per_feature.%s.restart %q must be on_failure, always or never", name, o.Restart)
		}
		if o.StopTimeout < 0 {
			return fmt.Errorf("per_feature.%s.stop_timeout cannot be negative", name)
		}
	}
	return nil
}

// ApplyEnv lets KERNEL_RUNNERS_RESTART, KERNEL_RUNNERS_BACKOFF_MIN,
// KERNEL_RUNNERS_BACKOFF_MAX, KERNEL_RUNNERS_STABLE_AFTER and
// KERNEL_RUNNERS_STOP_TIMEOUT win over the file.
func (c *Config) ApplyEnv(getenv func(string) string) error {
	if v := getenv("KERNEL_RUNNERS_RESTART"); v != "" {
		c.Restart = sdk.RestartPolicy(v)
	}
	for name, dst := range map[string]*time.Duration{
		"KERNEL_RUNNERS_BACKOFF_MIN": &c.BackoffMin, "KERNEL_RUNNERS_BACKOFF_MAX": &c.BackoffMax,
		"KERNEL_RUNNERS_STABLE_AFTER": &c.StableAfter, "KERNEL_RUNNERS_STOP_TIMEOUT": &c.StopTimeout,
		"KERNEL_RUNNERS_LOCK_TTL": &c.LockTTL, "KERNEL_RUNNERS_LOCK_RETRY": &c.LockRetry,
	} {
		if v := getenv(name); v != "" {
			d, err := time.ParseDuration(v)
			if err != nil {
				return fmt.Errorf("%s %q must be a duration such as 30s", name, v)
			}
			*dst = d
		}
	}
	return c.Validate()
}

// State is where a runner is in its life.
type State string

const (
	Standby    State = "standby"     // an exclusive runner whose lock another instance holds
	Stopped    State = "stopped"     // not running: switched off, finished, or the supervisor stopped
	Running    State = "running"     // Run was entered
	BackingOff State = "backing_off" // Run failed; waiting to start it again
	Stopping   State = "stopping"    // the context was cancelled; waiting for Run to return
	Failed     State = "failed"      // a Fatal error, or an error with policy Never; not restarted
)

// Info is what the admin API shows about one runner.
type Info struct {
	Feature   string    `json:"feature"`
	Name      string    `json:"name"`
	State     State     `json:"state"`
	Ready     bool      `json:"ready"`
	Required  bool      `json:"require_ready,omitempty"`
	Exclusive bool      `json:"exclusive,omitempty"` // runs on one kernel instance at a time
	Restarts  int64     `json:"restarts"`
	LastError string    `json:"last_error,omitempty"`
	LastStart time.Time `json:"last_start,omitempty"`
	Off       bool      `json:"switched_off,omitempty"`
	Process   string    `json:"process,omitempty"` // the features process, when the runner is not in the kernel
}

// Supervisor runs a set of runners.
type Supervisor struct {
	cfg  Config
	log  *slog.Logger
	now  func() time.Time
	poll time.Duration // how often a runner looks at its switch

	locker sdk.Locker

	mu      sync.Mutex
	entries []*entry
	started bool
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// SetLocker sets the lock that exclusive runners use. Call it before Start.
// Without one, an exclusive runner fails at start with an error that says so.
func (s *Supervisor) SetLocker(l sdk.Locker) { s.locker = l }

// New returns a supervisor. log may be nil.
func New(cfg Config, log *slog.Logger) *Supervisor {
	if log == nil {
		log = slog.Default()
	}
	return &Supervisor{cfg: cfg.Defaults(), log: log, now: time.Now, poll: 250 * time.Millisecond}
}

type entry struct {
	feature, name string
	r             sdk.Runner
	policy        sdk.RestartPolicy
	stopTimeout   time.Duration
	require       bool
	exclusive     bool
	enabled       func() bool

	mu   sync.Mutex
	info Info
	done chan struct{}
	runs atomic.Int64
}

// Add registers a runner for a feature. enabled says whether the feature is
// switched on; nil means always. Call it before Start.
func (s *Supervisor) Add(feature string, r sdk.Runner, enabled func() bool) {
	spec := sdk.RunnerSpec{}
	if sp, ok := r.(sdk.Specer); ok {
		spec = sp.RunnerSpec()
	}
	e := &entry{feature: feature, name: spec.Name, r: r, enabled: enabled, require: spec.RequireReady, exclusive: spec.Exclusive, done: make(chan struct{})}
	if e.name == "" {
		e.name = feature
	}
	e.policy = firstPolicy(spec.Restart, s.cfg.PerFeature[feature].Restart, s.cfg.Restart)
	e.stopTimeout = firstDuration(spec.StopTimeout, s.cfg.PerFeature[feature].StopTimeout, s.cfg.StopTimeout)
	e.info = Info{Feature: feature, Name: e.name, State: Stopped, Required: spec.RequireReady, Exclusive: spec.Exclusive}
	if e.enabled == nil {
		e.enabled = func() bool { return true }
	}
	s.mu.Lock()
	s.entries = append(s.entries, e)
	s.mu.Unlock()
}

func firstPolicy(ps ...sdk.RestartPolicy) sdk.RestartPolicy {
	for _, p := range ps {
		if p != "" {
			return p
		}
	}
	return sdk.OnFailure
}

func firstDuration(ds ...time.Duration) time.Duration {
	for _, d := range ds {
		if d > 0 {
			return d
		}
	}
	return 0
}

// Len is the number of runners.
func (s *Supervisor) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

// Start begins every runner, each in its own goroutine. ctx is the parent of
// every runner's context.
func (s *Supervisor) Start(ctx context.Context) {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	ctx, s.cancel = context.WithCancel(ctx)
	entries := append([]*entry(nil), s.entries...)
	s.mu.Unlock()
	for _, e := range entries {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer close(e.done)
			s.supervise(ctx, e)
		}()
	}
}

// Cancel asks every runner to stop and returns at once. Stop waits for them.
func (s *Supervisor) Cancel() {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Stop cancels every runner and waits for them to return, each for at most its
// stop timeout. It returns an error that names the runners that did not stop.
// ctx can shorten the wait.
func (s *Supervisor) Stop(ctx context.Context) error {
	s.mu.Lock()
	cancel := s.cancel
	entries := append([]*entry(nil), s.entries...)
	s.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	var mu sync.Mutex
	var stuck []string
	var wg sync.WaitGroup
	for _, e := range entries {
		wg.Add(1)
		go func() {
			defer wg.Done()
			timeout := e.stopTimeout
			if timeout <= 0 {
				timeout = s.cfg.StopTimeout
			}
			t := time.NewTimer(timeout)
			defer t.Stop()
			select {
			case <-e.done:
			case <-t.C:
				mu.Lock()
				stuck = append(stuck, e.feature+"/"+e.name)
				mu.Unlock()
				s.log.Error("a runner did not stop in time; it still runs", "feature", e.feature, "runner", e.name, "timeout", timeout)
			case <-ctx.Done():
				mu.Lock()
				stuck = append(stuck, e.feature+"/"+e.name)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(stuck) > 0 {
		sort.Strings(stuck)
		return fmt.Errorf("runners that did not stop: %s", strings.Join(stuck, ", "))
	}
	return nil
}

// Infos returns the state of every runner, sorted by feature and name.
func (s *Supervisor) Infos() []Info {
	s.mu.Lock()
	entries := append([]*entry(nil), s.entries...)
	s.mu.Unlock()
	out := make([]Info, 0, len(entries))
	for _, e := range entries {
		e.mu.Lock()
		i := e.info
		e.mu.Unlock()
		out = append(out, i)
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Feature != out[b].Feature {
			return out[a].Feature < out[b].Feature
		}
		return out[a].Name < out[b].Name
	})
	return out
}

// Problems lists what keeps the process from being ready: a runner that failed
// for good, and a runner that must be ready (RequireReady) and is not yet. A
// runner that is switched off, or that is backing off and will try again, is not
// a problem.
func (s *Supervisor) Problems() []string { return ProblemsOf(s.Infos()) }

// ProblemsOf is Problems for any list of states.
func ProblemsOf(infos []Info) []string {
	var out []string
	for _, i := range infos {
		switch {
		case i.Off, i.State == Standby:
		case i.State == Failed:
			out = append(out, i.Feature+"/"+i.Name+": failed: "+i.LastError)
		case i.Required && !i.Ready:
			out = append(out, i.Feature+"/"+i.Name+": not ready")
		}
	}
	return out
}

func (e *entry) set(fn func(*Info)) {
	e.mu.Lock()
	fn(&e.info)
	e.mu.Unlock()
}

// supervise is the life of one runner.
func (s *Supervisor) supervise(parent context.Context, e *entry) {
	log := s.log.With("feature", e.feature, "runner", e.name)
	backoff := s.cfg.BackoffMin
	for {
		// Wait until the feature is switched on.
		for !e.enabled() {
			e.set(func(i *Info) { i.State, i.Off, i.Ready = Stopped, true, false })
			select {
			case <-parent.Done():
				e.set(func(i *Info) { i.State = Stopped })
				return
			case <-time.After(s.poll):
			}
		}
		e.set(func(i *Info) { i.Off = false })
		if parent.Err() != nil {
			e.set(func(i *Info) { i.State = Stopped })
			return
		}

		var lease sdk.Lease
		if e.exclusive {
			var fatal bool
			lease, fatal = s.acquire(parent, e, log)
			if fatal {
				return
			}
			if lease == nil { // the program is stopping, or the feature was switched off
				if parent.Err() != nil {
					e.set(func(i *Info) { i.State, i.Ready = Stopped, false })
					return
				}
				continue
			}
		}

		runCtx, cancel := context.WithCancel(parent)
		var switchedOff, lockLost atomic.Bool
		watch := make(chan struct{})
		var leaseLost <-chan struct{} // nil blocks forever: a runner without a lock never loses one
		if lease != nil {
			leaseLost = lease.Lost()
		}
		go func() { // cancel the run when the feature is switched off or the lock is lost
			defer close(watch)
			t := time.NewTicker(s.poll)
			defer t.Stop()
			for {
				select {
				case <-runCtx.Done():
					return
				case <-leaseLost:
					lockLost.Store(true)
					log.Warn("the lock of an exclusive runner was lost: stopping it")
					cancel()
					return
				case <-t.C:
					if !e.enabled() {
						switchedOff.Store(true)
						log.Info("feature switched off: stopping its runner")
						cancel()
						return
					}
				}
			}
		}()
		ctx := sdk.WithReady(runCtx, func() {
			e.set(func(i *Info) { i.Ready = true })
		})
		started := s.now()
		e.runs.Add(1)
		e.set(func(i *Info) { i.State, i.Ready, i.LastStart = Running, false, started })
		log.Info("runner started")
		err := safeRun(ctx, e.r)
		cancel()
		<-watch
		if lease != nil {
			uctx, ucancel := context.WithTimeout(context.Background(), 5*time.Second)
			if uerr := lease.Unlock(uctx); uerr != nil {
				log.Warn("could not release the lock of an exclusive runner", "err", uerr)
			}
			ucancel()
		}
		ran := s.now().Sub(started)

		switch {
		case parent.Err() != nil: // the program is stopping
			e.set(func(i *Info) { i.State, i.Ready = Stopped, false })
			log.Info("runner stopped")
			return
		case lockLost.Load():
			e.set(func(i *Info) { i.State, i.Ready = Standby, false })
			continue // another instance may hold the lock now: go back to trying
		case switchedOff.Load():
			e.set(func(i *Info) { i.State, i.Ready, i.Off = Stopped, false, true })
			continue // wait to be switched on again
		case err != nil && sdk.IsFatal(err):
			e.set(func(i *Info) { i.State, i.Ready, i.LastError = Failed, false, err.Error() })
			log.Error("runner failed for good; it is not restarted", "err", err)
			return
		case err == nil:
			if e.policy != sdk.Always {
				e.set(func(i *Info) { i.State, i.Ready = Stopped, false })
				log.Info("runner finished")
				return
			}
			log.Info("runner returned; restarting because the policy is always")
		default:
			e.set(func(i *Info) { i.LastError, i.Ready = err.Error(), false })
			if e.policy == sdk.Never {
				e.set(func(i *Info) { i.State = Failed })
				log.Error("runner failed; the restart policy is never", "err", err)
				return
			}
			log.Error("runner failed; it will be started again", "err", err, "after", backoff)
		}
		if ran >= s.cfg.StableAfter {
			backoff = s.cfg.BackoffMin // it was healthy for a while: start the pauses again
		}
		e.set(func(i *Info) { i.State, i.Restarts = BackingOff, i.Restarts+1 })
		pause := jitter(backoff)
		select {
		case <-parent.Done():
			e.set(func(i *Info) { i.State = Stopped })
			return
		case <-time.After(pause):
		}
		if backoff *= 2; backoff > s.cfg.BackoffMax {
			backoff = s.cfg.BackoffMax
		}
	}
}

// acquire waits, in the state standby, until this instance holds the lock of an
// exclusive runner. It returns nil when the program stops or the feature is
// switched off before that, and fatal when the runner cannot work at all.
func (s *Supervisor) acquire(parent context.Context, e *entry, log *slog.Logger) (lease sdk.Lease, fatal bool) {
	if s.locker == nil {
		err := errors.New("an exclusive runner needs a lock: set DATABASE_URL, REDIS_URL or VALKEY_URL (or run one kernel with no lock backend: the in-process lock then applies)")
		e.set(func(i *Info) { i.State, i.Ready, i.LastError = Failed, false, err.Error() })
		log.Error("exclusive runner cannot start", "err", err)
		return nil, true
	}
	name := "runner:" + e.feature + "/" + e.name
	warned := false
	for {
		if !e.enabled() || parent.Err() != nil {
			return nil, false
		}
		ctx, cancel := context.WithTimeout(parent, 5*time.Second)
		ls, ok, err := s.locker.TryLock(ctx, name, s.cfg.LockTTL)
		cancel()
		switch {
		case err != nil:
			if !warned {
				log.Warn("could not try the lock of an exclusive runner; it will try again", "err", err)
				warned = true
			}
			e.set(func(i *Info) { i.State, i.Ready, i.LastError = Standby, false, err.Error() })
		case ok:
			e.set(func(i *Info) { i.LastError = "" })
			log.Info("took the lock of an exclusive runner", "lock", name)
			return ls, false
		default:
			warned = false
			e.set(func(i *Info) { i.State, i.Ready = Standby, false })
		}
		select {
		case <-parent.Done():
			return nil, false
		case <-time.After(jitter(s.cfg.LockRetry)):
		}
	}
}

// jitter returns d plus or minus 20%.
func jitter(d time.Duration) time.Duration {
	f := 0.8 + rand.Float64()*0.4 // #nosec G404 -- spreads retries, not a secret
	return time.Duration(float64(d) * f)
}

func safeRun(ctx context.Context, r sdk.Runner) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("runner panicked: %v", p)
		}
	}()
	return r.Run(ctx)
}

// WritePrometheus makes the supervisor a metrics source: state, ready flag,
// restarts and start time of each runner.
func (s *Supervisor) WritePrometheus(w io.Writer) { WriteMetrics(w, s.Infos()) }

// WriteMetrics writes the runner metrics for the given states. The kernel uses it
// to show its own runners and those that features processes report.
func WriteMetrics(w io.Writer, infos []Info) {
	if len(infos) == 0 {
		return
	}
	var b strings.Builder
	b.WriteString("# HELP kernel_runner_state 1 for the state a runner is in.\n# TYPE kernel_runner_state gauge\n")
	for _, i := range infos {
		for _, st := range []State{Running, Standby, BackingOff, Stopping, Stopped, Failed} {
			v := 0
			if i.State == st {
				v = 1
			}
			fmt.Fprintf(&b, "kernel_runner_state{feature=%q,runner=%q,state=%q} %d\n", i.Feature, i.Name, st, v)
		}
	}
	b.WriteString("# HELP kernel_runner_ready 1 when the runner has called sdk.Ready.\n# TYPE kernel_runner_ready gauge\n")
	for _, i := range infos {
		fmt.Fprintf(&b, "kernel_runner_ready{feature=%q,runner=%q} %d\n", i.Feature, i.Name, b2i(i.Ready))
	}
	b.WriteString("# HELP kernel_runner_restarts_total Times a runner was started again after it returned.\n# TYPE kernel_runner_restarts_total counter\n")
	for _, i := range infos {
		fmt.Fprintf(&b, "kernel_runner_restarts_total{feature=%q,runner=%q} %d\n", i.Feature, i.Name, i.Restarts)
	}
	b.WriteString("# HELP kernel_runner_last_start_timestamp_seconds When the runner was last started.\n# TYPE kernel_runner_last_start_timestamp_seconds gauge\n")
	for _, i := range infos {
		ts := ""
		if !i.LastStart.IsZero() {
			ts = strconv.FormatFloat(float64(i.LastStart.UnixNano())/1e9, 'f', 3, 64)
		} else {
			ts = "0"
		}
		fmt.Fprintf(&b, "kernel_runner_last_start_timestamp_seconds{feature=%q,runner=%q} %s\n", i.Feature, i.Name, ts)
	}
	_, _ = w.Write([]byte(b.String()))
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
