// cmd/kernel/chaos_test.go

package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
)

// TestChaos runs load on a kernel and a features process, and breaks them on
// purpose. It runs only when KERNEL_CHAOS_DURATION is set, for example 30s for a
// quick look and 1h for the nightly job. It makes about one fault every
// duration/12. The faults are: the kernel restarts, and the features process is
// replaced by a new one. After each fault the features must answer again within
// 5 seconds. Outside the time of a fault, there must be no error at all, and the
// memory must not grow without limit.
func TestChaos(t *testing.T) {
	dv := os.Getenv("KERNEL_CHAOS_DURATION")
	if dv == "" {
		t.Skip("set KERNEL_CHAOS_DURATION (for example 30s) to run the chaos test")
	}
	total, err := time.ParseDuration(dv)
	if err != nil {
		t.Fatal(err)
	}
	dir := shortDir(t)
	kSock, fSock := filepath.Join(dir, "k.sock"), filepath.Join(dir, "f.sock")

	var cur atomic.Pointer[kernel.Kernel]
	startKernel := func() func() {
		k := kernel.New(kernel.WithLogger(quietLog()))
		s := &socketServer{k: k, hellos: make(chan remoteFeature, 4)}
		gs, err := listenSocket(kSock, s, quietLog())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := awaitFeatures(ctx, k, s, 0, 20*time.Second); err != nil {
			t.Fatal(err)
		}
		if err := k.Start(); err != nil {
			t.Fatal(err)
		}
		cur.Store(k)
		return gs.Stop
	}
	// The features process starts first and waits for the kernel.
	version := 1
	stopProc := runProcess(t, kSock, fSock, labelled{"svc", "v1"}, labelled{"other", "o"})
	stopKernel := startKernel()

	var heapBefore runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&heapBefore)

	type window struct{ from, to time.Time }
	var mu sync.Mutex
	var windows []window
	var errTimes []time.Time
	var calls atomic.Int64
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				for _, f := range []string{"svc", "other"} {
					calls.Add(1)
					if r := who(cur.Load(), f); r.Status != 200 {
						mu.Lock()
						errTimes = append(errTimes, time.Now())
						mu.Unlock()
					}
				}
				time.Sleep(time.Millisecond)
			}
		}()
	}

	faults := 12
	gap := total / time.Duration(faults+1)
	for n := 1; n <= faults; n++ {
		time.Sleep(gap)
		from := time.Now()
		kind := "kernel restart"
		if n%2 == 0 {
			kind = "features process redeploy"
			stopProc()
			version++
			stopProc = runProcess(t, kSock, fSock, labelled{"svc", "v" + string(rune('0'+version%10))}, labelled{"other", "o"})
		} else {
			stopKernel()
			stopKernel = startKernel()
		}
		deadline := time.Now().Add(5 * time.Second)
		for who(cur.Load(), "svc").Status != 200 || who(cur.Load(), "other").Status != 200 {
			if time.Now().After(deadline) {
				t.Fatalf("fault %d (%s): the features were not back within 5 s", n, kind)
			}
			time.Sleep(10 * time.Millisecond)
		}
		to := time.Now().Add(time.Second)
		mu.Lock()
		windows = append(windows, window{from, to})
		mu.Unlock()
		t.Logf("fault %2d (%s): recovered after %s", n, kind, time.Since(from).Round(time.Millisecond))
	}
	time.Sleep(gap)
	close(stop)
	wg.Wait()
	stopProc()
	stopKernel()

	stray := 0
	for _, e := range errTimes {
		inside := false
		for _, w := range windows {
			if !e.Before(w.from) && !e.After(w.to) {
				inside = true
			}
		}
		if !inside {
			stray++
		}
	}
	t.Logf("%d calls, %d errors, %d of them outside a fault", calls.Load(), len(errTimes), stray)
	if stray != 0 {
		t.Fatalf("%d errors outside the time of a fault", stray)
	}
	var heapAfter runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&heapAfter)
	if grew := int64(heapAfter.HeapAlloc) - int64(heapBefore.HeapAlloc); grew > 64<<20 {
		t.Fatalf("the heap grew by %d MiB", grew>>20)
	}
	_ = sdk.Response{}
}
