package sdktest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

type okRunner struct{}

func (okRunner) Run(ctx context.Context) error { sdk.Ready(ctx); <-ctx.Done(); return nil }

type failRunner struct{}

func (failRunner) Run(context.Context) error { return errors.New("boom") }

func TestStartRunnerReadyAndStop(t *testing.T) {
	run := StartRunner(t, okRunner{})
	run.WaitReady(time.Second)
	if done, _ := run.Returned(); done {
		t.Fatal("still running")
	}
	if err := run.Stop(time.Second); err != nil {
		t.Fatal(err)
	}
	if done, _ := run.Returned(); !done {
		t.Fatal("should have returned")
	}
}

func TestStartRunnerSeesTheError(t *testing.T) {
	run := StartRunner(t, failRunner{})
	if err := run.Stop(time.Second); err == nil || err.Error() != "boom" {
		t.Fatalf("got %v", err)
	}
}
