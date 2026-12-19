// cmd/kernel/twokernels_integration_test.go

//go:build integration

package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gopcorn/kernel/adapters/postgres"
	"github.com/gopcorn/kernel/adapters/redis"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/runner"
)

// pair is a feature that every kernel of the test loads: a public operation to
// call, a topic to listen to, and an exclusive runner.
type pair struct {
	mu        sync.Mutex
	handled   map[string]int // payload -> times this kernel handled it
	runs      atomic.Int32
	bus       sdk.Bus
	exclusive bool
}

func (p *pair) Name() string { return "pair" }
func (p *pair) Init(h sdk.Host) error {
	p.bus = h.Bus()
	h.Handle(sdk.Op{Name: "hit", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response { return sdk.Response{Status: 200} }})
	h.Bus().Subscribe("pair.event", func(_ context.Context, e sdk.Event) error {
		p.mu.Lock()
		p.handled[string(e.Payload)]++
		p.mu.Unlock()
		return nil
	})
	return nil
}
func (p *pair) Run(ctx context.Context) error {
	p.runs.Add(1)
	sdk.Ready(ctx)
	<-ctx.Done()
	return nil
}
func (*pair) RunnerSpec() sdk.RunnerSpec { return sdk.RunnerSpec{Exclusive: true} }

// Two kernels on one Postgres and one Redis, as behind a load balancer:
//   - the rate limit is one limit for both,
//   - an exclusive runner runs on one of them,
//   - each event is handled by one kernel.
//
// Run it with TEST_DATABASE_URL and TEST_CACHE_URL set, and -tags integration.
func TestTwoKernelsOnOnePostgresAndRedis(t *testing.T) {
	dbURL, redisURL := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_CACHE_URL")
	if dbURL == "" || redisURL == "" {
		t.Skip("set TEST_DATABASE_URL and TEST_CACHE_URL")
	}
	ctx := t.Context()
	rdb, err := redis.Open(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rdb.Close() })
	rdb.FlushDB(ctx)

	type inst struct {
		k   *kernel.Kernel
		f   *pair
		srv *httptest.Server
	}
	var ins [2]inst
	for i := range ins {
		pool, err := postgres.Open(ctx, dbURL, 5) // one pool for each kernel, as in two processes
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		store := postgres.New(pool)
		if err := store.SetupOutbox(ctx); err != nil {
			t.Fatal(err)
		}
		ob := postgres.NewOutbox(store, quietLog())
		runCtx, cancel := context.WithCancel(ctx)
		t.Cleanup(cancel)
		go ob.Run(runCtx, 50*time.Millisecond)
		f := &pair{handled: map[string]int{}}
		k := kernel.New(kernel.WithLogger(quietLog()),
			kernel.WithInstanceID(fmt.Sprintf("test-%d", i)),
			kernel.WithStorage(store), kernel.WithBus(ob),
			kernel.WithLocker(postgres.NewLocker(pool)),
			kernel.WithRunners(runner.Config{LockRetry: 50 * time.Millisecond, BackoffMin: 5 * time.Millisecond, StopTimeout: time.Second}),
			kernel.WithRateLimits(kernel.RateLimits{Default: kernel.RateRule{PerSecond: 0.001, Burst: 10}}),
			kernel.WithRateBackend(redis.NewRateLimiter(rdb)))
		if err := k.Use(f); err != nil {
			t.Fatal(err)
		}
		if err := k.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { k.Drain(); _ = k.StopRunners(context.Background()) })
		ins[i] = inst{k, f, httptest.NewServer(k.Handler())}
		t.Cleanup(ins[i].srv.Close)
	}

	t.Run("one rate limit for both kernels", func(t *testing.T) {
		ok, limited := 0, 0
		for n := 0; n < 30; n++ { // alternate, as a balancer does
			resp, err := http.Post(ins[n%2].srv.URL+"/v1/pair/hit", "application/json", strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			switch resp.StatusCode {
			case 200:
				ok++
			case 429:
				limited++
			default:
				t.Fatalf("status %d", resp.StatusCode)
			}
		}
		if ok != 10 || limited != 20 {
			t.Errorf("ok=%d limited=%d, want the burst of 10 shared by both kernels (a limit per kernel would allow 20)", ok, limited)
		}
	})

	t.Run("an exclusive runner runs on one kernel", func(t *testing.T) {
		deadline := time.Now().Add(10 * time.Second)
		for ins[0].f.runs.Load()+ins[1].f.runs.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
		time.Sleep(500 * time.Millisecond)
		if n := ins[0].f.runs.Load() + ins[1].f.runs.Load(); n != 1 {
			t.Errorf("the runner started %d times, want 1", n)
		}
	})

	t.Run("each event is handled by one kernel", func(t *testing.T) {
		const n = 50
		for i := 0; i < n; i++ { // published from both kernels
			if err := ins[i%2].f.bus.Publish(ctx, sdk.Event{Topic: "pair.event", Payload: []byte(fmt.Sprintf("e%d", i))}); err != nil {
				t.Fatal(err)
			}
		}
		count := func() (total, dup int) {
			seen := map[string]int{}
			for _, in := range ins {
				in.f.mu.Lock()
				for p, c := range in.f.handled {
					seen[p] += c
				}
				in.f.mu.Unlock()
			}
			for _, c := range seen {
				total++
				if c > 1 {
					dup++
				}
			}
			return
		}
		deadline := time.Now().Add(15 * time.Second)
		for {
			total, dup := count()
			if dup > 0 {
				t.Fatalf("%d events were handled more than once", dup)
			}
			if total == n {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%d of %d events handled", total, n)
			}
			time.Sleep(100 * time.Millisecond)
		}
		time.Sleep(500 * time.Millisecond) // a late duplicate would show now
		if _, dup := count(); dup > 0 {
			t.Errorf("%d events were handled more than once", dup)
		}
	})
}
