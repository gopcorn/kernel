// kernel/ratelimit_backend_test.go

package kernel

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type fakeBackend struct {
	calls atomic.Int32
	err   error
	ok    bool
}

func (f *fakeBackend) Take(_ context.Context, _ string, _ float64, _ int) (bool, time.Duration, error) {
	f.calls.Add(1)
	return f.ok, time.Second, f.err
}

func TestRateBackendDecidesAndFailsOverToLocalCounters(t *testing.T) {
	b := &fakeBackend{ok: false}
	e := newMoreEnv(t, WithRateLimits(RateLimits{Default: RateRule{PerSecond: 100, Burst: 100}}), WithRateBackend(b))
	if c, _ := e.do("POST", "/v1/g/who", "", ""); c != 429 || b.calls.Load() != 1 {
		t.Fatalf("the backend says no: %d, calls %d", c, b.calls.Load())
	}
	b.ok = true
	if c, _ := e.do("POST", "/v1/g/who", "", ""); c != 200 {
		t.Fatalf("the backend says yes: %d", c)
	}
	// The backend fails: the local counters decide (burst 100 here, so it passes).
	b.err = errors.New("redis is down")
	if c, _ := e.do("POST", "/v1/g/who", "", ""); c != 200 {
		t.Fatalf("a failed backend must not refuse everyone: %d", c)
	}
}
