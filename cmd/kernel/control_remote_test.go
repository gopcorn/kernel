package main

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gopcorn/kernel/client"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/sdktest"
)

// The admin API reaches the workflow engine of a features process through the socket.
func TestAdminWorkflowsReachTheEngineOfAFeaturesProcess(t *testing.T) {
	dir := shortDir(t)
	kSock := filepath.Join(dir, "k.sock")
	k := kernel.New(kernel.WithLogger(quietLog()),
		kernel.WithAdminTokens(kernel.AdminToken{Name: "a", Token: "s3cret", Scopes: []string{"*"}}))
	s := &socketServer{k: k, hellos: make(chan remoteFeature, 2)}
	gs, err := listenSocket(kSock, s, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gs.GracefulStop)
	engine := sdktest.NewEngine()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go client.Run(ctx, client.Config{KernelSocket: kSock, OwnSocket: filepath.Join(dir, "f.sock"), Name: "p1", Log: quietLog(), Workflows: engine}, flowFeature{})
	books := bookKeeper{booked: make(chan sdk.Request, 4)}
	if err := awaitFeatures(ctx, k, s, 1, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := k.Use(books); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond) // the process stores its session when the hello reply arrives
	if _, err := engine.Start(ctx, "flow.run", "w1", []byte("x")); err != nil {
		t.Fatal(err)
	}
	engine.Wait(t, "w1")

	admin := func(method, path, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer s3cret")
		rec := httptest.NewRecorder()
		k.Handler().ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	if code, b := admin("GET", "/admin/workflows", ""); code != 200 || !strings.Contains(b, `"w1"`) {
		t.Fatalf("list: %d %s", code, b)
	}
	if code, b := admin("GET", "/admin/workflows/w1", ""); code != 200 || !strings.Contains(b, `"completed"`) {
		t.Fatalf("show: %d %s", code, b)
	}
	if code, _ := admin("GET", "/admin/workflows/nope", ""); code != 404 {
		t.Fatalf("missing must be 404, got %d", code)
	}
	if code, b := admin("POST", "/admin/workflows/nope/signal/x", ""); code != 404 {
		t.Fatalf("signal to a missing workflow: %d %s", code, b)
	}
}

type lockFeature struct{ running atomic.Int32 }

func (*lockFeature) Name() string { return "dig" }
func (*lockFeature) Init(h sdk.Host) error {
	h.Handle(sdk.Op{Name: "noop", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response { return sdk.Response{Status: 200} }})
	return nil
}
func (*lockFeature) RunnerSpec() sdk.RunnerSpec { return sdk.RunnerSpec{Exclusive: true} }
func (l *lockFeature) Run(ctx context.Context) error {
	l.running.Add(1)
	sdk.Ready(ctx)
	<-ctx.Done()
	l.running.Add(-1)
	return nil
}

// A features process with no Locker of its own takes the lock from the kernel, and gives it back when it stops.
func TestExclusiveRunnerUsesTheLockOfTheKernel(t *testing.T) {
	dir := shortDir(t)
	kSock := filepath.Join(dir, "k.sock")
	k := kernel.New(kernel.WithLogger(quietLog()))
	s := &socketServer{k: k, hellos: make(chan remoteFeature, 2)}
	gs, err := listenSocket(kSock, s, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gs.GracefulStop)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	f := &lockFeature{}
	done := make(chan error, 1)
	go func() {
		done <- client.Run(ctx, client.Config{KernelSocket: kSock, OwnSocket: filepath.Join(dir, "f.sock"), Name: "p1", Log: quietLog()}, f)
	}()
	if err := awaitFeatures(ctx, k, s, 1, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	waitUntil := func(what string, ok func() bool) {
		t.Helper()
		for i := 0; i < 500; i++ {
			if ok() {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", what)
	}
	waitUntil("the runner to run", func() bool { return f.running.Load() == 1 })
	const name = "runner:dig/dig"
	if _, ok, err := k.Locker().TryLock(ctx, name, time.Second); err != nil || ok {
		t.Fatalf("the kernel must show the lock as held: ok=%v err=%v", ok, err)
	}
	time.Sleep(1500 * time.Millisecond) // longer than the ttl: the process keeps the lock alive
	if f.running.Load() != 1 {
		t.Fatal("the runner lost its lock while the process was alive")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	waitUntil("the lock to be free", func() bool {
		l, ok, _ := k.Locker().TryLock(context.Background(), name, time.Second)
		if ok {
			_ = l.Unlock(context.Background())
		}
		return ok
	})
}
