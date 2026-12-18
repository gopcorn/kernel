package runner

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/memory"
)

type exclusive struct {
	fn
}

func (exclusive) RunnerSpec() sdk.RunnerSpec {
	return sdk.RunnerSpec{Exclusive: true, RequireReady: true}
}

func exclusiveCfg() Config {
	c := fast()
	c.LockRetry = 10 * time.Millisecond
	c.LockTTL = time.Second
	return c
}

// counting returns an exclusive runner and the number of runs that are going now.
func counting(running, max *atomic.Int32) exclusive {
	return exclusive{fn(func(ctx context.Context) error {
		n := running.Add(1)
		for {
			m := max.Load()
			if n <= m || max.CompareAndSwap(m, n) {
				break
			}
		}
		defer running.Add(-1)
		sdk.Ready(ctx)
		<-ctx.Done()
		return nil
	})}
}

func TestExclusiveRunsOnOneInstanceAndAnotherTakesOver(t *testing.T) {
	lk := memory.NewLocker()
	var running, max atomic.Int32
	a, b := newSup(exclusiveCfg()), newSup(exclusiveCfg())
	for _, s := range []*Supervisor{a, b} {
		s.SetLocker(lk)
		s.Add("f", counting(&running, &max), nil)
		s.Start(context.Background())
	}
	waitFor(t, "one runs", func() bool { return running.Load() == 1 })
	time.Sleep(100 * time.Millisecond)
	if running.Load() != 1 || max.Load() != 1 {
		t.Fatalf("running=%d max=%d: an exclusive runner must run on one instance", running.Load(), max.Load())
	}
	holder, standby := a, b
	if a.Infos()[0].State != Running {
		holder, standby = b, a
	}
	if i := standby.Infos()[0]; i.State != Standby || !i.Exclusive {
		t.Fatalf("the other instance: %+v", i)
	}
	if p := standby.Problems(); len(p) != 0 {
		t.Fatalf("standby must not be a problem even with RequireReady: %v", p)
	}
	if err := holder.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the standby takes over", func() bool { return standby.Infos()[0].State == Running && standby.Infos()[0].Ready })
	if max.Load() != 1 {
		t.Fatalf("two runs overlapped: %d", max.Load())
	}
	_ = standby.Stop(context.Background())
}

func TestExclusiveStopsWhenTheLockIsLostAndTriesAgain(t *testing.T) {
	lk := memory.NewLocker()
	var running, max atomic.Int32
	s := newSup(exclusiveCfg())
	s.SetLocker(lk)
	s.Add("f", counting(&running, &max), nil)
	s.Start(context.Background())
	waitFor(t, "running", func() bool { return running.Load() == 1 })
	lk.Break("runner:f/f")
	waitFor(t, "stopped by the lost lock, then holding it again", func() bool {
		i := s.Infos()[0]
		return i.State == Running && i.Restarts == 0 && max.Load() == 1 && running.Load() == 1
	})
	_ = s.Stop(context.Background())
}

func TestExclusiveFreesTheLockOnStop(t *testing.T) {
	lk := memory.NewLocker()
	var running, max atomic.Int32
	s := newSup(exclusiveCfg())
	s.SetLocker(lk)
	s.Add("f", counting(&running, &max), nil)
	s.Start(context.Background())
	waitFor(t, "running", func() bool { return running.Load() == 1 })
	if err := s.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := lk.TryLock(context.Background(), "runner:f/f", time.Second); !ok {
		t.Fatal("the lock was still held after Stop")
	}
}

func TestExclusiveWithoutALockerFails(t *testing.T) {
	s := newSup(exclusiveCfg())
	s.Add("f", exclusive{fn(func(ctx context.Context) error { <-ctx.Done(); return nil })}, nil)
	s.Start(context.Background())
	waitFor(t, "failed", func() bool { return s.Infos()[0].State == Failed })
	if !strings.Contains(s.Infos()[0].LastError, "needs a lock") {
		t.Fatalf("%+v", s.Infos()[0])
	}
	_ = s.Stop(context.Background())
}

func TestExclusiveStandbyStopsOnShutdown(t *testing.T) {
	lk := memory.NewLocker()
	lk.TryLock(context.Background(), "runner:f/f", time.Second) // someone else holds it
	s := newSup(exclusiveCfg())
	s.SetLocker(lk)
	s.Add("f", exclusive{fn(func(ctx context.Context) error { t.Error("must not run"); return nil })}, nil)
	s.Start(context.Background())
	waitFor(t, "standby", func() bool { return s.Infos()[0].State == Standby })
	if err := s.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.Infos()[0].State != Stopped {
		t.Fatalf("%+v", s.Infos()[0])
	}
}
