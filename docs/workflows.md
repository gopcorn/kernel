# Workflows (Temporal, managed by the kernel)

A workflow is a process that takes minutes or days and must survive restarts:
a payment that waits for a confirmation, an order that moves through several
features. A feature declares it; the kernel runs it on Temporal. You write Go,
not Temporal code, and the feature imports only the `sdk`.

```go
func (f *Feature) Init(h sdk.Host) error {
	h.Workflow(sdk.Workflow{
		Name: "payment.collect",
		// Subscriber role: an event starts the workflow. The id comes from the payload.
		Triggers: []sdk.Trigger{
			{Topic: "deposit.requested", IDFrom: "order_id"},
			// ... and an event can signal a running one:
			{Topic: "deposit.confirmed", IDFrom: "order_id", Signal: "payment.confirmed"},
		},
		Run: func(w sdk.WorkflowContext, in []byte) ([]byte, error) {
			if _, err := w.Call("wallet", "hold", in); err != nil { // a step
				return nil, err
			}
			if _, ok := w.WaitSignal("payment.confirmed", 10*time.Minute); !ok {
				w.Call("wallet", "release", in) // compensation
				return nil, sdk.Err(408, "timeout", "payment not confirmed")
			}
			return w.Call("wallet", "capture", in)
		},
	})
	return nil
}

// From an operation or an event handler:
//   started, err := h.Workflows().Start(ctx, "payment.collect", orderID, body)
//   err = h.Workflows().Signal(ctx, orderID, "payment.confirmed", body)
//   info, err := h.Workflows().Describe(ctx, orderID)
```

## Turn it on

```yaml
temporal:
  enabled: true
  address: temporal.internal:7233
  namespace: payments
  task_queue: kernel-prod      # one per environment
  tls: { enabled: true, ca_file: /etc/kernel/temporal-ca.pem }
  api_key_file: /run/secrets/temporal_api_key   # Temporal Cloud
```

Or `TEMPORAL_ENABLED=true`, `TEMPORAL_ADDRESS`, `TEMPORAL_NAMESPACE`,
`TEMPORAL_TASK_QUEUE`, `TEMPORAL_TLS`, `TEMPORAL_TLS_CA_FILE`,
`TEMPORAL_TLS_CERT_FILE`, `TEMPORAL_TLS_KEY_FILE`, `TEMPORAL_TLS_SERVER_NAME`,
`TEMPORAL_API_KEY_FILE`. With `KERNEL_ENV=production` the kernel refuses to
start with Temporal enabled and TLS off. A kernel in which features declare
workflows but Temporal is off does not start, and names the workflows.

Locally: `make dev-up PROFILES=temporal`, then `make dev-env PROFILES=temporal`.
The dev server keeps nothing when it stops; the UI is at `127.0.0.1:8233`.

## The rules of workflow code

Workflow code is **replayed** from its history after a restart or when a worker
picks it up. It must do the same thing each time:

- Use only the `WorkflowContext`: `Call`, `Sleep`, `WaitSignal`, `Now`, `ID`.
- Do not use `time.Now`, `time.Sleep`, random numbers, goroutines, channels, or
  maps whose order matters; do not read the database, the cache, a file or the
  network. Put that work in an operation and call it with `w.Call`: its result
  is recorded and not repeated on replay.
- Do not change the shape of a workflow that has running instances (add a step
  in the middle, reorder steps) without a plan; Temporal reports a
  non-determinism error. Start a new workflow name for a new shape.

## Steps

A step is an operation call made as the feature that declared the workflow, so
it is an internal call: it skips `Requires`, as every call between features
does. A feature that acts for a user must check the scope itself and put the
user in the input. The call goes through `Dispatch`, so the timeout, limits,
circuit breaker, metrics and tracing apply. A step is retried (default 10
attempts, 1 s doubling to 1 m) when the answer is 5xx, 408 or 429, or the
feature is switched off; a 4xx comes back to the workflow code at once as an
`*sdk.Error`.

A step can run more than once. The operation receives `Request.Key =
"wf:<workflow id>:<step>"`, the same for every attempt: use it (`sdk.Once`) so
that charging twice cannot happen.

## Triggers and ids

Events have no id and arrive at least once. So the id of a workflow comes from
the payload: `IDFrom: "order_id"` (a dotted path reaches inside objects). Temporal
refuses a second start with the same id, also after the first finished, so a
repeated event does nothing. Without `IDFrom` the id is a hash of the payload.
A trigger with `Signal` sends the event to the workflow named by `IDFrom` as a
signal; a signal for a workflow that is gone is dropped.

## Where the code runs

- Features in the kernel's process: the kernel's worker runs them.
- Features in a features process: workflow code runs where it is declared.
  Give the process an engine:

  ```go
  engine := temporal.New(temporalCfg, log) // adapters/temporal
  client.Run(ctx, client.Config{ /* ... */ Workflows: engine}, features...)
  ```

  Its worker is a runner of that process. **Give it its own task queue** (`TEMPORAL_TASK_QUEUE`
  or `Config.TaskQueue`). If the kernel also has `temporal.enabled` on the same task queue, its worker
  would receive tasks for workflows it does not have. The features process has no `/metrics` of its
  own, so the engine's `temporal_*` metrics are only exposed for the kernel's engine; the runner state
  of the engine (`kernel_runner_*{feature="workflows"}`) is reported to the kernel either way. Its
  go.mod needs `github.com/gopcorn/kernel/adapters`. Without an engine of its own, a features
  process can still start, signal and describe the workflows of the kernel's
  engine (`h.Workflows()` goes over the socket); a process that declares a
  workflow and has no engine does not start.

## Operating

The admin API works with the engine that runs your workflows. A features process that
has an engine (`client.Config.Workflows`) tells the kernel at hello, and the kernel
asks it over the socket to list, show, signal and end workflows. With an engine in the
kernel itself (`temporal.enabled`, the embedded layout) the kernel uses that one. The
admin API lists the workflows of all engines. A kernel older than 1.3 answers 501
"this kernel has no workflow engine" for a features-process engine; use the Temporal UI or
`temporal workflow list` / `temporal workflow show` there.

- `kernelctl workflows [list|show <id>|signal <id> <signal> [json]|terminate <id> [reason]]`,
  and the admin API `GET /admin/workflows`, `GET /admin/workflows/{id}`,
  `POST /admin/workflows/{id}/signal/{name}`, `POST /admin/workflows/{id}/terminate`.
  Scopes `workflows:read` and `workflows:write`; signal and terminate are audited.
- `/readyz` fails (`workflows`) while the worker is not connected to Temporal.
- The worker is a runner named `workflows` (`kernelctl runners list`): if Temporal
  is down it is started again with the usual backoff.
- `/metrics` has the Temporal SDK's metrics as `temporal_*` and
  `kernel_runner_*{feature="workflows"}`.

## Testing

```go
func TestPayment(t *testing.T) {
	h := sdktest.New(t, payment.Feature{})
	h.Stub("wallet", "hold", ok)     // steps go to stubs
	h.Stub("wallet", "capture", ok)
	h.Bus().Publish(ctx, sdk.Event{Topic: "deposit.requested", Payload: []byte(`{"order_id":"o1"}`)})
	h.Engine().WaitWaiting(t, "o1", "payment.confirmed")
	h.Workflows().Signal(ctx, "o1", "payment.confirmed", nil)
	info := h.Engine().Wait(t, "o1") // info.Status == sdk.WorkflowCompleted
	// h.Advance(11 * time.Minute) makes a WaitSignal time out
}
```

The in-memory engine runs the code once, without replay, so it cannot catch
non-deterministic code. `kernelctl new workflow <feature> <name>` writes a workflow
and a test like this one.

## Not done

- Queries (reading a workflow's state while it runs) are not in the port; use `Describe`.
- Child workflows, schedules, search attributes, versioning (`workflow.GetVersion`)
  and continue-as-new are not exposed. A workflow that runs for ever should be
  split by hand.
- One engine for each kernel: there is no choice of several namespaces.

## Tracing

When the kernel has tracing on (`OTEL_EXPORTER_OTLP_ENDPOINT`), the Temporal
engine uses the same provider (`engine.Trace(tracer)`; the ready-made kernel does
it for you). A workflow that starts inside a traced request joins that trace. The
spans are `StartWorkflow:<name>`, `RunWorkflow:<name>` and
`RunActivity:kernel.step`, and each step's operation is a child of the activity,
so a request, its workflow and the operations of its steps are one trace. A
signal sent through the admin API or `Host.Workflows().Signal` is traced the same
way. This was checked against a real Temporal server
(`TestWorkflowIsTracedIntoTheRequestsTrace`). A workflow engine in a features
process has no tracer unless you call `Trace` yourself with the provider.
