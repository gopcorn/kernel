// sdk/workflow.go: long-running, restartable processes made of steps.
package sdk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Workflow is a process that can last minutes or days and survives restarts:
// a payment that waits for a confirmation, an order that moves through
// several features. A feature declares it with Host.Workflow in Init. The kernel
// runs it on a workflow engine (Temporal, for the ready-made kernel).
//
// Run is replayed after a restart, so it must be deterministic: use only
// the WorkflowContext. No time.Now, random numbers, goroutines, maps iterated
// in an order that matters, or direct database and network calls. Put such
// work in an operation and call it with w.Call; that call is a step, its result
// is recorded and not repeated on replay.
//
//	h.Workflow(sdk.Workflow{
//		Name:     "payment.collect",
//		Triggers: []sdk.Trigger{{Topic: "deposit.requested", IDFrom: "order_id"}},
//		Run: func(w sdk.WorkflowContext, in []byte) ([]byte, error) {
//			if _, err := w.Call("wallet", "hold", in); err != nil {
//				return nil, err
//			}
//			if _, ok := w.WaitSignal("payment.confirmed", 10*time.Minute); !ok {
//				w.Call("wallet", "release", in) // compensation
//				return nil, sdk.Err(408, "timeout", "payment not confirmed")
//			}
//			return w.Call("wallet", "capture", in)
//		},
//	})
type Workflow struct {
	// Name identifies the workflow in the kernel. It must be unique across
	// all features, so prefix it with the feature: "payment.collect".
	Name string
	// Triggers start this workflow (or signal a running one) for each event
	// on a topic.
	Triggers []Trigger
	// Run is the workflow. Its result is kept by the engine. An error ends the workflow as failed.
	Run func(w WorkflowContext, in []byte) ([]byte, error)
	// RunTimeout ends the workflow as timed out after this long. Zero means no limit.
	RunTimeout time.Duration
}

// Trigger connects a bus topic to a workflow. The payload of the event must be
// JSON when IDFrom is set.
//
// Events have no id and arrive at least once, so the id of the workflow must
// come from the payload. Starting a workflow whose id was used before does
// nothing (the engine refuses the duplicate), which makes a repeated event harmless.
type Trigger struct {
	Topic string
	// IDFrom is the field of the JSON payload that holds the workflow id. A
	// dotted path reaches into objects: "order.id". When it is empty and Signal
	// is empty, the id is a hash of the whole payload, so only identical
	// payloads count as repeats.
	IDFrom string
	// Signal, when set, sends the event to a running workflow as a signal of
	// this name instead of starting one. IDFrom is then required: it names
	// the workflow to signal. The event payload is the signal's body.
	Signal string
}

// WorkflowContext is what workflow code may use. Everything else is
// non-deterministic.
type WorkflowContext interface {
	// Call runs an operation of a feature as a step. The step is retried by
	// the engine when it fails in a way that a retry can fix (a 5xx answer, a
	// timeout, a feature that is switched off), and gives up at once on a
	// 4xx answer. A failure comes back as an *Error. A step can run more than
	// once, so the operation must be safe to repeat: it receives the key
	// "wf:<workflow id>:<step>" in Request.Key, the same for every attempt.
	Call(feature, op string, body []byte) ([]byte, error)
	// Sleep waits for d without holding a thread; it survives restarts.
	Sleep(d time.Duration) error
	// WaitSignal waits for a signal of this name for at most timeout, and
	// returns its body. ok is false when the time ran out. A signal that
	// arrived earlier is not lost.
	WaitSignal(name string, timeout time.Duration) (body []byte, ok bool)
	// Now is the time of the workflow. It is the same on replay.
	Now() time.Time
	// ID is the workflow id.
	ID() string
}

// Workflows starts and controls workflows from the code of an operation or an
// event handler. Host.Workflows returns it. It works the same in the kernel's
// process and in a features process.
type Workflows interface {
	// Start starts the workflow name with the id id and the input in. When a
	// workflow with this id exists (running or finished) it does nothing and
	// returns started == false, so a repeated call is safe.
	Start(ctx context.Context, name, id string, in []byte) (started bool, err error)
	// Signal sends a signal to a running workflow. It returns ErrWorkflowNotFound
	// when there is none with this id.
	Signal(ctx context.Context, id, signal string, body []byte) error
	// Describe says where a workflow is. It returns ErrWorkflowNotFound when
	// there is none with this id.
	Describe(ctx context.Context, id string) (WorkflowInfo, error)
}

// WorkflowInfo is the state of one workflow.
type WorkflowInfo struct {
	ID     string
	Name   string
	Status WorkflowStatus
	Result []byte // set when Status is WorkflowCompleted
	Error  string // set when it failed
	Start  time.Time
	End    time.Time // zero while running
}

// WorkflowStatus is where a workflow is.
type WorkflowStatus string

const (
	WorkflowRunning    WorkflowStatus = "running"
	WorkflowCompleted  WorkflowStatus = "completed"
	WorkflowFailed     WorkflowStatus = "failed"
	WorkflowCanceled   WorkflowStatus = "canceled"
	WorkflowTerminated WorkflowStatus = "terminated"
	WorkflowTimedOut   WorkflowStatus = "timed_out"
)

// Errors of the Workflows port.
var (
	// ErrWorkflowNotFound is returned when no workflow has the id.
	ErrWorkflowNotFound = errors.New("workflow not found")
	// ErrNoWorkflowEngine is returned when this kernel runs no workflow engine.
	ErrNoWorkflowEngine = errors.New("this kernel has no workflow engine (set temporal.enabled in the config)")
)

// WorkflowDecl is a workflow with the feature that declared it.
type WorkflowDecl struct {
	Feature string
	Workflow
}

// StepFunc runs one step of a workflow: an operation of a feature, called on
// behalf of the feature that declared the workflow. The kernel gives the engine
// one, built on Dispatch, so the timeout, limits, circuit breaker, metrics and
// tracing apply to every step. key is the idempotency key of the step.
type StepFunc func(ctx context.Context, from, feature, op, key string, body []byte) Response

// WorkflowEngine is what the kernel needs from a workflow system. The
// Temporal adapter implements it; sdktest has an in-memory one.
//
// Run is a Runner: it connects, runs the worker and returns when ctx is
// cancelled. Declare is called once, before Run, with every declared workflow.
type WorkflowEngine interface {
	Workflows
	Runner
	Declare(decls []WorkflowDecl, step StepFunc) error
	List(ctx context.Context) ([]WorkflowInfo, error)
	Terminate(ctx context.Context, id, reason string) error
	// Check reports whether the engine can be used now (connected). The kernel
	// uses it for /readyz.
	Check(ctx context.Context) error
}

// ValidateWorkflow checks a declaration, as the kernel does at startup.
func ValidateWorkflow(w Workflow) error {
	if w.Name == "" || strings.ContainsAny(w.Name, " \t\n/") {
		return fmt.Errorf("workflow name %q must be set and have no spaces or slashes", w.Name)
	}
	if w.Run == nil {
		return fmt.Errorf("workflow %s: Run is nil", w.Name)
	}
	if w.RunTimeout < 0 {
		return fmt.Errorf("workflow %s: RunTimeout is negative", w.Name)
	}
	for _, t := range w.Triggers {
		if t.Topic == "" {
			return fmt.Errorf("workflow %s: a trigger needs a topic", w.Name)
		}
		if t.Signal != "" && t.IDFrom == "" {
			return fmt.Errorf("workflow %s: the trigger on %s signals a workflow, so it needs IDFrom to say which", w.Name, t.Topic)
		}
	}
	return nil
}

// TriggerID finds the workflow id for an event of trigger t.
func TriggerID(workflow string, t Trigger, payload []byte) (string, error) {
	if t.IDFrom == "" {
		sum := sha256.Sum256(payload)
		return workflow + ":" + hex.EncodeToString(sum[:8]), nil
	}
	var doc any
	if err := json.Unmarshal(payload, &doc); err != nil {
		return "", fmt.Errorf("the payload on %s is not JSON, so IDFrom %q cannot be read: %w", t.Topic, t.IDFrom, err)
	}
	for _, part := range strings.Split(t.IDFrom, ".") {
		m, ok := doc.(map[string]any)
		if !ok {
			return "", fmt.Errorf("the payload on %s has no field %q", t.Topic, t.IDFrom)
		}
		doc, ok = m[part]
		if !ok {
			return "", fmt.Errorf("the payload on %s has no field %q", t.Topic, t.IDFrom)
		}
	}
	switch v := doc.(type) {
	case string:
		if v != "" {
			return v, nil
		}
	case float64:
		return fmt.Sprintf("%.0f", v), nil
	}
	return "", fmt.Errorf("the field %q of the payload on %s must be a non-empty string or a number", t.IDFrom, t.Topic)
}

// TriggerHandler returns the event handler that applies trigger t of workflow
// w: it starts the workflow, or signals one. engine is looked up when an event
// arrives, because the engine may not exist yet when Init runs; it can return
// nil, and the event then fails and is retried by the bus.
func TriggerHandler(w Workflow, t Trigger, engine func() Workflows) EventHandler {
	return func(ctx context.Context, e Event) error {
		wf := engine()
		if wf == nil {
			return ErrNoWorkflowEngine
		}
		id, err := TriggerID(w.Name, t, e.Payload)
		if err != nil {
			return err
		}
		if t.Signal != "" {
			err := wf.Signal(ctx, id, t.Signal, e.Payload)
			if errors.Is(err, ErrWorkflowNotFound) {
				return nil // nothing is waiting for it: a signal for a workflow that is gone is not an error
			}
			return err
		}
		_, err = wf.Start(ctx, w.Name, id, e.Payload)
		return err
	}
}
