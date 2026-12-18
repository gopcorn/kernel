// sdk/sdktest/runner.go

package sdktest

import (
	"context"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// RunningRunner is a Runner started by StartRunner.
type RunningRunner struct {
	t      testing.TB
	cancel context.CancelFunc
	done   chan error
	ready  chan struct{}
}

// StartRunner runs r.Run in a goroutine with a context that the test can
// cancel. The runner is stopped when the test ends, and the test fails if it
// does not return within 5 seconds of that.
//
//	run := sdktest.StartRunner(t, feature)
//	run.WaitReady(time.Second)
//	... make something happen ...
//	if err := run.Stop(time.Second); err != nil { ... }
func StartRunner(t testing.TB, r sdk.Runner) *RunningRunner {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	rr := &RunningRunner{t: t, cancel: cancel, done: make(chan error, 1), ready: make(chan struct{})}
	var once = make(chan struct{}, 1)
	ctx = sdk.WithReady(ctx, func() {
		select {
		case once <- struct{}{}:
			close(rr.ready)
		default:
		}
	})
	go func() { rr.done <- r.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-rr.done:
			rr.done <- err // keep it for Stop
		case <-time.After(5 * time.Second):
			t.Errorf("the runner did not stop within 5s of its context being cancelled")
		}
	})
	return rr
}

// WaitReady blocks until the runner calls sdk.Ready, and fails the test if it
// does not within d.
func (r *RunningRunner) WaitReady(d time.Duration) {
	r.t.Helper()
	select {
	case <-r.ready:
	case err := <-r.done:
		r.done <- err
		r.t.Fatalf("the runner returned before it was ready: %v", err)
	case <-time.After(d):
		r.t.Fatalf("the runner was not ready after %s", d)
	}
}

// Stop cancels the runner's context and waits up to d for Run to return. It
// returns what Run returned, or an error if it did not return in time.
func (r *RunningRunner) Stop(d time.Duration) error {
	r.t.Helper()
	r.cancel()
	select {
	case err := <-r.done:
		r.done <- err
		return err
	case <-time.After(d):
		r.t.Fatalf("the runner did not stop within %s of its context being cancelled", d)
		return nil
	}
}

// Returned reports, without waiting, whether Run has returned, and what it returned.
func (r *RunningRunner) Returned() (bool, error) {
	select {
	case err := <-r.done:
		r.done <- err
		return true, err
	default:
		return false, nil
	}
}
