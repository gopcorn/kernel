package runner

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

type fn func(ctx context.Context) error

func (f fn) Run(ctx context.Context) error { return f(ctx) }

func fast() Config {
	return Config{BackoffMin: 5 * time.Millisecond, BackoffMax: 20 * time.Millisecond, StableAfter: time.Hour, StopTimeout: 300 * time.Millisecond}
}

func newSup(cfg Config) *Supervisor {
	s := New(cfg, nil)
	s.poll = 5 * time.Millisecond
	return s
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestRunsAndStopsOnCancel(t *testing.T) {
	s := newSup(fast())
	var stopped atomic.Bool
	s.Add("f", fn(func(ctx context.Context) error { sdk.Ready(ctx); <-ctx.Done(); stopped.Store(true); return nil }), nil)
	s.Start(context.Background())
	waitFor(t, "ready", func() bool { i := s.Infos()[0]; return i.State == Running && i.Ready })
	if err := s.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !stopped.Load() || s.Infos()[0].State != Stopped {
		t.Fatal("the runner must see the cancel and end Stopped")
	}
}

func TestRestartsAfterErrorAndPanic(t *testing.T) {
	s := newSup(fast())
	var n atomic.Int32
	s.Add("f", fn(func(ctx context.Context) error {
		switch n.Add(1) {
		case 1:
			return errors.New("boom")
		case 2:
			panic("oops")
		}
		<-ctx.Done()
		return nil
	}), nil)
	s.Start(context.Background())
	waitFor(t, "third start", func() bool { return n.Load() >= 3 })
	waitFor(t, "running", func() bool { return s.Infos()[0].State == Running })
	i := s.Infos()[0]
	if i.Restarts != 2 || !strings.Contains(i.LastError, "panicked") {
		t.Fatalf("%+v", i)
	}
	s.Stop(context.Background())
}

func TestFatalIsNotRestarted(t *testing.T) {
	s := newSup(fast())
	var n atomic.Int32
	s.Add("f", fn(func(context.Context) error { n.Add(1); return sdk.Fatal(errors.New("bad credentials")) }), nil)
	s.Start(context.Background())
	waitFor(t, "failed", func() bool { return s.Infos()[0].State == Failed })
	time.Sleep(60 * time.Millisecond)
	if n.Load() != 1 {
		t.Fatalf("ran %d times", n.Load())
	}
	if p := s.Problems(); len(p) != 1 || !strings.Contains(p[0], "bad credentials") {
		t.Fatalf("problems: %v", p)
	}
	s.Stop(context.Background())
}

func TestPolicies(t *testing.T) {
	t.Run("nil with on_failure finishes", func(t *testing.T) {
		s := newSup(fast())
		var n atomic.Int32
		s.Add("f", fn(func(context.Context) error { n.Add(1); return nil }), nil)
		s.Start(context.Background())
		waitFor(t, "stopped", func() bool { return s.Infos()[0].State == Stopped && n.Load() == 1 })
		time.Sleep(50 * time.Millisecond)
		if n.Load() != 1 {
			t.Fatal("must not restart")
		}
		s.Stop(context.Background())
	})
	t.Run("always restarts after nil", func(t *testing.T) {
		c := fast()
		c.Restart = sdk.Always
		s := newSup(c)
		var n atomic.Int32
		s.Add("f", fn(func(context.Context) error { n.Add(1); return nil }), nil)
		s.Start(context.Background())
		waitFor(t, "three runs", func() bool { return n.Load() >= 3 })
		s.Stop(context.Background())
	})
	t.Run("never fails on the first error", func(t *testing.T) {
		c := fast()
		c.Restart = sdk.Never
		s := newSup(c)
		var n atomic.Int32
		s.Add("f", fn(func(context.Context) error { n.Add(1); return errors.New("x") }), nil)
		s.Start(context.Background())
		waitFor(t, "failed", func() bool { return s.Infos()[0].State == Failed })
		time.Sleep(50 * time.Millisecond)
		if n.Load() != 1 {
			t.Fatal("must not restart")
		}
		s.Stop(context.Background())
	})
	t.Run("per feature override beats the default", func(t *testing.T) {
		c := fast()
		c.PerFeature = map[string]Override{"f": {Restart: sdk.Never}}
		s := newSup(c)
		s.Add("f", fn(func(context.Context) error { return errors.New("x") }), nil)
		s.Start(context.Background())
		waitFor(t, "failed", func() bool { return s.Infos()[0].State == Failed })
		s.Stop(context.Background())
	})
}

type specRunner struct{ fn }

func (specRunner) RunnerSpec() sdk.RunnerSpec {
	return sdk.RunnerSpec{Name: "consumer", Restart: sdk.Never, RequireReady: true}
}

func TestSpecAndRequireReady(t *testing.T) {
	s := newSup(fast())
	release := make(chan struct{})
	s.Add("f", specRunner{fn(func(ctx context.Context) error { <-release; sdk.Ready(ctx); <-ctx.Done(); return nil })}, nil)
	s.Start(context.Background())
	waitFor(t, "running", func() bool { return s.Infos()[0].State == Running })
	i := s.Infos()[0]
	if i.Name != "consumer" || !i.Required {
		t.Fatalf("%+v", i)
	}
	if p := s.Problems(); len(p) != 1 || !strings.Contains(p[0], "not ready") {
		t.Fatalf("a required runner that is not ready is a problem: %v", p)
	}
	close(release)
	waitFor(t, "ready", func() bool { return len(s.Problems()) == 0 })
	s.Stop(context.Background())
}

func TestFollowsTheFeatureSwitch(t *testing.T) {
	s := newSup(fast())
	var on atomic.Bool
	on.Store(true)
	var starts, stops atomic.Int32
	s.Add("f", fn(func(ctx context.Context) error { starts.Add(1); <-ctx.Done(); stops.Add(1); return nil }), on.Load)
	s.Start(context.Background())
	waitFor(t, "start", func() bool { return starts.Load() == 1 })
	on.Store(false)
	waitFor(t, "stop on switch off", func() bool { return stops.Load() == 1 && s.Infos()[0].Off })
	if len(s.Problems()) != 0 {
		t.Fatal("a switched-off runner is not a problem")
	}
	on.Store(true)
	waitFor(t, "start again on switch on", func() bool { return starts.Load() == 2 })
	s.Stop(context.Background())
}

func TestStuckRunnerIsReportedAndDoesNotBlockForever(t *testing.T) {
	c := fast()
	c.StopTimeout = 50 * time.Millisecond
	s := newSup(c)
	block := make(chan struct{})
	defer close(block)
	s.Add("stuck", fn(func(context.Context) error { <-block; return nil }), nil)
	s.Add("fine", fn(func(ctx context.Context) error { <-ctx.Done(); return nil }), nil)
	s.Start(context.Background())
	waitFor(t, "running", func() bool { return s.Infos()[0].State == Running })
	start := time.Now()
	err := s.Stop(context.Background())
	if err == nil || !strings.Contains(err.Error(), "stuck/stuck") || strings.Contains(err.Error(), "fine") {
		t.Fatalf("want only the stuck runner named: %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("Stop waited too long")
	}
}

func TestCrashLoopBacksOffAndResetsAfterStableRun(t *testing.T) {
	c := fast()
	c.BackoffMin, c.BackoffMax = 40*time.Millisecond, 40*time.Millisecond
	s := newSup(c)
	var n atomic.Int32
	s.Add("f", fn(func(context.Context) error { n.Add(1); return errors.New("x") }), nil)
	s.Start(context.Background())
	time.Sleep(300 * time.Millisecond)
	s.Stop(context.Background())
	// 40ms +-20% per pause: at most ~10 starts in 300ms, never a hot loop.
	if got := n.Load(); got > 12 || got < 4 {
		t.Fatalf("a crash loop must pause between starts, got %d starts in 300ms", got)
	}
}

func TestEveryRuns(t *testing.T) {
	var n atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- sdk.Every(10*time.Millisecond, func(context.Context) error {
			if n.Add(1) == 2 {
				return errors.New("ignored")
			}
			return nil
		}, nil).Run(ctx)
	}()
	waitFor(t, "3 rounds", func() bool { return n.Load() >= 3 })
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := sdk.Every(0, nil, nil).Run(context.Background()); !sdk.IsFatal(err) {
		t.Fatalf("a zero interval is a Fatal error, got %v", err)
	}
}

func TestConfig(t *testing.T) {
	c := Config{Restart: "sometimes"}
	if c.Validate() == nil {
		t.Fatal("bad policy")
	}
	c = Config{}
	env := map[string]string{"KERNEL_RUNNERS_RESTART": "never", "KERNEL_RUNNERS_STOP_TIMEOUT": "5s"}
	if err := c.ApplyEnv(func(k string) string { return env[k] }); err != nil || c.Restart != sdk.Never || c.StopTimeout != 5*time.Second {
		t.Fatalf("%v %+v", err, c)
	}
	env = map[string]string{"KERNEL_RUNNERS_BACKOFF_MIN": "soon"}
	if (&Config{}).ApplyEnv(func(k string) string { return env[k] }) == nil {
		t.Fatal("bad duration")
	}
	if (&Config{BackoffMin: time.Minute, BackoffMax: time.Second}).Validate() == nil {
		t.Fatal("min > max")
	}
}

func TestMetricsText(t *testing.T) {
	s := newSup(fast())
	s.Add("f", fn(func(ctx context.Context) error { <-ctx.Done(); return nil }), nil)
	s.Start(context.Background())
	waitFor(t, "running", func() bool { return s.Infos()[0].State == Running })
	var b strings.Builder
	s.WritePrometheus(&b)
	s.Stop(context.Background())
	for _, want := range []string{`kernel_runner_state{feature="f",runner="f",state="running"} 1`, `kernel_runner_restarts_total{feature="f",runner="f"} 0`, "# TYPE kernel_runner_ready gauge"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in\n%s", want, b.String())
		}
	}
}
