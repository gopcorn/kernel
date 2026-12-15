// adapters/redis/replay_test.go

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

func replayStores(t *testing.T, n int) []*ReplayStore {
	t.Helper()
	mr := miniredis.RunT(t)
	out := make([]*ReplayStore, n)
	for i := range out {
		rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { rdb.Close() })
		out[i] = NewReplayStore(rdb)
	}
	return out
}

// Kernels that share one Redis agree: one reserves, the others see it in flight,
// and after it is handled everyone sees it done.
func TestReplayStoreIsSharedBetweenKernels(t *testing.T) {
	ctx := context.Background()
	s := replayStores(t, 2)
	exp := time.Now().Add(time.Hour)
	if st, err := s[0].Begin(ctx, "pay/result/p1", time.Minute, exp); err != nil || st != replayReserved {
		t.Fatalf("first: %d %v", st, err)
	}
	if st, _ := s[1].Begin(ctx, "pay/result/p1", time.Minute, exp); st != replayInFlight {
		t.Fatalf("another kernel while it is handled: %d", st)
	}
	if err := s[0].Finish(ctx, "pay/result/p1", exp, true); err != nil {
		t.Fatal(err)
	}
	if st, _ := s[1].Begin(ctx, "pay/result/p1", time.Minute, exp); st != replayDone {
		t.Fatalf("after it is handled: %d", st)
	}
}

func TestReplayStoreFreesAFailedCallback(t *testing.T) {
	ctx := context.Background()
	s := replayStores(t, 1)[0]
	exp := time.Now().Add(time.Hour)
	if st, _ := s.Begin(ctx, "k", time.Minute, exp); st != replayReserved {
		t.Fatal("reserve")
	}
	if err := s.Finish(ctx, "k", exp, false); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.Begin(ctx, "k", time.Minute, exp); st != replayReserved {
		t.Fatalf("after a failure the callback must be free: %d", st)
	}
}

// A reservation that is never finished ends by itself.
func TestReplayStoreLeaseEnds(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { rdb.Close() })
	s := NewReplayStore(rdb)
	exp := time.Now().Add(time.Hour)
	if st, _ := s.Begin(ctx, "k", 10*time.Second, exp); st != replayReserved {
		t.Fatal("reserve")
	}
	mr.FastForward(11 * time.Second)
	if st, _ := s.Begin(ctx, "k", 10*time.Second, exp); st != replayReserved {
		t.Fatalf("after the lease ended: %d", st)
	}
}

// Many kernels racing for one callback: exactly one gets it.
func TestReplayStoreOneWinnerUnderRace(t *testing.T) {
	ctx := context.Background()
	stores := replayStores(t, 5)
	exp := time.Now().Add(time.Hour)
	var winners atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if st, err := stores[i%len(stores)].Begin(ctx, "race", time.Minute, exp); err == nil && st == replayReserved {
				winners.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if winners.Load() != 1 {
		t.Fatalf("%d winners; want 1", winners.Load())
	}
}
