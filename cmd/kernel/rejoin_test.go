// cmd/kernel/rejoin_test.go

package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gopcorn/kernel/client"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
)

// labelled answers its label. The version of the process is in the label.
type labelled struct{ name, label string }

func (f labelled) Name() string { return f.name }
func (f labelled) Init(h sdk.Host) error {
	h.Handle(sdk.Op{Name: "who", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response {
		return sdk.Response{Status: 200, Body: []byte(f.label)}
	}})
	return nil
}

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "kj")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// runProcess starts a features process and returns a function that stops it.
func runProcess(t *testing.T, kSock, fSock string, fs ...sdk.Feature) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		client.Run(ctx, client.Config{KernelSocket: kSock, OwnSocket: fSock, Log: quietLog()}, fs...)
		close(done)
	}()
	return func() { cancel(); <-done }
}

func who(k *kernel.Kernel, feature string) sdk.Response {
	return k.Dispatch(context.Background(), sdk.Request{Feature: feature, Op: "who"})
}

// A features process that is redeployed joins the running kernel. Features of
// other processes see no error at all, and the redeployed feature is back in
// less than two seconds.
func TestRedeployOneFeaturesProcessUnderLoad(t *testing.T) {
	dir := shortDir(t)
	kSock := filepath.Join(dir, "k.sock")
	k := kernel.New(kernel.WithLogger(quietLog()))
	s := &socketServer{k: k, hellos: make(chan remoteFeature, 4)}
	gs, err := listenSocket(kSock, s, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gs.GracefulStop)
	stopA := runProcess(t, kSock, filepath.Join(dir, "a.sock"), labelled{"stable", "a"})
	defer stopA()
	stopB := runProcess(t, kSock, filepath.Join(dir, "b.sock"), labelled{"svc", "v1"})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := awaitFeatures(ctx, k, s, 2, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	var stableBad atomic.Int32
	var firstBad, lastBad atomic.Int64 // nanoseconds since the start of the redeploy, for svc errors
	var redeployStart atomic.Int64
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if r := who(k, "stable"); r.Status != 200 {
					stableBad.Add(1)
				}
			}
		}()
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if r := who(k, "svc"); r.Status != 200 {
					if st := redeployStart.Load(); st != 0 {
						now := time.Now().UnixNano() - st
						firstBad.CompareAndSwap(0, now)
						lastBad.Store(now)
					}
				}
				time.Sleep(time.Millisecond)
			}
		}()
	}
	time.Sleep(300 * time.Millisecond)

	// Redeploy: stop the old process, start a new one with the same socket.
	redeployStart.Store(time.Now().UnixNano())
	stopB()
	stopB = runProcess(t, kSock, filepath.Join(dir, "b.sock"), labelled{"svc", "v2"})
	defer stopB()
	deadline := time.Now().Add(5 * time.Second)
	for string(who(k, "svc").Body) != "v2" {
		if time.Now().After(deadline) {
			t.Fatal("the new process never took over")
		}
		time.Sleep(10 * time.Millisecond)
	}
	took := time.Duration(time.Now().UnixNano() - redeployStart.Load())
	t.Logf("the redeployed feature answered v2 after %s", took)
	time.Sleep(300 * time.Millisecond)
	close(stop)
	wg.Wait()
	t.Logf("svc errors: first %s, last %s after the start; stable errors: %d", time.Duration(firstBad.Load()), time.Duration(lastBad.Load()), stableBad.Load())

	if n := stableBad.Load(); n != 0 {
		t.Fatalf("%d errors on a feature of another process during the redeploy", n)
	}
	if took > 2*time.Second {
		t.Fatalf("the redeployed feature was back after %s, want less than 2s", took)
	}
	if span := time.Duration(lastBad.Load() - firstBad.Load()); span > 2*time.Second {
		t.Fatalf("errors on the redeployed feature lasted %s", span)
	}
}

// A second live process cannot take a feature name from a running one.
func TestAnotherRunningProcessCannotTakeAFeature(t *testing.T) {
	dir := shortDir(t)
	kSock := filepath.Join(dir, "k.sock")
	k := kernel.New(kernel.WithLogger(quietLog()))
	s := &socketServer{k: k, hellos: make(chan remoteFeature, 4)}
	gs, err := listenSocket(kSock, s, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gs.GracefulStop)
	stopA := runProcess(t, kSock, filepath.Join(dir, "a.sock"), labelled{"svc", "owner"})
	defer stopA()
	ctx := context.Background()
	if err := awaitFeatures(ctx, k, s, 1, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	// An intruder on its own socket says hello for the same name. A is running.
	stopB := runProcess(t, kSock, filepath.Join(dir, "b.sock"), labelled{"svc", "intruder"})
	defer stopB()
	time.Sleep(1500 * time.Millisecond)
	if r := who(k, "svc"); string(r.Body) != "owner" {
		t.Fatalf("the running owner must keep its feature: %q", r.Body)
	}
}

// The kernel restarts ten times while the features process keeps running. Each
// time the features are serving again within 5 seconds, with no manual step.
func TestFeaturesProcessSurvivesTenKernelRestarts(t *testing.T) {
	dir := shortDir(t)
	kSock := filepath.Join(dir, "k.sock")
	stop := runProcess(t, kSock, filepath.Join(dir, "f.sock"), labelled{"svc", "v1"}, labelled{"other", "o"})
	defer stop()

	start := func() (*kernel.Kernel, func()) {
		k := kernel.New(kernel.WithLogger(quietLog()))
		s := &socketServer{k: k, hellos: make(chan remoteFeature, 4)}
		gs, err := listenSocket(kSock, s, quietLog())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := awaitFeatures(ctx, k, s, 0, 10*time.Second); err != nil {
			t.Fatal(err)
		}
		if err := k.Start(); err != nil {
			t.Fatal(err)
		}
		return k, gs.Stop
	}
	_, stopKernel := start()
	for i := 1; i <= 10; i++ {
		stopKernel()
		t0 := time.Now()
		var k *kernel.Kernel
		k, stopKernel = start()
		deadline := time.Now().Add(5 * time.Second)
		for who(k, "svc").Status != 200 || who(k, "other").Status != 200 {
			if time.Now().After(deadline) {
				t.Fatalf("restart %d: the features did not come back within 5s", i)
			}
			time.Sleep(10 * time.Millisecond)
		}
		took := time.Since(t0)
		t.Logf("restart %d: serving again after %s", i, took)
		if took > 5*time.Second {
			t.Fatalf("restart %d took %s", i, took)
		}
	}
	stopKernel()
}
