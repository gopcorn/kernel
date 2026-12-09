// adapters/redis/ratelimit_test.go

package redis

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"
)

// Three limiters (three kernels) on one Redis share one bucket: together they
// allow about the burst plus the rate for the time that passed, not three times that.
func TestThreeLimitersShareOneBucket(t *testing.T) {
	mr := miniredis.RunT(t)
	var limiters [3]*RateLimiter
	for i := range limiters {
		rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { rdb.Close() })
		limiters[i] = NewRateLimiter(rdb)
	}
	const rate, burst = 20.0, 20
	var allowed atomic.Int64
	var wg sync.WaitGroup
	start := time.Now()
	deadline := start.Add(2 * time.Second)
	for _, l := range limiters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(deadline) {
				ok, wait, err := l.Take(context.Background(), "g.who\x00u:alice", rate, burst)
				if err != nil {
					t.Error(err)
					return
				}
				if ok {
					allowed.Add(1)
				} else if wait <= 0 {
					t.Error("a refusal must say how long to wait")
				}
			}
		}()
	}
	wg.Wait()
	want := float64(burst) + rate*time.Since(start).Seconds()
	got := float64(allowed.Load())
	if got < want*0.9 || got > want*1.1 {
		t.Fatalf("three kernels allowed %.0f, want %.0f within 10%% (one kernel alone would allow about the same)", got, want)
	}
}

func TestDifferentKeysHaveTheirOwnBucket(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { rdb.Close() })
	l := NewRateLimiter(rdb)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if ok, _, _ := l.Take(ctx, "a", 1, 2); !ok {
			t.Fatalf("a: take %d", i)
		}
	}
	if ok, wait, _ := l.Take(ctx, "a", 1, 2); ok || wait <= 0 {
		t.Fatalf("a is empty: %v %v", ok, wait)
	}
	if ok, _, _ := l.Take(ctx, "b", 1, 2); !ok {
		t.Fatal("b has its own bucket")
	}
	mr.Close()
	if _, _, err := l.Take(ctx, "c", 1, 2); err == nil {
		t.Fatal("a Redis that is gone must be an error, so the kernel can fall back")
	}
}
