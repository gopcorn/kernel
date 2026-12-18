// sdk/sdktest/workflow.go

package sdktest

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// Engine is an in-memory workflow engine for feature tests. It runs the
// workflow code for real, in a goroutine, with no server and no replay, so it
// cannot catch non-deterministic code (use the engine's own test suite for
// that); it tests the logic: which steps run, what happens on a signal, what
// happens on a timeout.
//
//   - Call goes through the host's stubs (Host.Stub), like Host.Call.
//   - Sleep returns at once and moves the workflow clock forward.
//   - WaitSignal waits for Signal, or for the clock to pass its timeout, which
//     a test makes happen with Host.Advance.
type Engine struct {
	h *Host

	mu    sync.Mutex
	decls map[string]sdk.Workflow
	owner map[string]string // workflow -> declaring feature, from Declare
	step  sdk.StepFunc      // set by Declare; Call uses it instead of the host stubs
	runs  map[string]*run
	now   time.Time
}

type run struct {
	id, name string
	e        *Engine
	started  time.Time

	mu       sync.Mutex
	signals  map[string][][]byte
	waiters  []*waiter
	steps    int
	status   sdk.WorkflowStatus
	result   []byte
	errText  string
	ended    time.Time
	done     chan struct{}
	terminal bool
}

type waiter struct {
	name     string
	deadline time.Time
	ch       chan []byte // closed without a value on timeout
}

func newEngine(h *Host) *Engine {
	return &Engine{h: h, decls: map[string]sdk.Workflow{}, owner: map[string]string{}, runs: map[string]*run{}, now: h.clock}
}

// NewEngine returns an engine that belongs to no host, for tests of a kernel
// or a features process: give it to kernel.WithWorkflows or client.Config.Workflows.
// Its steps run through the StepFunc that the kernel gives it in Declare.
func NewEngine() *Engine {
	return &Engine{decls: map[string]sdk.Workflow{}, owner: map[string]string{}, runs: map[string]*run{}, now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

// Engine returns the in-memory workflow engine of this host.
func (h *Host) Engine() *Engine { return h.engine }

// Workflow records a workflow and subscribes its triggers, with the checks of the real kernel.
func (h *Host) Workflow(w sdk.Workflow) {
	if err := sdk.ValidateWorkflow(w); err != nil {
		panic("feature " + h.name + ": " + err.Error())
	}
	h.engine.mu.Lock()
	if _, dup := h.engine.decls[w.Name]; dup {
		h.engine.mu.Unlock()
		panic("feature " + h.name + " declared workflow " + w.Name + " twice")
	}
	h.engine.decls[w.Name] = w
	h.engine.mu.Unlock()
	for _, t := range w.Triggers {
		h.bus.Subscribe(t.Topic, sdk.TriggerHandler(w, t, func() sdk.Workflows { return h.engine }))
	}
}

// Workflows returns the in-memory engine.
func (h *Host) Workflows() sdk.Workflows { return h.engine }

// Start implements sdk.Workflows.
func (e *Engine) Start(ctx context.Context, name, id string, in []byte) (bool, error) {
	e.mu.Lock()
	w, ok := e.decls[name]
	if !ok {
		e.mu.Unlock()
		return false, fmt.Errorf("sdktest: no workflow %q was declared", name)
	}
	if _, exists := e.runs[id]; exists {
		e.mu.Unlock()
		return false, nil
	}
	r := &run{id: id, name: name, e: e, started: e.now, signals: map[string][][]byte{}, status: sdk.WorkflowRunning, done: make(chan struct{})}
	e.runs[id] = r
	e.mu.Unlock()
	go r.execute(w, in)
	return true, nil
}

func (r *run) execute(w sdk.Workflow, in []byte) {
	var out []byte
	var err error
	func() {
		defer func() {
			if p := recover(); p != nil {
				err = fmt.Errorf("workflow panicked: %v", p)
			}
		}()
		out, err = w.Run(&wctx{r: r}, in)
	}()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.terminal {
		return
	}
	r.ended = r.e.clock()
	if err != nil {
		r.status, r.errText = sdk.WorkflowFailed, err.Error()
	} else {
		r.status, r.result = sdk.WorkflowCompleted, out
	}
	close(r.done)
}

func (e *Engine) clock() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.now
}

// Signal implements sdk.Workflows.
func (e *Engine) Signal(_ context.Context, id, signal string, body []byte) error {
	e.mu.Lock()
	r, ok := e.runs[id]
	e.mu.Unlock()
	if !ok {
		return sdk.ErrWorkflowNotFound
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status != sdk.WorkflowRunning {
		return sdk.ErrWorkflowNotFound
	}
	for i, w := range r.waiters {
		if w.name == signal {
			r.waiters = append(r.waiters[:i], r.waiters[i+1:]...)
			w.ch <- body
			return nil
		}
	}
	r.signals[signal] = append(r.signals[signal], body)
	return nil
}

// Describe implements sdk.Workflows.
func (e *Engine) Describe(_ context.Context, id string) (sdk.WorkflowInfo, error) {
	e.mu.Lock()
	r, ok := e.runs[id]
	e.mu.Unlock()
	if !ok {
		return sdk.WorkflowInfo{}, sdk.ErrWorkflowNotFound
	}
	return r.info(), nil
}

func (r *run) info() sdk.WorkflowInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	return sdk.WorkflowInfo{ID: r.id, Name: r.name, Status: r.status, Result: r.result, Error: r.errText, Start: r.started, End: r.ended}
}

// Wait blocks until the workflow has finished and returns its state. It
// fails the test when that takes longer than 5 seconds of real time.
func (e *Engine) Wait(t testing.TB, id string) sdk.WorkflowInfo {
	t.Helper()
	e.mu.Lock()
	r, ok := e.runs[id]
	e.mu.Unlock()
	if !ok {
		t.Fatalf("sdktest: no workflow with id %q was started", id)
	}
	select {
	case <-r.done:
	case <-time.After(5 * time.Second):
		t.Fatalf("sdktest: workflow %q did not finish within 5s; it is waiting for a signal or a timeout (Host.Advance)", id)
	}
	return r.info()
}

// WaitWaiting blocks until the workflow waits for a signal, so a test can send
// it without a race. It fails the test after 5 seconds.
func (e *Engine) WaitWaiting(t testing.TB, id, signal string) {
	t.Helper()
	e.mu.Lock()
	r, ok := e.runs[id]
	e.mu.Unlock()
	if !ok {
		t.Fatalf("sdktest: no workflow with id %q was started", id)
	}
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		r.mu.Lock()
		for _, w := range r.waiters {
			if w.name == signal {
				r.mu.Unlock()
				return
			}
		}
		r.mu.Unlock()
	}
	t.Fatalf("sdktest: workflow %q never waited for the signal %q", id, signal)
}

// List implements sdk.WorkflowEngine.
func (e *Engine) List(context.Context) ([]sdk.WorkflowInfo, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []sdk.WorkflowInfo
	for _, r := range e.runs {
		out = append(out, r.info())
	}
	return out, nil
}

// Terminate implements sdk.WorkflowEngine.
func (e *Engine) Terminate(_ context.Context, id, reason string) error {
	e.mu.Lock()
	r, ok := e.runs[id]
	e.mu.Unlock()
	if !ok {
		return sdk.ErrWorkflowNotFound
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status != sdk.WorkflowRunning {
		return nil
	}
	r.terminal, r.status, r.errText, r.ended = true, sdk.WorkflowTerminated, reason, r.e.clock()
	close(r.done)
	for _, w := range r.waiters {
		close(w.ch)
	}
	r.waiters = nil
	return nil
}

// advance moves the workflow clock and ends the waits that ran out.
func (e *Engine) advance(d time.Duration) {
	e.mu.Lock()
	e.now = e.now.Add(d)
	now := e.now
	runs := make([]*run, 0, len(e.runs))
	for _, r := range e.runs {
		runs = append(runs, r)
	}
	e.mu.Unlock()
	for _, r := range runs {
		r.mu.Lock()
		kept := r.waiters[:0]
		for _, w := range r.waiters {
			if !now.Before(w.deadline) {
				close(w.ch)
			} else {
				kept = append(kept, w)
			}
		}
		r.waiters = kept
		r.mu.Unlock()
	}
}

// wctx is the WorkflowContext of one run.
type wctx struct{ r *run }

func (c *wctx) ID() string     { return c.r.id }
func (c *wctx) Now() time.Time { return c.r.e.clock() }
func (c *wctx) Sleep(d time.Duration) error {
	c.r.e.advance(d)
	return nil
}

func (c *wctx) Call(feature, op string, body []byte) ([]byte, error) {
	c.r.mu.Lock()
	c.r.steps++
	key := fmt.Sprintf("wf:%s:%d", c.r.id, c.r.steps)
	c.r.mu.Unlock()
	var res sdk.Response
	e := c.r.e
	e.mu.Lock()
	step, from := e.step, e.owner[c.r.name]
	e.mu.Unlock()
	if step != nil { // the engine was declared against a real kernel or features process
		res = step(context.Background(), from, feature, op, key, body)
	} else {
		var err error
		if e.h == nil {
			return nil, fmt.Errorf("sdktest: the engine has no steps: Declare was not called")
		}
		if res, err = e.h.Call(context.Background(), feature, op, key, body); err != nil {
			return nil, err
		}
	}
	if res.Status == 0 {
		res.Status = 200
	}
	if res.Status >= 200 && res.Status < 300 {
		return res.Body, nil
	}
	return nil, stepError(res)
}

// stepError makes the *sdk.Error that real engines also return from Call.
func stepError(res sdk.Response) error {
	var b struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	_ = json.Unmarshal(res.Body, &b)
	code := b.Error.Code
	if code == "" {
		code = "step_failed"
	}
	return sdk.Err(res.Status, code, b.Error.Message)
}

func (c *wctx) WaitSignal(name string, timeout time.Duration) ([]byte, bool) {
	r := c.r
	r.mu.Lock()
	if q := r.signals[name]; len(q) > 0 {
		body := q[0]
		r.signals[name] = q[1:]
		r.mu.Unlock()
		return body, true
	}
	w := &waiter{name: name, deadline: r.e.clock().Add(timeout), ch: make(chan []byte, 1)}
	r.waiters = append(r.waiters, w)
	r.mu.Unlock()
	body, ok := <-w.ch
	return body, ok
}

// The rest of sdk.WorkflowEngine is not needed by a feature test, but the
// engine satisfies it so that kernel tests can use it too.

// Declare implements sdk.WorkflowEngine. After it, steps run through step (a kernel's
// Dispatch, say) instead of the host's stubs, so the engine can stand in for Temporal in
// tests of a kernel or a features process.
func (e *Engine) Declare(decls []sdk.WorkflowDecl, step sdk.StepFunc) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.step = step
	for _, d := range decls {
		e.decls[d.Name] = d.Workflow
		e.owner[d.Name] = d.Feature
	}
	return nil
}

// Run implements sdk.Runner: there is nothing to connect.
func (e *Engine) Run(ctx context.Context) error { sdk.Ready(ctx); <-ctx.Done(); return nil }

// Check implements sdk.WorkflowEngine.
func (e *Engine) Check(context.Context) error { return nil }

var _ sdk.WorkflowEngine = (*Engine)(nil)
