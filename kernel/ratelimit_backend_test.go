// kernel/ratelimit_backend_test.go

package kernel

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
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

// A failed backend is counted and logged, not just worked around, and a kernel
// set to fail closed answers 503 instead of limiting with its own counters.
func TestRateBackendFailureIsCountedAndCanFailClosed(t *testing.T) {
	b := &fakeBackend{err: errors.New("redis is down")}
	e := newMoreEnv(t, WithRateLimits(RateLimits{Default: RateRule{PerSecond: 100, Burst: 100}}), WithRateBackend(b))
	for i := 0; i < 3; i++ {
		if c, _ := e.do("POST", "/v1/g/who", "", ""); c != 200 {
			t.Fatalf("local counters must decide while the backend is down: %d", c)
		}
	}
	if n := e.k.rateBackendFailures.Load(); n != 3 {
		t.Fatalf("each failed call is counted: %d", n)
	}
	rec := httptest.NewRecorder()
	e.k.prometheus(rec, nil)
	if !strings.Contains(rec.Body.String(), "kernel_rate_backend_failures_total 3") {
		t.Fatalf("the failures show in /metrics:\n%s", rec.Body.String())
	}

	closed := newMoreEnv(t, WithRateLimits(RateLimits{Default: RateRule{PerSecond: 100, Burst: 100}}), WithRateBackend(b), WithRateBackendFailClosed())
	c, body := closed.do("POST", "/v1/g/who", "", "")
	if c != 503 || !strings.Contains(body, "rate_limit_unavailable") {
		t.Fatalf("fail closed: %d %s", c, body)
	}
	// When the backend is back, the same kernel serves again.
	b.err, b.ok = nil, true
	if c, _ := closed.do("POST", "/v1/g/who", "", ""); c != 200 {
		t.Fatalf("after the backend recovers: %d", c)
	}
}
