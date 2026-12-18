//go:build integration

package temporal

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// These tests need a Temporal server: TEMPORAL_TEST_ADDRESS=127.0.0.1:7233 (for
// example `temporal server start-dev`).

func testCfg(t *testing.T) Config {
	t.Helper()
	addr := os.Getenv("TEMPORAL_TEST_ADDRESS")
	if addr == "" {
		t.Skip("set TEMPORAL_TEST_ADDRESS to run the Temporal tests")
	}
	// Each test has its own task queue, so tests (and old runs) never share workers.
	return Config{Address: addr, TaskQueue: fmt.Sprintf("test-%d", time.Now().UnixNano()), StepTimeout: 5 * time.Second, StepAttempts: 3}
}

// startEngine declares decls, runs the engine and waits until it is connected.
func startEngine(t *testing.T, cfg Config, step sdk.StepFunc, decls ...sdk.WorkflowDecl) (*Engine, context.CancelFunc, chan error) {
	t.Helper()
	e := New(cfg, nil)
	if err := e.Declare(decls, step); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	ready := make(chan struct{})
	var once sync.Once
	go func() { done <- e.Run(sdk.WithReady(ctx, func() { once.Do(func() { close(ready) }) })) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("the engine stopped: %v", err)
	case <-time.After(20 * time.Second):
		t.Fatal("the engine did not connect")
	}
	t.Cleanup(cancel)
	return e, cancel, done
}

func waitStatus(t *testing.T, e *Engine, id string, want sdk.WorkflowStatus) sdk.WorkflowInfo {
	t.Helper()
	var last sdk.WorkflowInfo
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		info, err := e.Describe(context.Background(), id)
		if err == nil {
			last = info
			if info.Status == want {
				return info
			}
		}
	}
	t.Fatalf("workflow %s: want %s, last %+v", id, want, last)
	return last
}

func uniq(p string) string { return fmt.Sprintf("%s-%d", p, time.Now().UnixNano()) }

func TestPaymentFlowAgainstTemporal(t *testing.T) {
	var mu sync.Mutex
	var ops []string
	step := func(_ context.Context, from, feature, op, key string, body []byte) sdk.Response {
		mu.Lock()
		ops = append(ops, op+" "+key)
		mu.Unlock()
		return sdk.Response{Status: 200, Body: []byte(op + ":" + string(body))}
	}
	e, _, _ := startEngine(t, testCfg(t), step, payment())
	if err := e.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	id := uniq("order")
	started, err := e.Start(context.Background(), "payment.collect", id, []byte("x"))
	if err != nil || !started {
		t.Fatalf("started=%v err=%v", started, err)
	}
	if again, err := e.Start(context.Background(), "payment.collect", id, []byte("x")); err != nil || again {
		t.Fatalf("a second start with the same id must report started=false: %v %v", again, err)
	}
	waitStatus(t, e, id, sdk.WorkflowRunning)
	if err := e.Signal(context.Background(), id, "payment.confirmed", []byte("paid")); err != nil {
		t.Fatal(err)
	}
	info := waitStatus(t, e, id, sdk.WorkflowCompleted)
	if string(info.Result) != "capture:x" {
		t.Fatalf("%+v", info)
	}
	// Starting again after it finished is still refused: a replayed event must not redo the payment.
	if again, err := e.Start(context.Background(), "payment.collect", id, []byte("x")); err != nil || again {
		t.Fatalf("a finished workflow must not start again: %v %v", again, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ops) != 2 || !strings.HasPrefix(ops[0], "hold wf:"+id+":") {
		t.Fatalf("steps: %v", ops)
	}
	list, err := e.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, i := range list {
		found = found || i.ID == id
	}
	if !found {
		t.Fatalf("List did not return %s", id)
	}
}

func TestSignalAndTerminateUnknown(t *testing.T) {
	e, _, _ := startEngine(t, testCfg(t), nil, payment())
	if err := e.Signal(context.Background(), "no-such-workflow", "x", nil); err != sdk.ErrWorkflowNotFound {
		t.Fatalf("got %v", err)
	}
	if _, err := e.Describe(context.Background(), "no-such-workflow"); err != sdk.ErrWorkflowNotFound {
		t.Fatalf("got %v", err)
	}
	id := uniq("term")
	e.Start(context.Background(), "payment.collect", id, nil)
	waitStatus(t, e, id, sdk.WorkflowRunning)
	if err := e.Terminate(context.Background(), id, "test"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, e, id, sdk.WorkflowTerminated)
}

func TestFailedStepFailsTheWorkflowWithItsError(t *testing.T) {
	step := func(context.Context, string, string, string, string, []byte) sdk.Response {
		return sdk.Fail(402, "insufficient_funds", "no money")
	}
	e, _, _ := startEngine(t, testCfg(t), step, payment())
	id := uniq("poor")
	e.Start(context.Background(), "payment.collect", id, nil)
	info := waitStatus(t, e, id, sdk.WorkflowFailed)
	if !strings.Contains(info.Error, "insufficient_funds") || !strings.Contains(info.Error, "402") {
		t.Fatalf("the workflow's failure must carry the step's error: %q", info.Error)
	}
}

// The worker dies while the workflow waits. A new worker picks the workflow up and
// finishes it, and the step that ran before the crash does not run again.
func TestWorkerKilledMidWorkflow(t *testing.T) {
	cfg := testCfg(t)
	var holds, captures atomic.Int32
	step := func(_ context.Context, _, _, op, _ string, _ []byte) sdk.Response {
		switch op {
		case "hold":
			holds.Add(1)
		case "capture":
			captures.Add(1)
		}
		return sdk.Response{Status: 200}
	}
	e1, kill, done := startEngine(t, cfg, step, payment())
	id := uniq("crash")
	if started, err := e1.Start(context.Background(), "payment.collect", id, nil); err != nil || !started {
		t.Fatalf("%v %v", started, err)
	}
	waitStatus(t, e1, id, sdk.WorkflowRunning)
	for end := time.Now().Add(10 * time.Second); holds.Load() == 0 && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
	}
	kill() // the worker goes away while the workflow waits for its signal
	if err := <-done; err != nil {
		t.Fatalf("a worker stopped by its context returns nil, got %v", err)
	}
	if err := e1.Signal(context.Background(), id, "payment.confirmed", nil); err == nil {
		t.Fatal("a stopped engine has no connection")
	}

	// A second worker (a restarted kernel) on the same task queue. The signal arrives now.
	e2, _, _ := startEngine(t, cfg, step, payment())
	if err := e2.Signal(context.Background(), id, "payment.confirmed", []byte("paid")); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, e2, id, sdk.WorkflowCompleted)
	if holds.Load() != 1 {
		t.Fatalf("hold ran %d times; a step that finished before the crash must not run again", holds.Load())
	}
	if captures.Load() != 1 {
		t.Fatalf("capture ran %d times", captures.Load())
	}
}

func TestRunFailsWhenTemporalIsNotThere(t *testing.T) {
	e := New(Config{Address: "127.0.0.1:1", TaskQueue: "x"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err := e.Run(ctx)
	if err == nil {
		t.Fatal("connecting to nothing must fail so that the supervisor tries again")
	}
}

type provider struct{ tp trace.TracerProvider }

func (p provider) Provider() trace.TracerProvider { return p.tp }

// A workflow started inside a traced request is in the request's trace, and its
// step runs under it, so request, workflow and step are one trace.
func TestWorkflowIsTracedIntoTheRequestsTrace(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	t.Cleanup(func() { tp.Shutdown(context.Background()) })

	var stepTrace atomic.Value
	step := func(ctx context.Context, from, feature, op, key string, body []byte) sdk.Response {
		stepTrace.Store(trace.SpanContextFromContext(ctx).TraceID().String())
		return sdk.Response{Status: 200, Body: []byte("ok")}
	}
	cfg := testCfg(t)
	e := New(cfg, nil).Trace(provider{tp})
	if err := e.Declare([]sdk.WorkflowDecl{{Feature: "f", Workflow: sdk.Workflow{Name: "t.flow", Run: func(w sdk.WorkflowContext, in []byte) ([]byte, error) {
		return w.Call("f", "op", in)
	}}}}, step); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ready := make(chan struct{})
	var once sync.Once
	go e.Run(sdk.WithReady(ctx, func() { once.Do(func() { close(ready) }) }))
	select {
	case <-ready:
	case <-time.After(20 * time.Second):
		t.Fatal("not connected")
	}

	reqCtx, span := tp.Tracer("test").Start(context.Background(), "request")
	want := span.SpanContext().TraceID().String()
	id := uniq("traced")
	if started, err := e.Start(reqCtx, "t.flow", id, []byte("x")); err != nil || !started {
		t.Fatalf("%v %v", started, err)
	}
	span.End()
	waitStatus(t, e, id, sdk.WorkflowCompleted)

	if got, _ := stepTrace.Load().(string); got != want {
		t.Fatalf("the step ran in trace %q, want the request's %q", got, want)
	}
	names := map[string]bool{}
	for _, s := range exp.GetSpans() {
		if s.SpanContext.TraceID().String() == want {
			names[s.Name] = true
		}
	}
	for _, n := range []string{"StartWorkflow:t.flow", "RunWorkflow:t.flow", "RunActivity:kernel.step"} {
		if !names[n] {
			t.Errorf("no span %q in the request's trace; have %v", n, names)
		}
	}
}
