package kernel

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// fakeEngine runs workflows in goroutines with the kernel's step function.
type fakeEngine struct {
	mu      sync.Mutex
	decls   map[string]sdk.WorkflowDecl
	step    sdk.StepFunc
	runs    map[string]*fakeRun
	healthy bool
	started chan struct{}
}

type fakeRun struct {
	info    sdk.WorkflowInfo
	signals chan []byte
	done    chan struct{}
}

func newFakeEngine() *fakeEngine {
	return &fakeEngine{decls: map[string]sdk.WorkflowDecl{}, runs: map[string]*fakeRun{}, healthy: true}
}

func (e *fakeEngine) Declare(ds []sdk.WorkflowDecl, step sdk.StepFunc) error {
	e.step = step
	for _, d := range ds {
		e.decls[d.Name] = d
	}
	return nil
}
func (e *fakeEngine) Run(ctx context.Context) error { sdk.Ready(ctx); <-ctx.Done(); return nil }
func (e *fakeEngine) Check(context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.healthy {
		return errors.New("not connected")
	}
	return nil
}
func (e *fakeEngine) Start(_ context.Context, name, id string, in []byte) (bool, error) {
	e.mu.Lock()
	d, ok := e.decls[name]
	if !ok {
		e.mu.Unlock()
		return false, errors.New("unknown workflow")
	}
	if _, dup := e.runs[id]; dup {
		e.mu.Unlock()
		return false, nil
	}
	r := &fakeRun{info: sdk.WorkflowInfo{ID: id, Name: name, Status: sdk.WorkflowRunning}, signals: make(chan []byte, 4), done: make(chan struct{})}
	e.runs[id] = r
	e.mu.Unlock()
	go func() {
		out, err := d.Run(&fakeWC{e: e, from: d.Feature, id: id, r: r}, in)
		e.mu.Lock()
		defer e.mu.Unlock()
		if r.info.Status != sdk.WorkflowRunning {
			return
		}
		if err != nil {
			r.info.Status, r.info.Error = sdk.WorkflowFailed, err.Error()
		} else {
			r.info.Status, r.info.Result = sdk.WorkflowCompleted, out
		}
		close(r.done)
	}()
	return true, nil
}
func (e *fakeEngine) Signal(_ context.Context, id, sig string, body []byte) error {
	e.mu.Lock()
	r, ok := e.runs[id]
	e.mu.Unlock()
	if !ok {
		return sdk.ErrWorkflowNotFound
	}
	r.signals <- body
	return nil
}
func (e *fakeEngine) Describe(_ context.Context, id string) (sdk.WorkflowInfo, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, ok := e.runs[id]
	if !ok {
		return sdk.WorkflowInfo{}, sdk.ErrWorkflowNotFound
	}
	return r.info, nil
}
func (e *fakeEngine) List(context.Context) ([]sdk.WorkflowInfo, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []sdk.WorkflowInfo
	for _, r := range e.runs {
		out = append(out, r.info)
	}
	return out, nil
}
func (e *fakeEngine) Terminate(_ context.Context, id, reason string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, ok := e.runs[id]
	if !ok {
		return sdk.ErrWorkflowNotFound
	}
	r.info.Status, r.info.Error = sdk.WorkflowTerminated, reason
	return nil
}

type fakeWC struct {
	e    *fakeEngine
	from string
	id   string
	r    *fakeRun
	n    int
}

func (c *fakeWC) ID() string                  { return c.id }
func (c *fakeWC) Now() time.Time              { return time.Now() }
func (c *fakeWC) Sleep(d time.Duration) error { time.Sleep(d); return nil }
func (c *fakeWC) Call(feature, op string, body []byte) ([]byte, error) {
	c.n++
	res := c.e.step(context.Background(), c.from, feature, op, "wf:"+c.id+":"+string(rune('0'+c.n)), body)
	if res.Status >= 300 {
		return nil, sdk.Err(res.Status, "step_failed", string(res.Body))
	}
	return res.Body, nil
}
func (c *fakeWC) WaitSignal(string, time.Duration) ([]byte, bool) {
	select {
	case b := <-c.r.signals:
		return b, true
	case <-time.After(2 * time.Second):
		return nil, false
	}
}

// orders declares a workflow that calls the "ledger" feature as a step.
type orders struct{ keys chan string }

func (orders) Name() string { return "orders" }
func (o orders) Init(h sdk.Host) error {
	h.Workflow(sdk.Workflow{
		Name:     "orders.place",
		Triggers: []sdk.Trigger{{Topic: "order.created", IDFrom: "id"}},
		Run: func(w sdk.WorkflowContext, in []byte) ([]byte, error) {
			return w.Call("ledger", "book", in)
		},
	})
	return nil
}

type ledger struct{ got chan sdk.Request }

func (ledger) Name() string { return "ledger" }
func (l ledger) Init(h sdk.Host) error {
	h.Handle(sdk.Op{Name: "book", Access: sdk.Internal, Handle: func(_ context.Context, r sdk.Request) sdk.Response {
		l.got <- r
		return sdk.Response{Status: 200, Body: []byte("booked")}
	}})
	return nil
}

func wfKernel(t *testing.T, e sdk.WorkflowEngine) (*Kernel, ledger) {
	t.Helper()
	opts := []Option{WithLogger(quiet), WithAdminTokens(AdminToken{Name: "a", Token: "s3cret", Scopes: []string{"*"}})}
	if e != nil {
		opts = append(opts, WithWorkflows(e))
	}
	k := New(opts...)
	l := ledger{got: make(chan sdk.Request, 4)}
	if err := k.Use(orders{}); err != nil {
		t.Fatal(err)
	}
	if err := k.Use(l); err != nil {
		t.Fatal(err)
	}
	return k, l
}

func TestWorkflowDeclaredWithoutEngineRefusesToStart(t *testing.T) {
	k, _ := wfKernel(t, nil)
	err := k.Start()
	if err == nil || !strings.Contains(err.Error(), "orders/orders.place") || !strings.Contains(err.Error(), "no workflow engine") {
		t.Fatalf("got %v", err)
	}
}

func TestWorkflowTriggerRunsAStepThroughDispatch(t *testing.T) {
	e := newFakeEngine()
	k, l := wfKernel(t, e)
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Drain(); k.StopRunners(context.Background()) })

	// An event starts the workflow; the step is an operation call from the declaring feature.
	if err := k.bus.Publish(context.Background(), sdk.Event{Topic: "order.created", Payload: []byte(`{"id":"o1"}`)}); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-l.got:
		if r.Caller.Kind != sdk.FromFeature || r.Caller.Feature != "orders" || r.Key != "wf:o1:1" || string(r.Body) != `{"id":"o1"}` {
			t.Fatalf("%+v", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the step never ran")
	}
	// The same event again starts nothing.
	_ = k.bus.Publish(context.Background(), sdk.Event{Topic: "order.created", Payload: []byte(`{"id":"o1"}`)})
	select {
	case <-l.got:
		t.Fatal("a repeated event started the workflow again")
	case <-time.After(150 * time.Millisecond):
	}

	get := func(method, path string) (int, string) {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer s3cret")
		rec := httptest.NewRecorder()
		k.Handler().ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		code, body := get("GET", "/admin/workflows/o1")
		if code == 200 && strings.Contains(body, `"status":"completed"`) && strings.Contains(body, "booked") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d %s", code, body)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if code, body := get("GET", "/admin/workflows"); code != 200 || !strings.Contains(body, `"id":"o1"`) {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := get("GET", "/admin/workflows/nope"); code != http.StatusNotFound {
		t.Fatalf("an unknown workflow is 404, got %d", code)
	}
	if code, _ := get("POST", "/admin/workflows/o1/signal/x"); code != 200 {
		t.Fatalf("signal: %d", code)
	}
	if code, _ := get("POST", "/admin/workflows/o1/terminate"); code != 200 {
		t.Fatalf("terminate: %d", code)
	}
	// The engine is a runner and takes part in readiness.
	found := false
	for _, i := range k.RunnerInfos() {
		found = found || i.Name == "workflows"
	}
	if !found {
		t.Fatal("the engine must show up as a runner")
	}
	e.mu.Lock()
	e.healthy = false
	e.mu.Unlock()
	if code, body := get("GET", "/readyz"); code != 503 || !strings.Contains(body, "workflows") {
		t.Fatalf("readyz: %d %s", code, body)
	}
}

func TestWorkflowAdminNeedsScopes(t *testing.T) {
	e := newFakeEngine()
	k := New(WithLogger(quiet), WithWorkflows(e), WithAdminTokens(
		AdminToken{Name: "reader", Token: "reader-token", Scopes: []string{"workflows:read"}}))
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Drain(); k.StopRunners(context.Background()) })
	do := func(method, path string) int {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer reader-token")
		rec := httptest.NewRecorder()
		k.Handler().ServeHTTP(rec, req)
		return rec.Code
	}
	if do("GET", "/admin/workflows") != 200 {
		t.Fatal("workflows:read lists")
	}
	if c := do("POST", "/admin/workflows/x/terminate"); c != http.StatusForbidden {
		t.Fatalf("terminate needs workflows:write, got %d", c)
	}
	if c := do("POST", "/admin/workflows/x/signal/s"); c != http.StatusForbidden {
		t.Fatalf("signal needs workflows:write, got %d", c)
	}
}

func TestHostWorkflowsWithoutEngine(t *testing.T) {
	k := New(WithLogger(quiet))
	if _, err := k.Workflows().Start(context.Background(), "a", "b", nil); !errors.Is(err, sdk.ErrNoWorkflowEngine) {
		t.Fatalf("got %v", err)
	}
}
