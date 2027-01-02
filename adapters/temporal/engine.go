package temporal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"sync"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	tclient "go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/gopcorn/kernel/sdk"
	"go.opentelemetry.io/otel/trace"
	otelcontrib "go.temporal.io/sdk/contrib/opentelemetry"
)

// stepActivity is the name of the one activity that runs every step.
const stepActivity = "kernel.step"

// stepInput is what a step sends to the activity.
type stepInput struct {
	From    string // the feature that declared the workflow
	Feature string
	Op      string
	Body    []byte
}

// Engine is the Temporal workflow engine. Use New. It implements
// sdk.WorkflowEngine and is a kernel.MetricsSource.
type Engine struct {
	cfg Config
	log *slog.Logger
	met *registry

	mu      sync.RWMutex
	client  tclient.Client // set while the worker runs
	decls   map[string]sdk.WorkflowDecl
	step    sdk.StepFunc
	started bool // Run was called once; Declare after that is refused
	tp      trace.TracerProvider
}

// TracerSource is anything that has a trace provider: adapters/otel's Tracer.
type TracerSource interface{ Provider() trace.TracerProvider }

// Trace makes the engine trace workflows and steps with the provider of src.
// A workflow that starts inside a traced request joins the request's trace, and
// each step is a child of the workflow run, so a request, its workflow and the
// operations that the steps call show as one trace. Call it before Run. A nil
// src, or one without a provider, leaves tracing off.
func (e *Engine) Trace(src TracerSource) *Engine {
	if src != nil {
		e.mu.Lock()
		e.tp = src.Provider()
		e.mu.Unlock()
	}
	return e
}

// New returns an engine. It does not connect: Run does. log may be nil.
func New(cfg Config, log *slog.Logger) *Engine {
	if log == nil {
		log = slog.Default()
	}
	return &Engine{cfg: cfg.Defaults(), log: log.With("component", "temporal"), met: newRegistry(), decls: map[string]sdk.WorkflowDecl{}}
}

// WritePrometheus writes the metrics of the Temporal SDK.
func (e *Engine) WritePrometheus(w io.Writer) { e.met.WritePrometheus(w) }

// Declare records the workflows to run. It must be called before Run.
func (e *Engine) Declare(decls []sdk.WorkflowDecl, step sdk.StepFunc) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.started {
		return errors.New("workflows must be declared before the worker starts")
	}
	for _, d := range decls {
		if other, dup := e.decls[d.Name]; dup {
			return fmt.Errorf("workflow %s is declared by %s and by %s", d.Name, other.Feature, d.Feature)
		}
		e.decls[d.Name] = d
	}
	e.step = step
	return nil
}

func (e *Engine) dial() (tclient.Client, error) {
	cfg := e.cfg
	tlsCfg, err := cfg.TLSConfig()
	if err != nil {
		return nil, sdk.Fatal(err) // a restart cannot fix a missing file
	}
	opts := tclient.Options{
		HostPort: cfg.Address, Namespace: cfg.Namespace, Identity: cfg.Identity,
		Logger: slogAdapter{e.log}, MetricsHandler: handler{r: e.met},
	}
	if tlsCfg != nil {
		opts.ConnectionOptions.TLS = tlsCfg
	}
	e.mu.RLock()
	tp := e.tp
	e.mu.RUnlock()
	if tp != nil {
		ti, err := otelcontrib.NewTracingInterceptor(otelcontrib.TracerOptions{Tracer: tp.Tracer("github.com/gopcorn/kernel/temporal")})
		if err != nil {
			return nil, sdk.Fatal(err)
		}
		opts.Interceptors = append(opts.Interceptors, ti)
	}
	if cfg.APIKeyFile != "" {
		if _, err := cfg.APIKey(); err != nil {
			return nil, sdk.Fatal(err)
		}
		opts.Credentials = tclient.NewAPIKeyDynamicCredentials(func(context.Context) (string, error) { return cfg.APIKey() })
	}
	return tclient.DialContext(context.Background(), opts)
}

// Run connects, runs the worker and blocks until ctx is cancelled. A
// failure to connect is returned, and the kernel's supervisor tries again after a pause.
func (e *Engine) Run(ctx context.Context) error {
	e.mu.Lock()
	e.started = true
	decls := make([]sdk.WorkflowDecl, 0, len(e.decls))
	for _, d := range e.decls {
		decls = append(decls, d)
	}
	step := e.step
	e.mu.Unlock()
	sort.Slice(decls, func(i, j int) bool { return decls[i].Name < decls[j].Name })

	c, err := e.dial()
	if err != nil {
		return fmt.Errorf("connect to temporal at %s: %w", e.cfg.Address, err)
	}
	defer c.Close()

	fatal := make(chan error, 1)
	w := worker.New(c, e.cfg.TaskQueue, worker.Options{
		Identity:                               e.cfg.Identity,
		MaxConcurrentActivityExecutionSize:     e.cfg.MaxConcurrentActivities,
		MaxConcurrentWorkflowTaskExecutionSize: e.cfg.MaxConcurrentWorkflowTasks,
		OnFatalError: func(err error) {
			select {
			case fatal <- err:
			default:
			}
		},
	})
	for _, d := range decls {
		w.RegisterWorkflowWithOptions(e.workflowFunc(d), workflow.RegisterOptions{Name: d.Name})
	}
	w.RegisterActivityWithOptions(e.stepFunc(step), activity.RegisterOptions{Name: stepActivity})
	if err := w.Start(); err != nil {
		return fmt.Errorf("start the temporal worker: %w", err)
	}
	e.mu.Lock()
	e.client = c
	e.mu.Unlock()
	e.log.Info("workflow worker started", "address", e.cfg.Address, "namespace", e.cfg.Namespace, "task_queue", e.cfg.TaskQueue, "workflows", len(decls))
	sdk.Ready(ctx)

	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-fatal:
	}
	e.mu.Lock()
	e.client = nil
	e.mu.Unlock()
	w.Stop()
	return runErr
}

// stepFunc is the activity: it runs one operation through the kernel.
func (e *Engine) stepFunc(step sdk.StepFunc) func(ctx context.Context, in stepInput) ([]byte, error) {
	return func(ctx context.Context, in stepInput) ([]byte, error) {
		if step == nil {
			return nil, temporal.NewNonRetryableApplicationError("the engine has no step function", "step", nil)
		}
		info := activity.GetInfo(ctx)
		key := fmt.Sprintf("wf:%s:%s", info.WorkflowExecution.ID, info.ActivityID)
		res := step(ctx, in.From, in.Feature, in.Op, key, in.Body)
		if res.Status == 0 {
			res.Status = 200
		}
		if res.Status >= 200 && res.Status < 300 {
			return res.Body, nil
		}
		msg := fmt.Sprintf("%s.%s answered %d", in.Feature, in.Op, res.Status)
		if retryable(res.Status) {
			return nil, temporal.NewApplicationError(msg, "step_retry", res.Status, res.Body)
		}
		return nil, temporal.NewNonRetryableApplicationError(msg, "step_refused", nil, res.Status, res.Body)
	}
}

// retryable says which answers a retry can fix: the server failed, timed out,
// asked to slow down, or the feature is switched off or its circuit is open.
func retryable(status int) bool {
	return status >= 500 || status == 408 || status == 429
}

// workflowFunc wraps the code of a declared workflow.
func (e *Engine) workflowFunc(d sdk.WorkflowDecl) func(ctx workflow.Context, in []byte) ([]byte, error) {
	return func(ctx workflow.Context, in []byte) ([]byte, error) {
		out, err := d.Run(&wfContext{ctx: ctx, feature: d.Feature, cfg: e.cfg}, in)
		if err != nil {
			var se *sdk.Error
			if errors.As(err, &se) {
				return nil, temporal.NewNonRetryableApplicationError(se.Error(), se.Code, nil, se.Status)
			}
			return nil, err
		}
		return out, nil
	}
}

// wfContext is the sdk.WorkflowContext on Temporal.
type wfContext struct {
	ctx     workflow.Context
	feature string
	cfg     Config
}

func (c *wfContext) ID() string     { return workflow.GetInfo(c.ctx).WorkflowExecution.ID }
func (c *wfContext) Now() time.Time { return workflow.Now(c.ctx) }
func (c *wfContext) Sleep(d time.Duration) error {
	return workflow.Sleep(c.ctx, d)
}

func (c *wfContext) Call(feature, op string, body []byte) ([]byte, error) {
	actx := workflow.WithActivityOptions(c.ctx, workflow.ActivityOptions{
		StartToCloseTimeout: c.cfg.StepTimeout,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval: time.Second, BackoffCoefficient: 2, MaximumInterval: c.cfg.StepBackoffMax, MaximumAttempts: int32(c.cfg.StepAttempts),
		},
	})
	var out []byte
	err := workflow.ExecuteActivity(actx, stepActivity, stepInput{From: c.feature, Feature: feature, Op: op, Body: body}).Get(actx, &out)
	if err != nil {
		return nil, stepError(feature, op, err)
	}
	return out, nil
}

// stepError turns what Temporal reports into the *sdk.Error that a workflow can inspect.
func stepError(feature, op string, err error) error {
	var app *temporal.ApplicationError
	if errors.As(err, &app) {
		var status int
		var body []byte
		if app.Details(&status, &body) == nil && status != 0 {
			code, msg := errorBody(body)
			if code == "" {
				code = "step_failed"
			}
			if msg == "" {
				msg = fmt.Sprintf("%s.%s answered %d", feature, op, status)
			}
			return sdk.Err(status, code, msg)
		}
	}
	var to *temporal.TimeoutError
	if errors.As(err, &to) {
		return sdk.Err(504, "step_timeout", fmt.Sprintf("%s.%s did not answer in time", feature, op))
	}
	return sdk.Err(502, "step_failed", fmt.Sprintf("%s.%s: %v", feature, op, err))
}

func (c *wfContext) WaitSignal(name string, timeout time.Duration) ([]byte, bool) {
	ch := workflow.GetSignalChannel(c.ctx, name)
	sel := workflow.NewSelector(c.ctx)
	var body []byte
	got := false
	timerCtx, cancel := workflow.WithCancel(c.ctx)
	defer cancel()
	sel.AddReceive(ch, func(rc workflow.ReceiveChannel, _ bool) {
		rc.Receive(c.ctx, &body)
		got = true
	})
	if timeout > 0 {
		sel.AddFuture(workflow.NewTimer(timerCtx, timeout), func(f workflow.Future) { _ = f.Get(c.ctx, nil) })
	}
	sel.Select(c.ctx)
	return body, got
}

// --- the Workflows port ---

func (e *Engine) conn() (tclient.Client, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.client == nil {
		return nil, errors.New("the workflow worker is not connected to temporal")
	}
	return e.client, nil
}

// Check says whether the worker is connected and temporal answers.
func (e *Engine) Check(ctx context.Context) error {
	c, err := e.conn()
	if err != nil {
		return err
	}
	_, err = c.CheckHealth(ctx, &tclient.CheckHealthRequest{})
	return err
}

// Start implements sdk.Workflows.
func (e *Engine) Start(ctx context.Context, name, id string, in []byte) (bool, error) {
	e.mu.RLock()
	d, known := e.decls[name]
	e.mu.RUnlock()
	if !known {
		return false, fmt.Errorf("no workflow %q is declared in this process", name)
	}
	c, err := e.conn()
	if err != nil {
		return false, err
	}
	_, err = c.ExecuteWorkflow(ctx, tclient.StartWorkflowOptions{
		ID: id, TaskQueue: e.cfg.TaskQueue, WorkflowRunTimeout: d.RunTimeout,
		// A repeated event must not start the work again, also after it finished.
		WorkflowIDReusePolicy:                    enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE,
		WorkflowExecutionErrorWhenAlreadyStarted: true,
	}, name, in)
	var started *serviceerror.WorkflowExecutionAlreadyStarted
	if errors.As(err, &started) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// Signal implements sdk.Workflows.
func (e *Engine) Signal(ctx context.Context, id, signal string, body []byte) error {
	c, err := e.conn()
	if err != nil {
		return err
	}
	err = c.SignalWorkflow(ctx, id, "", signal, body)
	var nf *serviceerror.NotFound
	if errors.As(err, &nf) {
		return sdk.ErrWorkflowNotFound
	}
	return err
}

// Describe implements sdk.Workflows.
func (e *Engine) Describe(ctx context.Context, id string) (sdk.WorkflowInfo, error) {
	c, err := e.conn()
	if err != nil {
		return sdk.WorkflowInfo{}, err
	}
	resp, err := c.DescribeWorkflow(ctx, id, "")
	var nf *serviceerror.NotFound
	if errors.As(err, &nf) {
		return sdk.WorkflowInfo{}, sdk.ErrWorkflowNotFound
	}
	if err != nil {
		return sdk.WorkflowInfo{}, err
	}
	info := infoOf(resp.RawResponse.GetWorkflowExecutionInfo())
	if info.Status != sdk.WorkflowRunning {
		var out []byte
		if err := c.GetWorkflow(ctx, id, "").Get(ctx, &out); err != nil {
			info.Error = failureText(err)
		} else {
			info.Result = out
		}
	}
	return info, nil
}

// failureText finds the message of the application error under a workflow failure.
func failureText(err error) string {
	var app *temporal.ApplicationError
	if errors.As(err, &app) {
		return app.Error()
	}
	return err.Error()
}

// List implements sdk.WorkflowEngine: up to 100 workflows of this namespace.
func (e *Engine) List(ctx context.Context) ([]sdk.WorkflowInfo, error) {
	c, err := e.conn()
	if err != nil {
		return nil, err
	}
	resp, err := c.ListWorkflow(ctx, &workflowservice.ListWorkflowExecutionsRequest{PageSize: 100})
	if err != nil {
		return nil, err
	}
	out := make([]sdk.WorkflowInfo, 0, len(resp.GetExecutions()))
	for _, x := range resp.GetExecutions() {
		out = append(out, infoOf(x))
	}
	return out, nil
}

// Terminate implements sdk.WorkflowEngine.
func (e *Engine) Terminate(ctx context.Context, id, reason string) error {
	c, err := e.conn()
	if err != nil {
		return err
	}
	err = c.TerminateWorkflow(ctx, id, "", reason)
	var nf *serviceerror.NotFound
	if errors.As(err, &nf) {
		return sdk.ErrWorkflowNotFound
	}
	return err
}

var _ sdk.WorkflowEngine = (*Engine)(nil)
