package sdktest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// payment is the worked example: hold money, wait for a confirmation, capture;
// release the hold when the confirmation does not come.
type payment struct{}

func (payment) Name() string { return "payment" }
func (payment) Init(h sdk.Host) error {
	h.Workflow(sdk.Workflow{
		Name: "payment.collect",
		Triggers: []sdk.Trigger{
			{Topic: "deposit.requested", IDFrom: "order_id"},
			{Topic: "payment.confirmed", IDFrom: "order_id", Signal: "payment.confirmed"},
		},
		Run: func(w sdk.WorkflowContext, in []byte) ([]byte, error) {
			if _, err := w.Call("wallet", "hold", in); err != nil {
				return nil, err
			}
			if _, ok := w.WaitSignal("payment.confirmed", 10*time.Minute); !ok {
				w.Call("wallet", "release", in)
				return nil, sdk.Err(408, "timeout", "payment not confirmed")
			}
			return w.Call("wallet", "capture", in)
		},
	})
	return nil
}

func ok(body string) sdk.Handler {
	return func(context.Context, sdk.Request) sdk.Response { return sdk.Response{Status: 200, Body: []byte(body)} }
}

func TestWorkflowStartedByEventAndConfirmedBySignal(t *testing.T) {
	h := New(t, payment{})
	h.Stub("wallet", "hold", ok("held"))
	h.Stub("wallet", "capture", ok("captured"))
	bus := h.Bus()
	if err := bus.Publish(context.Background(), sdk.Event{Topic: "deposit.requested", Payload: []byte(`{"order_id":"o1"}`)}); err != nil {
		t.Fatal(err)
	}
	h.Engine().WaitWaiting(t, "o1", "payment.confirmed")
	// A repeated event does not start a second workflow.
	bus.Publish(context.Background(), sdk.Event{Topic: "deposit.requested", Payload: []byte(`{"order_id":"o1"}`)})
	if err := bus.Publish(context.Background(), sdk.Event{Topic: "payment.confirmed", Payload: []byte(`{"order_id":"o1"}`)}); err != nil {
		t.Fatal(err)
	}
	info := h.Engine().Wait(t, "o1")
	if info.Status != sdk.WorkflowCompleted || string(info.Result) != "captured" {
		t.Fatalf("%+v", info)
	}
	holds := 0
	for _, c := range h.Calls {
		if c.Op == "hold" {
			holds++
			if c.Key != "wf:o1:1" {
				t.Fatalf("the step key must be stable and name the workflow: %q", c.Key)
			}
		}
	}
	if holds != 1 {
		t.Fatalf("hold ran %d times", holds)
	}
}

func TestWorkflowTimeoutReleasesTheHold(t *testing.T) {
	h := New(t, payment{})
	h.Stub("wallet", "hold", ok("held"))
	h.Stub("wallet", "release", ok("released"))
	started, err := h.Workflows().Start(context.Background(), "payment.collect", "o2", []byte(`{}`))
	if err != nil || !started {
		t.Fatalf("%v %v", started, err)
	}
	h.Engine().WaitWaiting(t, "o2", "payment.confirmed")
	h.Advance(11 * time.Minute)
	info := h.Engine().Wait(t, "o2")
	if info.Status != sdk.WorkflowFailed || info.Error == "" {
		t.Fatalf("%+v", info)
	}
	released := false
	for _, c := range h.Calls {
		released = released || c.Op == "release"
	}
	if !released {
		t.Fatal("the compensation did not run")
	}
}

func TestStepFailureComesBackAsSdkError(t *testing.T) {
	h := New(t, payment{})
	h.Stub("wallet", "hold", func(context.Context, sdk.Request) sdk.Response {
		return sdk.Fail(402, "insufficient_funds", "no money")
	})
	h.Workflows().Start(context.Background(), "payment.collect", "o3", nil)
	info := h.Engine().Wait(t, "o3")
	if info.Status != sdk.WorkflowFailed {
		t.Fatalf("%+v", info)
	}
	if info.Error == "" {
		t.Fatal("the error text is kept")
	}
}

func TestSignalAndDescribeUnknown(t *testing.T) {
	h := New(t, payment{})
	if err := h.Workflows().Signal(context.Background(), "nope", "x", nil); !errors.Is(err, sdk.ErrWorkflowNotFound) {
		t.Fatalf("got %v", err)
	}
	if _, err := h.Workflows().Describe(context.Background(), "nope"); !errors.Is(err, sdk.ErrWorkflowNotFound) {
		t.Fatalf("got %v", err)
	}
	if _, err := h.Workflows().Start(context.Background(), "unknown", "x", nil); err == nil {
		t.Fatal("starting a workflow nobody declared is an error")
	}
}

func TestTriggerIDRules(t *testing.T) {
	cases := []struct {
		t       sdk.Trigger
		payload string
		want    string
		fail    bool
	}{
		{sdk.Trigger{Topic: "t", IDFrom: "order_id"}, `{"order_id":"a1"}`, "a1", false},
		{sdk.Trigger{Topic: "t", IDFrom: "order.id"}, `{"order":{"id":42}}`, "42", false},
		{sdk.Trigger{Topic: "t", IDFrom: "order_id"}, `{"x":1}`, "", true},
		{sdk.Trigger{Topic: "t", IDFrom: "order_id"}, `not json`, "", true},
		{sdk.Trigger{Topic: "t", IDFrom: "order_id"}, `{"order_id":""}`, "", true},
		{sdk.Trigger{Topic: "t", IDFrom: "order_id"}, `{"order_id":{"a":1}}`, "", true},
	}
	for _, c := range cases {
		got, err := sdk.TriggerID("w", c.t, []byte(c.payload))
		if (err != nil) != c.fail || got != c.want {
			t.Errorf("%s %s: got %q, %v", c.t.IDFrom, c.payload, got, err)
		}
	}
	a, _ := sdk.TriggerID("w", sdk.Trigger{Topic: "t"}, []byte(`{"a":1}`))
	b, _ := sdk.TriggerID("w", sdk.Trigger{Topic: "t"}, []byte(`{"a":1}`))
	c, _ := sdk.TriggerID("w", sdk.Trigger{Topic: "t"}, []byte(`{"a":2}`))
	if a != b || a == c {
		t.Fatalf("a hash id must repeat for equal payloads and differ for others: %s %s %s", a, b, c)
	}
}

func TestValidateWorkflow(t *testing.T) {
	run := func(sdk.WorkflowContext, []byte) ([]byte, error) { return nil, nil }
	for name, w := range map[string]sdk.Workflow{
		"no name":          {Run: run},
		"space in name":    {Name: "a b", Run: run},
		"no run":           {Name: "a"},
		"trigger no topic": {Name: "a", Run: run, Triggers: []sdk.Trigger{{IDFrom: "x"}}},
		"signal needs id":  {Name: "a", Run: run, Triggers: []sdk.Trigger{{Topic: "t", Signal: "s"}}},
		"negative timeout": {Name: "a", Run: run, RunTimeout: -1},
	} {
		if sdk.ValidateWorkflow(w) == nil {
			t.Errorf("%s should be refused", name)
		}
	}
	if err := sdk.ValidateWorkflow(sdk.Workflow{Name: "payment.collect", Run: run}); err != nil {
		t.Fatal(err)
	}
}
