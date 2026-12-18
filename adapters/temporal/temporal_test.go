package temporal

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/gopcorn/kernel/sdk"
)

func payment() sdk.WorkflowDecl {
	return sdk.WorkflowDecl{Feature: "payment", Workflow: sdk.Workflow{
		Name: "payment.collect",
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
	}}
}

// calls records what the steps did, in order.
type calls struct{ ops []string }

func (c *calls) step(failHold int) sdk.StepFunc {
	holds := 0
	return func(_ context.Context, from, feature, op, key string, body []byte) sdk.Response {
		c.ops = append(c.ops, from+">"+feature+"."+op+" "+key)
		if op == "hold" {
			holds++
			if holds <= failHold {
				return sdk.Fail(503, "feature_off", "off")
			}
		}
		return sdk.Response{Status: 200, Body: []byte(op + "-done")}
	}
}

func testEnv(t *testing.T, c *calls, failHold int) *testsuite.TestWorkflowEnvironment {
	t.Helper()
	e := New(Config{StepAttempts: 3}, nil)
	if err := e.Declare([]sdk.WorkflowDecl{payment()}, c.step(failHold)); err != nil {
		t.Fatal(err)
	}
	var s testsuite.WorkflowTestSuite
	env := s.NewTestWorkflowEnvironment()
	env.RegisterWorkflowWithOptions(e.workflowFunc(payment()), workflow.RegisterOptions{Name: "payment.collect"})
	env.RegisterActivityWithOptions(e.stepFunc(c.step(failHold)), registerName(stepActivity))
	return env
}

func TestWorkflowConfirmedBySignal(t *testing.T) {
	c := &calls{}
	env := testEnv(t, c, 0)
	env.RegisterDelayedCallback(func() { env.SignalWorkflow("payment.confirmed", []byte("ok")) }, time.Minute)
	env.ExecuteWorkflow("payment.collect", []byte(`{"order":1}`))
	if !env.IsWorkflowCompleted() || env.GetWorkflowError() != nil {
		t.Fatalf("%v", env.GetWorkflowError())
	}
	var out []byte
	_ = env.GetWorkflowResult(&out)
	if string(out) != "capture-done" {
		t.Fatalf("result %q", out)
	}
	if len(c.ops) != 2 || !strings.HasPrefix(c.ops[0], "payment>wallet.hold wf:") || !strings.HasPrefix(c.ops[1], "payment>wallet.capture") {
		t.Fatalf("steps: %v", c.ops)
	}
}

func TestWorkflowCompensatesOnTimeout(t *testing.T) {
	c := &calls{}
	env := testEnv(t, c, 0)
	env.ExecuteWorkflow("payment.collect", []byte(`{}`))
	err := env.GetWorkflowError()
	if err == nil || !strings.Contains(err.Error(), "payment not confirmed") {
		t.Fatalf("got %v", err)
	}
	if got := strings.Join(c.ops, "|"); !strings.Contains(got, "wallet.release") || strings.Contains(got, "capture") {
		t.Fatalf("steps: %v", c.ops)
	}
}

func TestSignalBeforeTheWaitIsNotLost(t *testing.T) {
	c := &calls{}
	env := testEnv(t, c, 0)
	env.RegisterDelayedCallback(func() { env.SignalWorkflow("payment.confirmed", []byte("early")) }, 0)
	env.ExecuteWorkflow("payment.collect", []byte(`{}`))
	if env.GetWorkflowError() != nil {
		t.Fatalf("%v", env.GetWorkflowError())
	}
}

func TestStepIsRetriedOn503AndNotOn4xx(t *testing.T) {
	c := &calls{}
	env := testEnv(t, c, 2) // hold answers 503 twice, then works
	env.RegisterDelayedCallback(func() { env.SignalWorkflow("payment.confirmed", nil) }, 5*time.Minute)
	env.ExecuteWorkflow("payment.collect", []byte(`{}`))
	if env.GetWorkflowError() != nil {
		t.Fatalf("a 503 must be retried: %v", env.GetWorkflowError())
	}
	holds := 0
	for _, o := range c.ops {
		if strings.Contains(o, ".hold") {
			holds++
		}
	}
	if holds != 3 {
		t.Fatalf("hold ran %d times, want 3", holds)
	}

	// A 402 is a refusal: it comes back to the workflow code at once, as an *sdk.Error.
	var seen error
	d := sdk.WorkflowDecl{Feature: "f", Workflow: sdk.Workflow{Name: "refused", Run: func(w sdk.WorkflowContext, in []byte) ([]byte, error) {
		_, seen = w.Call("wallet", "hold", in)
		return nil, seen
	}}}
	e := New(Config{StepAttempts: 5}, nil)
	n := 0
	step := func(context.Context, string, string, string, string, []byte) sdk.Response {
		n++
		return sdk.Fail(402, "insufficient_funds", "no money")
	}
	var s testsuite.WorkflowTestSuite
	env2 := s.NewTestWorkflowEnvironment()
	env2.RegisterWorkflowWithOptions(e.workflowFunc(d), workflow.RegisterOptions{Name: "refused"})
	env2.RegisterActivityWithOptions(e.stepFunc(step), registerName(stepActivity))
	env2.ExecuteWorkflow("refused", nil)
	var se *sdk.Error
	if !errors.As(seen, &se) || se.Status != 402 || se.Code != "insufficient_funds" || se.Message != "no money" {
		t.Fatalf("got %#v", seen)
	}
	if n != 1 {
		t.Fatalf("a 4xx must not be retried, ran %d times", n)
	}
	if env2.GetWorkflowError() == nil {
		t.Fatal("the workflow returned the error, so it fails")
	}
}

func TestSleepAndNow(t *testing.T) {
	d := sdk.WorkflowDecl{Feature: "f", Workflow: sdk.Workflow{Name: "nap", Run: func(w sdk.WorkflowContext, in []byte) ([]byte, error) {
		a := w.Now()
		if err := w.Sleep(time.Hour); err != nil {
			return nil, err
		}
		return []byte(w.Now().Sub(a).String()), nil
	}}}
	e := New(Config{}, nil)
	var s testsuite.WorkflowTestSuite
	env := s.NewTestWorkflowEnvironment()
	env.RegisterWorkflowWithOptions(e.workflowFunc(d), workflow.RegisterOptions{Name: "nap"})
	env.ExecuteWorkflow("nap", nil)
	var out []byte
	if err := env.GetWorkflowResult(&out); err != nil || string(out) != "1h0m0s" {
		t.Fatalf("%v %q", err, out)
	}
}

func TestDeclareRefusesDuplicatesAndLateCalls(t *testing.T) {
	e := New(Config{}, nil)
	if err := e.Declare([]sdk.WorkflowDecl{payment()}, nil); err != nil {
		t.Fatal(err)
	}
	other := payment()
	other.Feature = "other"
	if err := e.Declare([]sdk.WorkflowDecl{other}, nil); err == nil || !strings.Contains(err.Error(), "declared by payment and by other") {
		t.Fatalf("got %v", err)
	}
	e.started = true
	if err := e.Declare(nil, nil); err == nil {
		t.Fatal("declaring after the worker started must fail")
	}
}

func TestPortsFailClearlyWhenNotConnected(t *testing.T) {
	e := New(Config{}, nil)
	if err := e.Declare([]sdk.WorkflowDecl{payment()}, nil); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := e.Start(ctx, "payment.collect", "x", nil); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("got %v", err)
	}
	if _, err := e.Start(ctx, "unknown", "x", nil); err == nil || !strings.Contains(err.Error(), "no workflow") {
		t.Fatalf("got %v", err)
	}
	if e.Check(ctx) == nil {
		t.Fatal("Check must fail before the worker connects")
	}
}

func TestRetryableStatuses(t *testing.T) {
	for st, want := range map[int]bool{200: false, 400: false, 401: false, 402: false, 404: false, 408: true, 429: true, 500: true, 503: true, 504: true} {
		if retryable(st) != want {
			t.Errorf("%d: got %v", st, !want)
		}
	}
}

func TestConfig(t *testing.T) {
	c := Config{}.Defaults()
	if c.Address != "127.0.0.1:7233" || c.Namespace != "default" || c.TaskQueue != "kernel" || c.StepTimeout != 30*time.Second || c.StepAttempts != 10 {
		t.Fatalf("%+v", c)
	}
	for name, bad := range map[string]Config{
		"cert without key": {TLS: TLS{Enabled: true, CertFile: "c"}},
		"tls files off":    {TLS: TLS{CAFile: "ca"}},
		"api key no tls":   {APIKeyFile: "/k"},
		"negative":         {StepAttempts: -1},
		"space in queue":   {TaskQueue: "a b"},
	} {
		if bad.Validate() == nil {
			t.Errorf("%s should be refused", name)
		}
	}
	var cfg Config
	env := map[string]string{"TEMPORAL_ENABLED": "true", "TEMPORAL_ADDRESS": "t:7233", "TEMPORAL_TLS": "true", "TEMPORAL_API_KEY_FILE": "/run/key", "TEMPORAL_TASK_QUEUE": "prod"}
	if err := cfg.ApplyEnv(func(k string) string { return env[k] }); err != nil || !cfg.Enabled || cfg.Address != "t:7233" || cfg.TaskQueue != "prod" {
		t.Fatalf("%v %+v", err, cfg)
	}
	if (&Config{}).ApplyEnv(func(k string) string { return map[string]string{"TEMPORAL_ENABLED": "maybe"}[k] }) == nil {
		t.Fatal("bad boolean")
	}
	if _, err := (Config{TLS: TLS{Enabled: true, CAFile: "/no/such"}}).tlsConfig(); err == nil {
		t.Fatal("a missing CA file is an error")
	}
	if _, err := (Config{APIKeyFile: "/no/such"}).apiKey(); err == nil {
		t.Fatal("a missing key file is an error")
	}
}

func TestMetricsText(t *testing.T) {
	e := New(Config{}, nil)
	h := handler{r: e.met}.WithTags(map[string]string{"task_queue": "kernel"})
	h.Counter("temporal_request").Inc(2)
	h.Counter("temporal_request").Inc(1)
	h.Gauge("worker-task-slots").Update(5)
	h.Timer("request_latency").Record(1500 * time.Millisecond)
	var b bytes.Buffer
	e.WritePrometheus(&b)
	for _, want := range []string{`temporal_request_total{task_queue="kernel"} 3`, `temporal_worker_task_slots{task_queue="kernel"} 5`,
		`temporal_request_latency_seconds_total{task_queue="kernel"} 1.5`, `temporal_request_latency_recordings_total{task_queue="kernel"} 1`} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in\n%s", want, b.String())
		}
	}
}
