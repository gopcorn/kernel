package kernel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/memory"
	"github.com/gopcorn/kernel/sdk/runner"
)

type runnerFeature struct {
	name    string
	inited  atomic.Bool
	sawInit atomic.Bool // Init had finished when Run began
	starts  atomic.Int32
	stops   atomic.Int32
	run     func(ctx context.Context) error
}

func (f *runnerFeature) Name() string { return f.name }
func (f *runnerFeature) Init(h sdk.Host) error {
	h.Handle(sdk.Op{Name: "noop", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response { return sdk.Response{Status: 200} }})
	f.inited.Store(true)
	return nil
}
func (f *runnerFeature) Run(ctx context.Context) error {
	f.sawInit.Store(f.inited.Load())
	f.starts.Add(1)
	defer f.stops.Add(1)
	if f.run != nil {
		return f.run(ctx)
	}
	sdk.Ready(ctx)
	<-ctx.Done()
	return nil
}

func runnerKernel(t *testing.T, f sdk.Feature, opts ...Option) *Kernel {
	t.Helper()
	opts = append([]Option{WithLogger(quiet), WithRunners(runner.Config{BackoffMin: 5 * time.Millisecond, BackoffMax: 20 * time.Millisecond, StopTimeout: 300 * time.Millisecond}),
		WithAdminTokens(AdminToken{Name: "admin", Token: "s3cret", Scopes: []string{"*"}})}, opts...)
	k := New(opts...)
	if err := k.Use(f); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Drain(); k.StopRunners(context.Background()) })
	return k
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestRunnerStartsAfterInitAndStopsOnDrain(t *testing.T) {
	f := &runnerFeature{name: "worker"}
	k := runnerKernel(t, f)
	eventually(t, "run", func() bool { return f.starts.Load() == 1 })
	if !f.sawInit.Load() {
		t.Fatal("Run began before Init finished")
	}
	k.Drain()
	eventually(t, "stop on drain", func() bool { return f.stops.Load() == 1 })
	if err := k.StopRunners(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestRunnerFollowsTheFeatureSwitch(t *testing.T) {
	f := &runnerFeature{name: "worker"}
	k := runnerKernel(t, f)
	eventually(t, "start", func() bool { return f.starts.Load() == 1 })
	k.setEnabled("worker", false)
	eventually(t, "stop when off", func() bool { return f.stops.Load() == 1 })
	k.setEnabled("worker", true)
	eventually(t, "start when on again", func() bool { return f.starts.Load() == 2 })
}

func TestRunnerRestartsAndReadinessAndAdminList(t *testing.T) {
	var n atomic.Int32
	f := &runnerFeature{name: "worker", run: func(ctx context.Context) error {
		if n.Add(1) == 1 {
			return errors.New("first run fails")
		}
		sdk.Ready(ctx)
		<-ctx.Done()
		return nil
	}}
	k := runnerKernel(t, f)
	eventually(t, "second run", func() bool { return n.Load() >= 2 })

	get := func(path string, auth bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		if auth {
			req.Header.Set("Authorization", "Bearer s3cret")
		}
		rec := httptest.NewRecorder()
		k.Handler().ServeHTTP(rec, req)
		return rec
	}
	eventually(t, "ready", func() bool { return get("/readyz", false).Code == 200 })
	rec := get("/admin/runners", true)
	var infos []runner.Info
	if err := json.Unmarshal(rec.Body.Bytes(), &infos); err != nil || len(infos) != 1 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if infos[0].Restarts != 1 || infos[0].State != runner.Running || !infos[0].Ready || infos[0].LastError != "first run fails" {
		t.Fatalf("%+v", infos[0])
	}
	if get("/admin/runners", false).Code != http.StatusUnauthorized && get("/admin/runners", false).Code != http.StatusForbidden {
		t.Fatal("the runner list needs an admin token")
	}
	if !strings.Contains(get("/metrics", true).Body.String(), `kernel_runner_restarts_total{feature="worker",runner="worker"} 1`) {
		t.Fatal("runner metrics missing")
	}
}

func TestFailedRunnerMakesTheKernelNotReady(t *testing.T) {
	f := &runnerFeature{name: "worker", run: func(context.Context) error { return sdk.Fatal(errors.New("revoked")) }}
	k := runnerKernel(t, f)
	eventually(t, "not ready", func() bool {
		rec := httptest.NewRecorder()
		k.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
		return rec.Code == 503 && strings.Contains(rec.Body.String(), "revoked")
	})
}

func TestStuckRunnerDoesNotBlockStopForever(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	f := &runnerFeature{name: "worker", run: func(context.Context) error { <-block; return nil }}
	k := runnerKernel(t, f)
	eventually(t, "start", func() bool { return f.starts.Load() == 1 })
	start := time.Now()
	err := k.StopRunners(context.Background())
	if err == nil || !strings.Contains(err.Error(), "worker") || time.Since(start) > 3*time.Second {
		t.Fatalf("err=%v after %s", err, time.Since(start))
	}
}

func TestKernelWithoutRunnersHasEmptyList(t *testing.T) {
	k := New(WithLogger(quiet), WithAdminTokens(AdminToken{Name: "admin", Token: "s3cret", Scopes: []string{"*"}}))
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/admin/runners", nil)
	req.Header.Set("Authorization", "Bearer s3cret")
	rec := httptest.NewRecorder()
	k.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if err := k.StopRunners(context.Background()); err != nil {
		t.Fatal(err)
	}
}

type exclusiveFeature struct{ runnerFeature }

func (*exclusiveFeature) RunnerSpec() sdk.RunnerSpec { return sdk.RunnerSpec{Exclusive: true} }

// Two kernels that share a lock run an exclusive runner on one of them, and the
// other shows it as standby in /admin/runners.
func TestExclusiveRunnerRunsOnOneKernel(t *testing.T) {
	lock := memory.NewLocker()
	cfg := runner.Config{LockRetry: 10 * time.Millisecond, BackoffMin: 5 * time.Millisecond, StopTimeout: 300 * time.Millisecond}
	var feats [2]*exclusiveFeature
	var ks [2]*Kernel
	for i := range ks {
		feats[i] = &exclusiveFeature{runnerFeature{name: "sweep"}}
		ks[i] = runnerKernel(t, feats[i], WithLocker(lock), WithRunners(cfg))
	}
	eventually(t, "one runs", func() bool { return feats[0].starts.Load()+feats[1].starts.Load() == 1 })
	time.Sleep(100 * time.Millisecond)
	if n := feats[0].starts.Load() + feats[1].starts.Load(); n != 1 {
		t.Fatalf("%d starts", n)
	}
	var states []string
	for _, k := range ks {
		infos := k.RunnerInfos()
		if len(infos) != 1 || !infos[0].Exclusive {
			t.Fatalf("%+v", infos)
		}
		states = append(states, string(infos[0].State))
	}
	if (states[0] != "running" || states[1] != "standby") && (states[0] != "standby" || states[1] != "running") {
		t.Fatalf("states %v", states)
	}
	for _, k := range ks {
		if p := k.runnerProblems(); len(p) != 0 {
			t.Fatalf("problems: %v", p)
		}
	}
}
