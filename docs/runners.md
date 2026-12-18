# Runners: work that runs for as long as the process does

A feature is not only HTTP handlers. Add a `Run(ctx) error` method and the
kernel starts it in its own goroutine, restarts it after a failure and stops it
when the program stops or the feature is switched off. Use it for a queue
consumer the kernel does not know, a websocket reader, a poller, a Temporal
worker, or a timer that calls another feature.

```go
type Feature struct{ h sdk.Host }

func (f *Feature) Name() string { return "orders" }
func (f *Feature) Init(h sdk.Host) error { f.h = h; /* ops, as always */ return nil }

// Run is started after every feature's Init has finished.
func (f *Feature) Run(ctx context.Context) error {
	conn, err := dial(ctx)
	if err != nil {
		return err // started again after a pause
	}
	defer conn.Close()
	sdk.Ready(ctx) // /readyz waits for this when RunnerSpec asks for it
	for {
		msg, err := conn.Next(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil // stopping on purpose
			}
			return err
		}
		f.h.Call(ctx, "billing", "charge", "", msg.Body) // or h.Store(), h.Bus(), ...
	}
}
```

## Rules

- Return soon after `ctx` is cancelled. The kernel waits `stop_timeout`
  (30 s by default), then logs `a runner did not stop in time` and goes on. A
  runner that ignores `ctx` still runs after the kernel thinks it stopped.
- Work can repeat. A restart, a second kernel instance or a crash in the middle
  of a message means the same input can arrive twice: make the work safe to
  repeat (`sdk.Once` helps).
- Every kernel instance runs its own copy. Work that must happen on one
  instance only needs a lock of your own.
- The context has a deadline of none: it is not a request context. Do not keep
  `ctx` after `Run` returns.

## What the return value means

| Run returns | Policy `on_failure` (default) | `always` | `never` |
| --- | --- | --- | --- |
| `nil` | stays stopped | restarted | stays stopped |
| an error, or a panic | restarted after a pause | restarted | state `failed` |
| `sdk.Fatal(err)` | state `failed`, never restarted | same | same |

The pause starts at `backoff_min` (1 s), doubles up to `backoff_max` (1 min)
and has 20% random jitter. A run that lasted `stable_after` (1 min) starts the
pauses again from the beginning. A `failed` runner makes `/readyz` answer 503
with the reason, because a restart cannot fix it.

## Settings of a feature

```go
func (f *Feature) RunnerSpec() sdk.RunnerSpec {
	return sdk.RunnerSpec{Name: "consumer", Restart: sdk.Always, StopTimeout: 10 * time.Second, RequireReady: true}
}
```

`RequireReady` makes `/readyz` say "not ready" until the runner calls
`sdk.Ready(ctx)`. Without it a slow-starting runner does not hold back traffic.

## The runners: section

```yaml
runners:
  restart: on_failure        # on_failure, always or never
  backoff_min: 1s
  backoff_max: 1m
  stable_after: 1m
  stop_timeout: 30s
  per_feature:
    orders: { restart: never, stop_timeout: 10s }
```

Environment: `KERNEL_RUNNERS_RESTART`, `_BACKOFF_MIN`, `_BACKOFF_MAX`,
`_STABLE_AFTER`, `_STOP_TIMEOUT`. A `RunnerSpec` in the code wins over the
file for that feature.

## Lifecycle

| Event | What happens |
| --- | --- |
| `Start` | every runner starts after all `Init` calls, before `/readyz` can say ready |
| `Drain` (SIGTERM) | every context is cancelled at once; the kernel waits for `Run` to return after the servers have stopped |
| feature switched off (flag) | the context is cancelled within a quarter of a second; the runner stays stopped |
| feature switched on | `Run` starts again |
| features process | the runners run in that process (`client.Run`), follow the switch in the kernel, and report their state to the kernel every 2 seconds |

If the kernel restarts, the runners of a features process keep running and the
process says hello again.

## Seeing them

- `GET /admin/runners` (scope `runners:read`) and `kernelctl runners list`: state, ready, restarts, last error, process.
- `/metrics`: `kernel_runner_state{feature,runner,state}`, `kernel_runner_ready`, `kernel_runner_restarts_total`, `kernel_runner_last_start_timestamp_seconds`.
- Logs carry `feature` and `runner`.

A features process that stops reporting is shown as state `unknown` after 15
seconds. That does not make `/readyz` fail: the kernel cannot tell a restart
from a crash.

## An interval poller

```go
func (f *Feature) Run(ctx context.Context) error {
	return sdk.Every(time.Minute, f.sweep, func(err error) { f.h.Log().Warn("sweep", "err", err) }).Run(ctx)
}
```

`Every` waits for the function to finish before it counts the next interval,
adds up to 10% random delay, and does not stop on an error.

## Testing

```go
func TestRunStopsOnCancel(t *testing.T) {
	run := sdktest.StartRunner(t, &Feature{})
	run.WaitReady(time.Second)
	if err := run.Stop(time.Second); err != nil {
		t.Fatal(err)
	}
}
```

## One instance at a time (exclusive runners)

Every kernel instance starts every runner. For a queue consumer that is what you
want. For work that must happen once in the cluster (a sweep, a scheduler, a
poller of one account) set `Exclusive`:

```go
func (Feature) RunnerSpec() sdk.RunnerSpec { return sdk.RunnerSpec{Exclusive: true} }
```

Each instance then tries to take the lock `runner:<feature>/<name>`. The holder
runs `Run`. The others show the state `standby` (in `/admin/runners`, in
`kernel_runner_state`, in `kernelctl runners list`) and try again every
`lock_retry`. When the holder stops, crashes or loses the lock, one of them takes
over. If the holder loses the lock (its renewal failed, its connection broke),
its `ctx` is cancelled at once and it goes back to standby; it does not count as
a restart. Standby is not a problem for `/readyz`, also with `RequireReady`.

Which lock is used:

| The kernel has | Lock |
| --- | --- |
| `DATABASE_URL` | A Postgres advisory lock. It lives as long as the connection that took it, so a crashed kernel frees it when Postgres sees the connection close. Each held lock uses one connection of the pool. |
| `REDIS_URL` or `VALKEY_URL` (and no Postgres) | A key `kernel:lock:runner:...` with a random value, set with `NX` and an expiry of `lock_ttl`, renewed every `lock_ttl/3`. A crashed holder is replaced after `lock_ttl`. |
| neither | A lock in the process. It keeps one runner per process and nothing more; the kernel logs a warning. |

```yaml
runners:
  lock_ttl: 15s     # how long a lock outlives a holder that crashed (Redis); also the check interval x3
  lock_retry: 3s    # how often a standby instance tries to take over
```

A features process needs no lock of its own. The kernel takes the lock for it with
its own locker (the table above) and the process keeps it alive over the socket. If
the process stops or dies, the kernel frees the lock after `lock_ttl` and another
instance takes over. A process can lock only runners of its own features. To use a
lock of your own instead, set `client.Config.Locker` (`postgres.NewLocker(pool)` or
`redis.NewLocker(rdb)`). A kernel older than 1.3 has no lock calls; then
`client.Config.Locker` is needed, and without it the runner fails at start.
Several instances of the same features process are several candidates; the lock decides.

A lock is a lease, not a fence. After a network failure the old holder can
still run for up to `lock_ttl` while a new one has started. Make the work safe to
repeat. `sdk.Locker` is public if you want a lock of your own.

## Not done

A schedule that runs once for the cluster (cron) is not built; use an exclusive
runner with `sdk.Every`, or a Temporal schedule.
