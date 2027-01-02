// sdk/runner.go: work that runs for as long as the process does.
package sdk

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"
)

// Runner is an optional interface of a Feature. A feature that has it can run
// something indefinitely: pull from a queue the kernel does not know, read a
// websocket, poll an API, run a Temporal worker, call h.Call on a timer.
//
// The kernel starts Run in its own goroutine after every feature's Init has
// finished, and cancels ctx when the program stops, when the kernel drains, and
// when the feature is switched off. Run must then return soon (the kernel waits
// up to the stop timeout, 30 seconds by default, and logs a runner that does
// not). A runner that ignores ctx blocks a clean shutdown.
//
// What Run returns decides what happens next:
//
//   - nil: it stopped on purpose. It is not started again, unless the policy is Always.
//   - an error: it failed. The kernel logs it and starts Run again after a
//     growing pause, unless the policy is Never.
//   - Fatal(err): a failure that a restart cannot fix (bad config, revoked
//     credentials). The kernel logs it, marks the runner failed, and does not restart it.
//   - a panic: treated as an error.
//
// Run can start again, and a restart can repeat the last piece of work, so make
// the work safe to repeat (see sdk.Once). Every kernel instance runs its own
// copy of the runner; code that must run on one instance at a time sets
// RunnerSpec.Exclusive.
type Runner interface {
	Run(ctx context.Context) error
}

// RestartPolicy says when the kernel starts a runner again after Run returned.
type RestartPolicy string

const (
	// OnFailure restarts after an error or a panic (the default).
	OnFailure RestartPolicy = "on_failure"
	// Always restarts also after Run returned nil.
	Always RestartPolicy = "always"
	// Never starts Run once; whatever it returns is final.
	Never RestartPolicy = "never"
)

// Valid reports whether p is one of the three policies or empty (the default).
func (p RestartPolicy) Valid() bool {
	switch p {
	case "", OnFailure, Always, Never:
		return true
	}
	return false
}

// RunnerSpec is optional. A feature that also implements Specer overrides the defaults.
type RunnerSpec struct {
	// Name labels the runner in logs, metrics and the admin API. The default is
	// the feature name.
	Name string
	// Restart overrides the kernel's policy for this runner.
	Restart RestartPolicy
	// StopTimeout overrides how long the kernel waits for Run to return after
	// cancelling its context. Zero means the kernel's setting.
	StopTimeout time.Duration
	// RequireReady makes /readyz say "not ready" until Run has called Ready.
	RequireReady bool
	// Exclusive makes the runner run on one kernel instance at a time. Each
	// instance tries to take the lock "runner:<feature>/<name>" (a Locker: Postgres,
	// Redis or Valkey; in memory for a single process). The holder runs Run; the
	// others show the state "standby" and try again every few seconds, so one of
	// them takes over when the holder stops, crashes or loses the lock. If the
	// holder loses the lock, its context is cancelled.
	//
	// A lock is a lease: for a short time after a network failure two instances
	// can both run. Keep the work safe to repeat.
	Exclusive bool
}

// Specer is implemented by a feature that wants to change its RunnerSpec.
type Specer interface{ RunnerSpec() RunnerSpec }

type readyKey struct{}

// Ready tells the kernel that the runner is serving: it has connected and
// started to work. Call it once from inside Run. It does nothing in a context
// that did not come from a runner supervisor, so Run can be tested on its own.
func Ready(ctx context.Context) {
	if f, ok := ctx.Value(readyKey{}).(func()); ok {
		f()
	}
}

// WithReady returns a context in which Ready calls fn. Supervisors and test
// helpers use it.
func WithReady(ctx context.Context, fn func()) context.Context {
	return context.WithValue(ctx, readyKey{}, fn)
}

type fatalError struct{ err error }

func (f fatalError) Error() string { return f.err.Error() }
func (f fatalError) Unwrap() error { return f.err }

// Fatal marks err as one that a restart cannot fix. Return it from Run: the
// kernel logs it, sets the runner's state to failed, and does not start it again.
func Fatal(err error) error {
	if err == nil {
		return nil
	}
	return fatalError{err}
}

// IsFatal reports whether err was wrapped by Fatal.
func IsFatal(err error) bool {
	var f fatalError
	return errors.As(err, &f)
}

// Every returns a Runner that calls fn every interval, for the life of the
// feature. It waits for fn to finish before the next round, so rounds never
// overlap, and adds up to 10% of random delay to each wait so that several
// kernels do not all fire at once. An error from fn is passed to onError (which
// may be nil) and does not stop the runner. The first call is made at once.
//
//	func (f Feature) Run(ctx context.Context) error {
//		return sdk.Every(time.Minute, f.sweep, nil).Run(ctx)
//	}
func Every(interval time.Duration, fn func(ctx context.Context) error, onError func(error)) Runner {
	return everyRunner{interval, fn, onError}
}

type everyRunner struct {
	interval time.Duration
	fn       func(ctx context.Context) error
	onError  func(error)
}

func (e everyRunner) Run(ctx context.Context) error {
	if e.interval <= 0 {
		return Fatal(errors.New("sdk.Every: the interval must be positive"))
	}
	Ready(ctx)
	for {
		if err := e.fn(ctx); err != nil && e.onError != nil && ctx.Err() == nil {
			e.onError(err)
		}
		wait := e.interval + time.Duration(rand.Int64N(int64(e.interval)/10+1)) // #nosec G404 -- spreads the waits, not a secret
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}
