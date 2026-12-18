package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/client"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/sdktest"
)

// A local feature of the kernel: "emit" publishes an event, "book" is the step target.
type bookKeeper struct{ booked chan sdk.Request }

func (bookKeeper) Name() string { return "books" }
func (b bookKeeper) Init(h sdk.Host) error {
	h.Handle(sdk.Op{Name: "emit", Access: sdk.Public, Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
		topic := "order.created"
		if strings.Contains(string(r.Body), "order_id") {
			topic = "deposit.requested"
		}
		if err := h.Bus().Publish(ctx, sdk.Event{Topic: topic, Payload: r.Body}); err != nil {
			return sdk.Fail(500, "internal", err.Error())
		}
		return sdk.Response{Status: 200}
	}})
	h.Handle(sdk.Op{Name: "emit-confirmed", Access: sdk.Public, Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
		if err := h.Bus().Publish(ctx, sdk.Event{Topic: "deposit.confirmed", Payload: r.Body}); err != nil {
			return sdk.Fail(500, "internal", err.Error())
		}
		return sdk.Response{Status: 200}
	}})
	h.Handle(sdk.Op{Name: "book", Access: sdk.Internal, Handle: func(_ context.Context, r sdk.Request) sdk.Response {
		b.booked <- r
		return sdk.Response{Status: 200, Body: []byte("booked")}
	}})
	h.Handle(sdk.Op{Name: "kickoff", Access: sdk.Public, Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
		started, err := h.Workflows().Start(ctx, "flow.run", string(r.Body), r.Body)
		if err != nil {
			return sdk.Fail(500, "internal", err.Error())
		}
		if !started {
			return sdk.Response{Status: 200, Body: []byte("exists")}
		}
		return sdk.Response{Status: 200, Body: []byte("started")}
	}})
	return nil
}

// flowFeature runs in a features process and declares a workflow.
type flowFeature struct{ withTrigger bool }

func (flowFeature) Name() string { return "flow" }
func (f flowFeature) Init(h sdk.Host) error {
	var triggers []sdk.Trigger
	if f.withTrigger {
		triggers = []sdk.Trigger{{Topic: "order.created", IDFrom: "id"}}
	}
	h.Workflow(sdk.Workflow{Name: "flow.run", Triggers: triggers, Run: func(w sdk.WorkflowContext, in []byte) ([]byte, error) {
		return w.Call("books", "book", in)
	}})
	return nil
}

func wfSocketKernel(t *testing.T, engine sdk.WorkflowEngine) (*kernel.Kernel, *socketServer, string, bookKeeper) {
	t.Helper()
	dir := shortDir(t)
	kSock := filepath.Join(dir, "k.sock")
	opts := []kernel.Option{kernel.WithLogger(quietLog())}
	if engine != nil {
		opts = append(opts, kernel.WithWorkflows(engine))
	}
	k := kernel.New(opts...)
	s := &socketServer{k: k, hellos: make(chan remoteFeature, 1)}
	gs, err := listenSocket(kSock, s, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gs.GracefulStop)
	return k, s, kSock, bookKeeper{booked: make(chan sdk.Request, 4)}
}

// The workflow code runs in the features process, on its own engine; its trigger fires
// from an event of the kernel and its step is an operation of a feature in the kernel.
func TestWorkflowInAFeaturesProcessWithItsOwnEngine(t *testing.T) {
	k, s, kSock, books := wfSocketKernel(t, nil)
	dir := shortDir(t)
	engine := sdktest.NewEngine()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() {
		done <- client.Run(ctx, client.Config{KernelSocket: kSock, OwnSocket: filepath.Join(dir, "f.sock"), Log: quietLog(), Workflows: engine}, flowFeature{withTrigger: true})
	}()
	if err := awaitFeatures(ctx, k, s, 1, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := k.Use(books); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	if r := k.Dispatch(ctx, sdk.Request{Feature: "books", Op: "emit", Body: []byte(`{"id":"o7"}`)}); r.Status != 200 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	select {
	case r := <-books.booked:
		if r.Caller.Feature != "flow" || r.Key != "wf:o7:1" {
			t.Fatalf("the step must come from the declaring feature with a stable key: %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the workflow in the features process never ran its step")
	}
	info := engine.Wait(t, "o7")
	if info.Status != sdk.WorkflowCompleted || string(info.Result) != "booked" {
		t.Fatalf("%+v", info)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A features process that declares a workflow and has no engine does not start.
func TestWorkflowWithoutAnEngineInTheFeaturesProcessIsRefused(t *testing.T) {
	_, _, kSock, _ := wfSocketKernel(t, nil)
	dir := shortDir(t)
	err := client.Run(context.Background(), client.Config{KernelSocket: kSock, OwnSocket: filepath.Join(dir, "f.sock"), Log: quietLog()}, flowFeature{})
	if err == nil || !strings.Contains(err.Error(), "no workflow engine") || !strings.Contains(err.Error(), "flow/flow.run") {
		t.Fatalf("got %v", err)
	}
}

// A features process without an engine starts and signals the kernel's workflows over the socket.
type starter struct{ result chan string }

func (starter) Name() string { return "starter" }
func (s starter) Init(h sdk.Host) error {
	h.Handle(sdk.Op{Name: "go", Access: sdk.Public, Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
		started, err := h.Workflows().Start(ctx, "kflow", string(r.Body), r.Body)
		if err != nil {
			return sdk.Fail(500, "internal", err.Error())
		}
		again, _ := h.Workflows().Start(ctx, "kflow", string(r.Body), r.Body)
		_, derr := h.Workflows().Describe(ctx, "missing")
		out := map[bool]string{true: "started", false: "exists"}[started] + "," + map[bool]string{true: "started", false: "exists"}[again]
		if derr == sdk.ErrWorkflowNotFound {
			out += ",notfound"
		}
		return sdk.Response{Status: 200, Body: []byte(out)}
	}})
	return nil
}

type kernelFlow struct{}

func (kernelFlow) Name() string { return "kf" }
func (kernelFlow) Init(h sdk.Host) error {
	h.Workflow(sdk.Workflow{Name: "kflow", Run: func(w sdk.WorkflowContext, in []byte) ([]byte, error) {
		return w.Call("books", "book", in)
	}})
	return nil
}

func TestFeaturesProcessUsesTheKernelsEngine(t *testing.T) {
	engine := sdktest.NewEngine()
	k, s, kSock, books := wfSocketKernel(t, engine)
	dir := shortDir(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() {
		done <- client.Run(ctx, client.Config{KernelSocket: kSock, OwnSocket: filepath.Join(dir, "f.sock"), Log: quietLog()}, starter{})
	}()
	if err := awaitFeatures(ctx, k, s, 1, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := k.Use(books); err != nil {
		t.Fatal(err)
	}
	if err := k.Use(kernelFlow{}); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Drain(); _ = k.StopRunners(context.Background()) })
	r := k.Dispatch(ctx, sdk.Request{Feature: "starter", Op: "go", Body: []byte("w1")})
	if r.Status != 200 || string(r.Body) != "started,exists,notfound" {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	if got := (<-books.booked).Caller.Feature; got != "kf" {
		t.Fatalf("the step runs as the declaring feature, got %q", got)
	}
	cancel()
	<-done
}

// With no engine anywhere, the features process is told so.
func TestFeaturesProcessWithoutAnyEngineGetsAClearError(t *testing.T) {
	k, s, kSock, _ := wfSocketKernel(t, nil)
	dir := shortDir(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go client.Run(ctx, client.Config{KernelSocket: kSock, OwnSocket: filepath.Join(dir, "f.sock"), Log: quietLog()}, starter{})
	if err := awaitFeatures(ctx, k, s, 1, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	r := k.Dispatch(ctx, sdk.Request{Feature: "starter", Op: "go", Body: []byte("w1")})
	if r.Status != 500 || !strings.Contains(string(r.Body), "no workflow engine") {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
}
