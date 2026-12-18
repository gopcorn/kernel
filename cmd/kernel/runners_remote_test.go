package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gopcorn/kernel/client"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/runner"
)

// remoteWorker is a feature of a features process that has a runner.
type remoteWorker struct {
	runs  atomic.Int32
	fatal atomic.Bool
}

func (*remoteWorker) Name() string { return "worker" }
func (*remoteWorker) Init(h sdk.Host) error {
	h.Handle(sdk.Op{Name: "noop", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response { return sdk.Response{Status: 200} }})
	return nil
}
func (w *remoteWorker) Run(ctx context.Context) error {
	n := w.runs.Add(1)
	if w.fatal.Load() {
		return sdk.Fatal(errors.New("credentials revoked"))
	}
	if n == 1 {
		return errors.New("first run fails")
	}
	sdk.Ready(ctx)
	<-ctx.Done()
	return nil
}

func TestRunnerInAFeaturesProcessIsSupervisedAndReported(t *testing.T) {
	dir, err := os.MkdirTemp("", "kr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	kSock, fSock := filepath.Join(dir, "k.sock"), filepath.Join(dir, "f.sock")
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	flags := kernel.NewMemoryFlags()
	k := kernel.New(kernel.WithLogger(quiet), kernel.WithFlagStore(flags),
		kernel.WithAdminTokens(kernel.AdminToken{Name: "a", Token: "s3cret", Scopes: []string{"*"}}))
	s := &socketServer{k: k, hellos: make(chan remoteFeature, 1)}
	gs, err := listenSocket(kSock, s, quiet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gs.GracefulStop)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	w := &remoteWorker{}
	done := make(chan error, 1)
	go func() {
		done <- client.Run(ctx, client.Config{KernelSocket: kSock, OwnSocket: fSock, Name: "proc-1", Log: quiet,
			Runners: runner.Config{BackoffMin: 10 * time.Millisecond, BackoffMax: 40 * time.Millisecond}}, w)
	}()
	if err := awaitFeatures(ctx, k, s, 1, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}

	admin := func(method, path, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer s3cret")
		rec := httptest.NewRecorder()
		k.Handler().ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for i := 0; i < 600; i++ {
			if ok() {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", what)
	}

	// The runner failed once, was started again and is ready; the kernel shows it with its process.
	waitFor("the kernel to show a running, ready runner", func() bool {
		for _, i := range k.RunnerInfos() {
			if i.Feature == "worker" && i.State == runner.Running && i.Ready && i.Restarts == 1 && i.Process == "proc-1" {
				return true
			}
		}
		return false
	})
	if _, body := admin("GET", "/metrics", ""); !strings.Contains(body, `kernel_runner_restarts_total{feature="worker",runner="worker"} 1`) {
		t.Fatalf("remote runners must show in /metrics:\n%s", body)
	}

	// Switched off in the kernel: the runner in the other process stops.
	if code, b := admin("PUT", "/admin/features/worker", `{"enabled":false}`); code != 200 {
		t.Fatalf("%d %s", code, b)
	}
	waitFor("the runner to stop while its feature is off", func() bool {
		for _, i := range k.RunnerInfos() {
			if i.Feature == "worker" && i.Off && i.State == runner.Stopped {
				return true
			}
		}
		return false
	})
	w.fatal.Store(true)
	if code, b := admin("PUT", "/admin/features/worker", `{"enabled":true}`); code != 200 {
		t.Fatalf("%d %s", code, b)
	}
	// A runner that failed for good makes the kernel not ready, and says why.
	waitFor("readyz to report the failed runner", func() bool {
		code, body := admin("GET", "/readyz", "")
		return code == http.StatusServiceUnavailable && strings.Contains(body, "credentials revoked")
	})

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("client.Run: %v", err)
	}
}

// tickWorker counts ticks and records how often Run was entered.
type tickWorker struct {
	runs, ticks atomic.Int64
}

func (*tickWorker) Name() string { return "ticker" }
func (*tickWorker) Init(h sdk.Host) error {
	h.Handle(sdk.Op{Name: "noop", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response { return sdk.Response{Status: 200} }})
	return nil
}
func (w *tickWorker) Run(ctx context.Context) error {
	w.runs.Add(1)
	sdk.Ready(ctx)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(5 * time.Millisecond):
			w.ticks.Add(1)
		}
	}
}

// The kernel is stopped and a new one starts on the same socket. The runner of
// the features process must not notice: it is not restarted and does not stop
// ticking, and the new kernel learns about it from the next report.
func TestRunnerSurvivesAKernelRestart(t *testing.T) {
	dir := shortDir(t)
	kSock, fSock := filepath.Join(dir, "k.sock"), filepath.Join(dir, "f.sock")
	startKernel := func() (*kernel.Kernel, func()) {
		k := kernel.New(kernel.WithLogger(quietLog()))
		s := &socketServer{k: k, hellos: make(chan remoteFeature, 1)}
		gs, err := listenSocket(kSock, s, quietLog())
		if err != nil {
			t.Fatal(err)
		}
		return k, func() { gs.Stop() }
	}
	k1, stop1 := startKernel()
	_ = k1
	w := &tickWorker{}
	stopProc := runProcess(t, kSock, fSock, w)
	defer stopProc()
	waitTicks := func(what string, n int64) {
		t.Helper()
		start := w.ticks.Load()
		for i := 0; i < 500; i++ {
			if w.ticks.Load() >= start+n {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("the runner stopped ticking %s", what)
	}
	waitTicks("at the start", 3)

	stop1() // the kernel goes away
	waitTicks("while the kernel is gone", 10)

	k2 := kernel.New(kernel.WithLogger(quietLog()))
	s2 := &socketServer{k: k2, hellos: make(chan remoteFeature, 1)}
	gs2, err := listenSocket(kSock, s2, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gs2.Stop)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := awaitFeatures(ctx, k2, s2, 1, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := k2.Start(); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		infos := k2.RunnerInfos()
		if len(infos) == 1 && infos[0].State == runner.Running {
			break
		}
		if i > 500 {
			t.Fatalf("the new kernel never learned about the runner: %+v", infos)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := w.runs.Load(); got != 1 {
		t.Fatalf("Run was entered %d times; a kernel restart must not restart the runner", got)
	}
}
