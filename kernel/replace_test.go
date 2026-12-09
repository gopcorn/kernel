// kernel/replace_test.go

package kernel

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// gen is a feature whose operation answers with its own label. It can also
// listen to topics, and it can block inside an operation.
type gen struct {
	label   string
	ops     []string      // extra operations, besides "who"
	topics  []string      // topics it listens to
	hits    *atomic.Int32 // counts events
	block   chan struct{} // "slow" waits for this to close
	started chan struct{} // "slow" closes it when it has started
	fail    bool          // Init fails
}

func (g gen) Name() string            { return "g" }
func (g gen) Version() string         { return g.label }
func (g gen) Meta() map[string]string { return map[string]string{"process": "p-" + g.label} }
func (g gen) Init(h sdk.Host) error {
	if g.fail {
		return sdk.Err(500, "boom", "init failed")
	}
	reply := func(body string) sdk.Handler {
		return func(context.Context, sdk.Request) sdk.Response { return sdk.Response{Status: 200, Body: []byte(body)} }
	}
	h.Handle(sdk.Op{Name: "who", Access: sdk.Public, Handle: reply(g.label)})
	for _, o := range g.ops {
		h.Handle(sdk.Op{Name: o, Access: sdk.Public, Handle: reply(g.label + ":" + o)})
	}
	if g.block != nil {
		h.Handle(sdk.Op{Name: "slow", Access: sdk.Public, Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
			close(g.started)
			<-g.block
			return sdk.Response{Status: 200, Body: []byte(g.label)}
		}})
	}
	for _, t := range g.topics {
		h.Bus().Subscribe(t, func(context.Context, sdk.Event) error { g.hits.Add(1); return nil })
	}
	return nil
}

func runningKernel(t *testing.T, f sdk.Feature) *Kernel {
	t.Helper()
	k := New(WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
	if err := k.Use(f); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	return k
}

func callG(k *Kernel, op string) sdk.Response {
	return k.Dispatch(context.Background(), sdk.Request{Feature: "g", Op: op})
}

func TestReplaceSwapsOperationsAndKeepsTheSwitch(t *testing.T) {
	k := runningKernel(t, gen{label: "v1", ops: []string{"old"}})
	if string(callG(k, "old").Body) != "v1:old" {
		t.Fatal("v1 must answer")
	}
	k.setEnabled("g", false) // a switch that the operator set must stay
	if err := k.Replace(gen{label: "v2", ops: []string{"new"}}); err != nil {
		t.Fatal(err)
	}
	if r := callG(k, "who"); r.Status != 503 {
		t.Fatalf("the switch must stay off after a replace: %d", r.Status)
	}
	k.setEnabled("g", true)
	if r := callG(k, "who"); string(r.Body) != "v2" {
		t.Fatalf("v2 must answer: %s", r.Body)
	}
	if r := callG(k, "new"); r.Status != 200 {
		t.Fatalf("the new operation: %d", r.Status)
	}
	if r := callG(k, "old"); r.Status != 404 {
		t.Fatalf("the removed operation must be gone: %d", r.Status)
	}
	if e := k.feature("g"); e.generation != 2 || e.version != "v2" || e.meta["process"] != "p-v2" {
		t.Fatalf("generation %d version %q meta %v", e.generation, e.version, e.meta)
	}
}

func TestReplaceLetsRunningCallsFinish(t *testing.T) {
	block, started := make(chan struct{}), make(chan struct{})
	k := runningKernel(t, gen{label: "v1", block: block, started: started})
	done := make(chan sdk.Response, 1)
	go func() { done <- callG(k, "slow") }()
	<-started
	if err := k.Replace(gen{label: "v2"}); err != nil {
		t.Fatal(err)
	}
	if r := callG(k, "who"); string(r.Body) != "v2" {
		t.Fatalf("a new call must use v2: %s", r.Body)
	}
	close(block)
	if r := <-done; string(r.Body) != "v1" {
		t.Fatalf("the running call must finish on v1: %d %s", r.Status, r.Body)
	}
}

func TestReplaceFailureChangesNothing(t *testing.T) {
	k := runningKernel(t, gen{label: "v1"})
	if err := k.Replace(gen{label: "v2", fail: true}); err == nil {
		t.Fatal("a failing Init must be an error")
	}
	if r := callG(k, "who"); string(r.Body) != "v1" || k.feature("g").generation != 1 {
		t.Fatalf("v1 must stay: %s", r.Body)
	}
}

func TestReplaceMovesSubscriptions(t *testing.T) {
	var a, b atomic.Int32
	k := runningKernel(t, gen{label: "v1", topics: []string{"t1", "t2"}, hits: &a})
	pub := func(topic string) {
		if err := k.bus.Publish(context.Background(), sdk.Event{Topic: topic}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond) // the in-memory bus delivers in the background
	}
	pub("t1")
	if a.Load() != 1 {
		t.Fatalf("v1 must get t1: %d", a.Load())
	}
	// v2 keeps t1 and adds t3. It drops t2.
	if err := k.Replace(gen{label: "v2", topics: []string{"t1", "t3"}, hits: &b}); err != nil {
		t.Fatal(err)
	}
	pub("t1")
	pub("t3")
	pub("t2")
	if a.Load() != 1 {
		t.Fatalf("v1 must get nothing after the replace: %d", a.Load())
	}
	if b.Load() != 2 {
		t.Fatalf("v2 must get t1 and t3 once each, and not t2: %d", b.Load())
	}
}

func TestReplaceNeedsAStartedKernelAndRefusesTypedProviders(t *testing.T) {
	k := New(WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
	if err := k.Replace(gen{label: "v1"}); err == nil {
		t.Fatal("Replace before Start must fail")
	}
	k = runningKernel(t, gen{label: "v1"})
	if err := k.Replace(providing{gen{label: "v2"}}); err == nil {
		t.Fatal("a feature that provides typed services cannot be replaced")
	}
}

type providing struct{ gen }

func (providing) Provide(sdk.Host) error { return nil }

// Calls and replaces at the same time must not race.
func TestReplaceWhileCalling(t *testing.T) {
	k := runningKernel(t, gen{label: "v1"})
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var bad atomic.Int32
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if r := callG(k, "who"); r.Status != 200 {
					bad.Add(1)
				}
				k.feature("g")
				_ = k.entries()
			}
		}()
	}
	for i := 0; i < 100; i++ {
		if err := k.Replace(gen{label: "v"}); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
	if bad.Load() != 0 {
		t.Fatalf("%d calls failed during replaces", bad.Load())
	}
	if g := k.feature("g").generation; g != 101 {
		t.Fatalf("generation %d", g)
	}
}
