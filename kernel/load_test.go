// kernel/load_test.go

package kernel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// hammer sends total requests from workers concurrent clients and counts the
// statuses it gets back.
func hammer(t *testing.T, url string, workers, total int) (counts map[int]int, elapsed time.Duration) {
	t.Helper()
	counts = map[int]int{}
	var mu sync.Mutex
	var next atomic.Int64
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: workers}}
	start := time.Now()
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for next.Add(1) <= int64(total) {
				res, err := client.Post(url, "application/json", strings.NewReader("{}"))
				if err != nil {
					t.Error(err)
					return
				}
				res.Body.Close()
				mu.Lock()
				counts[res.StatusCode]++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return counts, time.Since(start)
}

// Checkpoint for the operations work: under real concurrent load the rate
// limiter lets through no more than its budget, and the circuit breaker stops
// a failing feature from being called while still answering instantly.
func TestLoadRateLimitHoldsUnderConcurrency(t *testing.T) {
	const rate, burst = 200, 50
	var ran atomic.Int64
	k := New(WithLogger(quiet), WithRateLimits(RateLimits{Default: RateRule{PerSecond: rate, Burst: burst}}))
	k.add("echo", sdk.Op{Name: "say", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response {
		ran.Add(1)
		return sdk.Response{Status: 200}
	}})
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()

	counts, elapsed := hammer(t, srv.URL+"/v1/echo/say", 64, 5000)
	allowed := counts[200]
	budget := burst + int(rate*elapsed.Seconds()) + 20 // generous slack for scheduling
	if allowed > budget {
		t.Fatalf("limiter let %d through in %s, budget %d (burst %d + %d/s)", allowed, elapsed, budget, burst, rate)
	}
	if counts[429] < 1000 {
		t.Fatalf("expected most of 5000 requests to be refused, got %v", counts)
	}
	if int(ran.Load()) != allowed {
		t.Fatalf("handler ran %d times but %d requests were allowed", ran.Load(), allowed)
	}
	t.Logf("5000 requests in %s: %d allowed, %d limited (budget %d)", elapsed.Round(time.Millisecond), allowed, counts[429], budget)
}

func TestLoadBreakerShieldsAFailingFeature(t *testing.T) {
	var ran atomic.Int64
	k := New(WithLogger(quiet), WithCircuitBreaker(CircuitBreaker{Window: 20, MinRequests: 10, FailureRatio: 0.5, Cooldown: time.Hour}))
	k.add("pay", sdk.Op{Name: "charge", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response {
		ran.Add(1)
		time.Sleep(2 * time.Millisecond) // a slow failure ties up workers when unprotected
		return sdk.Fail(500, "internal", "down")
	}})
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()

	counts, elapsed := hammer(t, srv.URL+"/v1/pay/charge", 64, 5000)
	// Up to one window of calls can be in flight before the first verdict.
	if ran.Load() > 20+64 {
		t.Fatalf("the failing feature was called %d times; the circuit should have stopped it near 10-20", ran.Load())
	}
	if counts[503] < 4800 {
		t.Fatalf("most requests should have been answered 503 by the open circuit: %v", counts)
	}
	t.Logf("5000 requests in %s: handler ran %d times, %d answered 503 by the circuit", elapsed.Round(time.Millisecond), ran.Load(), counts[503])
}
