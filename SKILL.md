---
name: gopcorn-kernel
description: Create and extend Go projects built on the gopcorn kernel (github.com/gopcorn/kernel). Use when asked to scaffold a kernel-based service, write a feature (an sdk.Feature with operations), wire storage/cache/events, add a feature to a kernel binary, run features in a separate process, or test a feature. Triggers on "gopcorn kernel", "sdk.Feature", "sdk.Op", "kernel feature", "feature flags dashboard".
---

# gopcorn kernel: project creation skill

The kernel hosts independent **features**. Each feature is a Go package implementing `sdk.Feature`. Every call goes through one `Dispatch` with a fixed order of checks; features can be switched on or off at runtime through an admin API. Full human docs: https://gopcorn.github.io.

## Hard rules (never break these)

1. A feature module imports **only** `github.com/gopcorn/kernel/sdk` (plus other features' small `api` modules for typed calls). It never imports `kernel`, `adapters`, `client` or `proto`.
2. Only a `main` package (the kernel binary) imports `github.com/gopcorn/kernel/kernel` and `adapters`.
3. Always set `Access` on every `sdk.Op`. Zero means "forgotten" and every caller gets 403.
4. Bodies are opaque bytes. Each feature validates its own input. Prefer `sdk.JSON`.
5. Event handlers must be idempotent (delivery is at least once). For a callback from a sender that cannot sign (a payment provider, for example), mark the operation `Callback: true` and guard it with `sdk.SignedURL("SECRET")`; make each callback URL with `sdk.SignCallbackURL` when the payment starts. The URL works once. Wrap a handler that changes data with `sdk.Once(store, key, func(ctx, tx, e) error {...})`: its writes and a "handled" mark commit in one transaction, so a repeated event does nothing.
6. Never put secrets, tokens, `go.work` or `go.work.sum` in git.
7. Run `go vet ./...` and `go test -race ./...` in each module before saying work is done. Do not claim success without running them.

## Module paths

| Import | For |
| --- | --- |
| `github.com/gopcorn/kernel/sdk` | features (always) |
| `github.com/gopcorn/kernel/kernel` | the binary that hosts features |
| `github.com/gopcorn/kernel/adapters/postgres`, `.../adapters/redis` | real storage and cache |
| `github.com/gopcorn/kernel/client` | features in a separate process |
| `github.com/gopcorn/kernel/conformance`, `.../conformance/testfeatures` | tests |

`go get github.com/gopcorn/kernel/<module>@latest`. If a module has no release yet, use a `go.work` for local development. Check tags with `git ls-remote --tags git@github.com:gopcorn/kernel.git`.

## Fastest path: use kernelctl

```sh
go install github.com/gopcorn/kernel/cmd/kernel@latest       # the ready-made kernel (once)
kernelctl new project github.com/<org>/<name>   # runnable project with a hello feature (needs network for go get)
cd <name> && kernelctl new feature <feature>    # adds features/<feature>, test, and wires it into cmd/features/main.go
go test -race ./... && kernelctl dev            # starts the kernel and the features process; settings from kernel.env. It watches .go/.yaml/go.mod: a change rebuilds and restarts only the features process, so new ops and features appear without a kernel restart (--no-watch turns it off; kernel.env changes need a restart)
```

This is the default layout: the features run in their own process (`cmd/features`, using `client.Run`) next to the ready-made `kernel` binary, which has the database password, the broker address and the sign-in settings. `kernelctl new project --embedded` makes the older layout, with the kernel inside `cmd/server`. Prefer the default unless the project needs code in the kernel that the settings cannot give. Prefer these commands over writing the files by hand. Then edit the feature. To control a running kernel: `kernelctl features [on|off <name> | percent <name> <0-100> | tenant <name> <tenant> on|off|clear]` with `KERNEL_URL` and `KERNELCTL_TOKEN` set. Use `--kernel-path <checkout>` only when developing the kernel itself. Do not remove the `// kernelctl:imports` and `// kernelctl:features` marker comments from `cmd/features/main.go` (or `cmd/server/main.go` in the embedded layout).

## Workflow: create a new project by hand (embedded kernel)

Use this only for the embedded kernel; `kernelctl new project` makes the default layout for you. Decide the layout first. Default (recommended): **one repository per concern, features separate from the binary.**

```
myproduct/
  features/hello/        # module: github.com/<org>/myproduct/features/hello, imports sdk only
    go.mod
    hello.go
    hello_test.go
    migrations/0001_init.sql   # only if it uses Postgres
  cmd/server/            # module: github.com/<org>/myproduct/cmd/server, imports kernel + features
    go.mod
    main.go
```

Steps:

1. Ask for (or infer) the organisation module prefix and the feature names. Do not invent product requirements.
2. `go mod init` for each module. Use a recent Go version (`go version`).
3. Create each feature (template below). One package per feature, `Name()` unique and lowercase.
4. Create `cmd/server/main.go` (template below) that blank-imports or `Use`s the features.
5. `go get` the kernel modules, then `go mod tidy` in each module.
6. Write tests with `sdktest` (feature) and a `Dispatch`-level test (binary).
7. Run `gofmt -l .`, `go vet ./...`, `go test -race ./...` and report results honestly.

For a quick single-module project (prototype), put features and `main` in one module. Rule 1 still applies to the feature packages.

## Feature template

```go
// features/hello/hello.go
package hello

import (
	"context"

	"github.com/gopcorn/kernel/sdk"
)

type Feature struct{}

func (Feature) Name() string { return "hello" }

type sayReq struct {
	Name string `json:"name"`
}

// Validate is called by sdk.JSON; a non-nil error becomes 422.
func (r *sayReq) Validate() error {
	if r.Name == "" {
		return sdk.Err(422, "invalid_request", "name is required")
	}
	return nil
}

type sayResp struct {
	Message string `json:"message"`
}

func (Feature) Init(h sdk.Host) error {
	h.Handle(sdk.Op{
		Name:     "say",
		Access:   sdk.Public, // Public | User | Admin | Internal
		Request:  sayReq{},   // sample values feed GET /admin/catalog
		Response: sayResp{},
		Handle: sdk.JSON(func(ctx context.Context, r sdk.Request, in sayReq) (sayResp, error) {
			h.Log().InfoContext(ctx, "say", "name", in.Name)
			return sayResp{Message: "hello " + in.Name}, nil
		}),
	})
	return nil
}

func init() { sdk.Register(Feature{}) } // lets k.Start() load it with a blank import
```

Handler conventions:

- Return `sdk.Err(status, "snake_code", "message")` for refusals the caller should see. Any other error becomes a logged 500 `internal`. To skip the code, use `sdk.StatusError(http.StatusNotFound, "no such order")` (or pass `""` as the code): it is filled from the status text in snake_case, e.g. `not_found`, `too_many_requests`.
- A response type may implement `HTTPStatus() int` to return something other than 200.
- Pass `ctx` to everything that blocks; it is cancelled at the timeout (504).
- `r.Caller` has `Kind` (`Anonymous`, `EndUser`, `Operator`, `FromFeature`), `Subject` and `Tenant`. In a multi-tenant feature, prefix every storage key with `r.Caller.Tenant` so tenants never see each other's data. `r.Key` is the idempotency key. Implement `Version() string` on the feature to report a version (`sdk.Versioned`).
- Pick access by who may call: `Public` anyone, `User` signed-in user or operator, `Admin` operator only, `Internal` only other features via `h.Call`.

### Split a feature into files

A feature with one or two small operations can stay in one file; splitting from the start costs little. Split it at the latest when it grows or when two operations repeat code (all files are in one package, so no import changes):

- `<feature>.go`: `Feature`, `Name`, `Version`, `Init`. `Init` only calls `h.Handle(addOp(h))` and so on.
- `model.go`: types, store keys and the helpers that more than one op uses, for example `loadBalance(ctx, tx sdk.Tx, user)`. Take an `sdk.Tx`: the store and a transaction both are one.
- `<op>.go`: one op each: its request type, `Validate`, and `func addOp(h sdk.Host) sdk.Op`. An op that needs more than the host takes it as an argument (`getOp(h, h.Key("product"))`).
- `contracts.go` (optional): the JSON types of other features that this feature calls.
- `<feature>_test.go`: tests call through `Dispatch` or `sdktest`, so they do not change when code moves between files.

## Binary template (embedded kernel)

```go
// cmd/server/main.go
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"

	_ "github.com/<org>/myproduct/features/hello" // registers via sdk.Register
)

func main() {
	k := kernel.New(
		kernel.WithAdminTokens(kernel.AdminToken{Name: "admin", Token: os.Getenv("APP_ADMIN_TOKEN"), Scopes: []string{"*"}}),
		kernel.WithAuthenticate(authenticate),
		kernel.WithTimeout(5*time.Second),
		kernel.WithMaxInFlight(500),
	)
	if err := k.Start(); err != nil { // loads registered features, then seals the kernel
		log.Fatal(err)
	}
	srv := k.Server(":8080")
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()
	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	<-stop.Done()
	ctx, done := context.WithTimeout(context.Background(), 15*time.Second)
	defer done()
	_ = srv.Shutdown(ctx)
}

// authenticate maps an HTTP request to a Caller. Replace with the project's real
// auth. Return sdk.Caller{} for anonymous.
func authenticate(r *http.Request) sdk.Caller {
	return sdk.Caller{}
}
```

`k.Use(f)` loads a feature explicitly (before `Start`; it fails after). Use it instead of `sdk.Register` when features need constructor arguments.

Calling a running kernel: `POST /v1/{feature}/{op}` with optional `Authorization`, `Idempotency-Key`, `X-Request-ID` headers. Admin (bearer admin token): `GET /admin/features`, `PUT /admin/features/{name}` with `{"enabled":false}`, `GET /admin/catalog`, `GET /admin/metrics`.

## Config for features

A feature reads its own settings with `h.Config(&cfg)` in `Init` (section `features.<name>` of the config file). Use `yaml` tags, defaults set before the call, a `Validate() error` method if needed, and `sdk.SecretString` for secrets (the file names the source with `_env` or `_file`; never write a secret in the file). Unknown keys stop startup. Test with `sdktest.New(t, f, sdktest.WithConfig(Config{...}))`. The kernel's own settings can also come from a YAML file (`-config`, `KERNEL_CONFIG`, a `settings:` section of environment variable names) and a file can be compiled into the binary: `kernelctl config check f.yaml`, `kernelctl build --config f.yaml -o bin/kernel` (add `--without kafka,mongodb,sqlite,nats,rabbitmq,streams,temporal,otel` to leave batteries out, up to 30 MB smaller), `kernel -print-config`. Details: https://gopcorn.github.io/operate/config/.

## Logging

Default: JSON lines on stderr at info. The `log:` section of the config file or `KERNEL_LOG_LEVEL`, `_FORMAT`, `_OUTPUT` (stderr, stdout, file, both), `KERNEL_LOG_FILE`, `_MAX_SIZE_MB`, `_MAX_AGE_DAYS`, `_MAX_BACKUPS`, `_COMPRESS`, `KERNEL_AUDIT_LOG` change it. Rotation is by size, age and count with gzip; SIGHUP reopens files. `PUT /admin/log-level` (scope `log:write`) changes the level while running. `GET /admin/logs` (scope `log:read`, kernel 1.8.0) returns the newest lines; `source` tells where they come from. `KERNEL_ENV` empty or `development`: an in-memory buffer of `KERNEL_LOG_BUFFER` lines (default 2000, `0` off). `KERNEL_ENV=production`: no buffer; it reads the newest 1 MiB of the current log file (`KERNEL_LOG_OUTPUT=file` or `both` with `KERNEL_LOG_FILE`), and answers 404 with stderr or stdout only. `kernelctl dev` sets `KERNEL_ENV=development` when it is not set. Lines carry `request_id` and `trace_id`; secrets-looking attribute names are masked. In a feature, log with `h.Log().InfoContext(ctx, ...)` and never log secrets. Details: https://gopcorn.github.io/operate/logging/.

In a features process the lines go to that process, not to the kernel, and `h.Log()` does not add the feature name: use `h.Log().With("feature", "orders")`. To show them on the dashboard, copy `internal/featurelog` from the shop example (github.com/gopcorn/examples), set `client.Config.Log` to its logger, set `FEATURES_LOG_ADDR` and `FEATURES_LOG_TOKEN` (and `FEATURES_LOG_TLS_CERT`/`_KEY` in production), and name the address under `feature_logs:` of the kernel in the dashboard's kernels file (dashboard 1.3.0). The dashboard's Logs page takes queries such as `severity>=WARNING AND feature="orders" AND NOT message:"digest ran"`; `attrs.NAME` is an attribute, `OR` binds before `AND`. See https://gopcorn.github.io/dashboard/logs/.

## Metrics

`GET /metrics` (admin address, token scope `metrics`) serves Prometheus text: `kernel_requests_total`, `kernel_request_duration_seconds`, feature on/off, circuit state, database pool, outbox backlog, event counts, `kernel_build_info`, and `go_*` / `process_*`. The `metrics:` section (or `KERNEL_METRICS_*`) sets the path, a listener of its own (`address`), latency `buckets`, and switches the runtime metrics or the endpoint off. Add a source with `kernel.WithMetrics(src)` (anything with `WritePrometheus(io.Writer)`). Alert rules and a Grafana dashboard are in `deploy/prometheus/`. Details: https://gopcorn.github.io/operate/metrics/.

## Runners (work that runs for the life of the process)

A feature with `Run(ctx context.Context) error` (`sdk.Runner`) gets a goroutine: started after every `Init`, cancelled on shutdown and while the feature is switched off, started again after an error or panic (pause 1 s doubling to 1 m with jitter; `runners:` section or `KERNEL_RUNNERS_*`). `return nil` is a deliberate stop, `return sdk.Fatal(err)` is never restarted and makes `/readyz` 503. Call `sdk.Ready(ctx)` once connected; `RunnerSpec()` (`sdk.Specer`) sets name, restart policy, stop timeout and `RequireReady`. Rules: return soon after `ctx` is cancelled, make the work safe to repeat, every kernel instance runs its own copy. `sdk.Every(d, fn, onError)` is an interval runner. `RunnerSpec{Exclusive: true}` runs it on one kernel instance at a time (an `sdk.Locker`: Postgres advisory lock, Redis/Valkey key, or in-process; others show state `standby`; `runners.lock_ttl`, `lock_retry`; in a features process the kernel holds the lock over the socket (1.3+); `client.Config.Locker` is optional). Test with `sdktest.StartRunner`. Runners also work in a features process (`client.Run`; `client.Config.Runners`). `kernelctl runners list`, `GET /admin/runners` (scope `runners:read`), `kernel_runner_*` metrics. Details: https://gopcorn.github.io/operate/runners/.

## Workflows (Temporal)

`h.Workflow(sdk.Workflow{Name, Triggers, Run})` in `Init` declares a long-running, restart-safe process; `Run(w sdk.WorkflowContext, in []byte)` uses only `w.Call(feature, op, body)` (a step, retried on 5xx, 4xx comes back as `*sdk.Error`), `w.Sleep`, `w.WaitSignal(name, timeout) ([]byte, ok)`, `w.Now`, `w.ID`. **Determinism rules:** no `time.Now`, random numbers, goroutines, database or network calls inside `Run`; put them in an operation and call it. A step can run more than once: use `Request.Key` (`wf:<id>:<step>`) for idempotency. `Trigger{Topic, IDFrom, Signal}` starts a workflow (or signals one) from an event; the id must come from the payload (`IDFrom`), because events have no id. `h.Workflows().Start/Signal/Describe` start and control them. The kernel needs `temporal: {enabled: true, ...}` (or `TEMPORAL_*`), otherwise features that declare workflows do not start; production needs `temporal.tls.enabled`. The admin routes and `kernelctl workflows` reach the engine of a features process over the socket (kernel 1.3+; older kernels answer 501). A features process that declares workflows needs `client.Config.Workflows` (an `adapters/temporal` engine). Test with `sdktest.New` and `h.Engine()`. With tracing on, workflows join the request's trace. `kernelctl new workflow <feature> <name>`, `kernelctl workflows ...`, admin scopes `workflows:read|write`. Details: https://gopcorn.github.io/operate/workflows/.

## Status codes

401 `unauthorized`, 403 `forbidden`, 404 `unknown_feature`/`unknown_op` (also an Internal op from outside), 413 `too_large`, 500 `internal` (panic or unexpected error), 503 `feature_disabled`/`overloaded`/`circuit_open`, 429 `rate_limited`, 504 `timeout`. Errors are `{"error":{"code":"...","message":"..."}}`.

Order of checks: feature exists, op exists, feature on, caller allowed, body size, circuit closed, run (and, over HTTP only, rate limit first: 429). Do not assume a different order when writing tests.

## Capabilities (use only when needed)

| Need | How |
| --- | --- |
| Keep data | `h.Store().InTx(ctx, func(tx sdk.Tx) error {...})` with `sdk.GetJSON` / `sdk.PutJSON`; missing key is `sdk.ErrNotFound` |
| SQL tables | `h.Schema(sdk.Schema{Migrations: fsys})` in `Init`; files `NNNN_name.sql`, forward-only; kernel built with `kernel.WithStorage(postgres.New(pool))` or `mariadb.New(db)` (set `DATABASE_URL` or `MARIADB_DSN` for the stock binary). `SQLITE_DIR` (SQLite, per-feature file, supports migrations) and `MONGODB_URI` (key-value only, rejects migrations) are also available Run queries with `sdk.InSQL(ctx, h.Store(), func(db sdk.SQL) error {...})` (`db.Exec`, `Query`, `QueryRow`; 501 `no_sql` on a storage without SQL). A feature with migrations on the in-memory storage or MongoDB stops the kernel at startup, naming the feature. **Warning: in a features process a `uuid` or `jsonb` column scans as wrong text with no error** (`[0 17 34 ...]`, `map[a:1]`): always cast, `id::text`, `meta::text`, and never `SELECT *` from such a table. An array column or a slice argument gives an error: read `to_jsonb(tags)::text`, pass JSON text and use `jsonb_array_elements_text($1::text::jsonb)`. Cast `numeric` to `float8`. |
| sqlc or an ORM | Keep `sdk.InSQL`; inside it use `reviewsdb.New(kdb.PGX{DB: db})` (sqlc, `sql_package: pgx/v5`, `schema:` = the feature's migrations folder) and `kdb.Bun(db)` (Bun), next to SQL by hand, all in one transaction. Copy `internal/kdb` from the shop example. No `Begin`, no auto-migrate, no `:copyfrom` or `:batch*`; the same `uuid`/`jsonb` casts apply. See https://gopcorn.github.io/guides/sqlc-and-orm/. |
| Cache | declare in `Init`: `h.Keys(sdk.KeySpace{Name: "session", TTL: 15*time.Minute})` (or `Persistent: true`), use `h.Key("session").Get/Set/Delete`; backend `kernel.WithCache(redis.New(rdb))` (Redis or Valkey: `redis.Open("valkey://host:6379")`) |
| Events | `h.Bus().Publish(ctx, sdk.Event{Topic, Payload})`, `h.Bus().Subscribe(topic, handler)` in `Init`; durable via `postgres.NewOutbox` + `kernel.WithBus`; across processes via a broker (`RABBITMQ_URL`, `KAFKA_BROKERS`, `NATS_URL` or `STREAMS_URL` on the stock binary; see the Options page, "Message brokers", at https://gopcorn.github.io) |
| Call another feature | `h.Call(ctx, "feature", "op", key, body)` or `sdk.CallJSON[Req, Resp]` (`Internal` ops allowed) |
| Typed dependency (same process only: the same features process, or the embedded kernel) | provider: implement `Provide(h sdk.Host) error` and call `sdk.Provide[api.Iface](h, impl, guard)`; consumer: `sdk.Require[api.Iface](h)` in `Init`. The interface lives in the provider's own `api` module. The guard is a struct with `get` and `gate`; write each method as one line with `sdk.Gated0..3` (value and error) or `sdk.GatedErr0..3` (error only), for example `return sdk.Gated1(g.gate, g.get, api.Wallet.Balance, ctx, id)`. A method without it is not guarded. |

Wiring Postgres and Redis in `main` (see `cmd/kernel/main.go` in the kernel repo for the full version): `postgres.Open(ctx, url, maxConns)`, `postgres.New(pool)`, `store.SetupOutbox(ctx)`, `postgres.NewOutbox(store, logger)` then `go outbox.Run(ctx, time.Second)`, `kernel.WithStorage`, `kernel.WithBus`, `kernel.WithCache`.

## Separate process (the default)

Features run in their own binary and talk to the kernel over a Unix socket. `kernelctl new project` sets this up. By hand:

```go
client.Run(ctx, client.Config{
	KernelSocket: os.Getenv("KERNEL_SOCKET"),
	OwnSocket:    os.Getenv("FEATURES_SOCKET"),
}, hello.Feature{}, orders.Feature{})
```

Kernel side: `kernel -socket /run/kernel/kernel.sock` (also `KERNEL_SOCKET`). The kernel waits for all features of the features process; use `-expect <n>` only with more than one features process. In the features process `Store` (including `InTx`), SQL (`sdk.InSQL`, 10,000 rows per query at most; cast `uuid` and `jsonb` columns to text), `Keys`/`Key`, `Cache`, `Bus` and `Schema` work through the kernel, and typed calls work between features of the same features process (`sdk.CallJSON` or `h.Call` reach other processes). Plain Store calls do not join the kernel's per-request transaction, and `Keys`, `Schema` and `Subscribe` must be declared in `Init`. The features process joins the kernel again by itself after a kernel restart, and a new version of it can join a running kernel (features that provide typed services need a kernel restart).

## Testing

Feature unit test with the fake host (no kernel, no database):

```go
func TestSay(t *testing.T) {
	h := sdktest.New(t, hello.Feature{}) // github.com/gopcorn/kernel/sdk/sdktest
	res := h.Do(context.Background(), "say",
		sdk.Caller{Kind: sdk.EndUser, Subject: "u1"}, []byte(`{"name":"Sam"}`))
	if res.Status != 200 {
		t.Fatalf("status = %d, body %s", res.Status, res.Body)
	}
}
```

`h.Stub(feature, op, fn)` fakes another feature's operation; `h.Advance(d)` moves the fake clock for cache TTLs.

Kernel-level test: `k := kernel.New(...)`, `k.Use(f)`, `k.Start()`, then `k.Dispatch(ctx, sdk.Request{...})` or `httptest` against `k.Handler()`. Test the access levels and the 401/403/404/503 paths of every operation you add. Run with `-race`.

## Gotchas

- Depend on released versions in your own project: version 1.0.0 or later of every module (`sdk`, `proto`, `kernel`, `client`, `adapters`, `conformance` and `kernelctl`). Signed callback URLs (`sdk.SignedURL`, `Op.Callback`, `KERNEL_CALLBACK_REPLAY`), `sdk.Once`, the MariaDB outbox and `KERNEL_ENV=production` need `sdk` 1.1.0, `proto` 1.1.0 and `kernel`, `client`, `adapters` and `conformance` 1.1.1 or later (the 1.1.0 tags of those four require an `sdk` that lacks the callback API and do not build against `sdk` 1.0.0). From 1.0.0 the exported API of `sdk`, `client` and `kernel`, the proto messages, the settings of the `kernel` binary and the file formats follow https://gopcorn.github.io/compatibility/: only a major release breaks them. Install the ready-made kernel with `go install github.com/gopcorn/kernel/cmd/kernel@latest`. Upgrading from 0.x: see https://gopcorn.github.io/upgrade/ (renames: `kernel.Rule` is `kernel.RateRule`, `WithAdminToken` is `WithAdminTokens`, trace helpers are on `Kernel.Bridge()`).
- The ready-made kernel is set by environment variables (`kernelctl dev` reads `kernel.env`): `DATABASE_URL`, `REDIS_URL`, `KAFKA_BROKERS`, `KERNEL_AUTH_CONFIG`, `KERNEL_POLICY_FILE`, `KERNEL_RATE_LIMIT`, `KERNEL_TIMEOUT`, `KERNEL_MAX_IN_FLIGHT`, `KERNEL_DB_MAX_CONNS` (Postgres connections, default 10), `OTEL_EXPORTER_OTLP_ENDPOINT`. Built-in guard secrets (`sdk.Secret`) are read by the kernel, not by the features process. Traces continue across the socket.
- Tracing: `OTEL_EXPORTER_OTLP_ENDPOINT` sends traces over OTLP/HTTP (`https://` uses TLS) and `OTEL_EXPORTER_OTLP_HEADERS` (`name=value`, comma between headers, special characters percent-encoded) adds headers such as the collector's credentials. Never set `OTEL_EXPORTER_OTLP_INSECURE=true` with an `https://` endpoint: the kernel then sends traces and headers as plain text. With OpenTelemetry v1.47.0 (`adapters` v1.4.0, `cmd/kernel` v1.3.0, the Linux file of `kernel` v1.9.2) a malformed header value is written to the log, credentials included (GHSA-g3pw-h497-xqr9). Use newer releases or build the kernel from a checkout of `main`; an embedded kernel can run `go get go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp@v1.48.0`.
- `kernel` and `cmd/kernel` changes that add socket features (SQL, typed-call gating, trace context) need the matching `proto`, `client` and `kernelctl` releases; check https://gopcorn.github.io/compatibility/ and the Versions page at https://gopcorn.github.io before you pin.
- Events and brokers: Postgres has the outbox, and MariaDB has one when `KERNEL_MARIADB_OUTBOX=on` (MariaDB 10.6 or newer; off by default; test it against your version first). With `KERNEL_ENV=production` and MariaDB the kernel refuses to start unless the outbox is on or `KERNEL_EVENTS=at-most-once`. The ready-made kernel refuses a broker (`KAFKA_BROKERS`, `RABBITMQ_URL`, `NATS_URL`, `STREAMS_URL`) on any other storage unless `KERNEL_EVENTS=at-most-once` is set, because an event can then be lost.
- Hardening: failed admin sign-ins block an address (`KERNEL_ADMIN_LOCKOUT`), `KERNEL_SOCKET_TOKEN_FILE` (and `SocketSecretFile` in `client.Config`) asks a features process for a secret, `KERNEL_RATE_LIMIT_SCOPE=shared` shares rate limits through Redis (if Redis fails the kernel limits locally and counts `kernel_rate_backend_failures_total`; `KERNEL_RATE_LIMIT_ON_FAILURE=closed` answers 503 instead), `KERNEL_ENV=production` sets `KERNEL_RATE_LIMIT=100:200` and `KERNEL_MAX_IN_FLIGHT=1000` when they are empty (`off` removes a limit), at most 64 failed admin sign-ins wait their 250 ms delay at once, any secret setting can be `NAME_FILE`, and guard secrets reload on SIGHUP. Features processes call the kernel on long-lived streams; writes in `InTx` do not wait for an answer, and a failed write stops the commit.
- Admin: besides features, catalog and policy, the admin API has `/admin/processes`, `/admin/limits` (change the timeout, requests in flight and rate limits while running), `/admin/events` (+ replay), `/admin/storage`, `/admin/audit` (last 1,000 events, `format=jsonl`), `/admin/tokens` and `/admin/keys` (list and revoke), and `/admin/security`. New scopes: `limits:write`, `events:write`, `tokens:read|write`, `keys:read|write`. Admin tokens in the tokens file can have `expires`. Also: `/admin/timeseries?range=15m|1h|6h|24h[&feature=]` (scope `metrics`; history kept in memory), `/admin/calls` (calls between features), `/admin/failures` (the last 200 calls with status 500 or more; no bodies, no error text), `/admin/alerts`, and `PUT /admin/operations/{feature}/{op}` with `{"enabled":false}` to switch one operation off (scope `flags:write` or `flags:write:<feature>`; calls get 503 `operation_off`; `kernelctl op off orders.place`; the catalog shows `enabled`). Alert rules come from `KERNEL_ALERTS_FILE` (JSON list of `{name, metric: error_rate|p95_seconds|server_errors|circuit_open, feature, above, for_seconds}`), with an optional `KERNEL_ALERT_WEBHOOK`. `/admin/info` has `started_at`, `uptime_seconds` and `tls`; `/admin/storage` backends have `latency_ms` and Kafka `consumer_lag`. With more than one instance each one keeps its own breakers, limits, revokes, audit ring and history, and flags are read at start only. Since v1.7.0 the kernel has no dashboard (`/admin/ui` is gone). The separate service github.com/gopcorn/dashboard shows every kernel in one place. For it the kernel has `GET /admin/stream` (server-sent events, scope `read`: `hello`, a `snapshot` every 2 seconds, `audit` and `failure` events) and the scope `actor:assert`: a token that holds it may send `X-Admin-Actor: <person>`, and the kernel records the person as `on_behalf_of` in the audit log.
- More than one kernel: the kernel has no balancer logic, and you run the balancer yourself. With more than one kernel set a shared database, `KERNEL_RATE_LIMIT_SCOPE=shared` (Redis or Valkey), `KERNEL_TRUSTED_PROXIES` (addresses or networks of the balancers; `X-Forwarded-For` is read from the right and only from a connection of a listed network, for rate limits, the audit `From`, the admin lockout and guards; embedded: `kernel.WithTrustedProxies(nets...)`, `kernel.ParseTrustedProxies`) and `KERNEL_INSTANCE_ID` (default the host name; in `/admin/info` as `instance_id` and `hostname`, and as the `instance` label of `kernel_build_info`; embedded: `kernel.WithInstanceID`). `KERNEL_ENV=production` refuses to start with no storage (`KERNEL_STORAGE=memory` accepts it). `/readyz` answers 503 for `features` when a features process is gone or none has joined. Admin changes at run time, breakers, the audit ring and the lists of calls and failures are per instance. One kernel with many copies of one feature is not supported. See https://gopcorn.github.io/operate/instances/.
- Security: the kernel serves HTTPS itself (`KERNEL_TLS_CERT`, `KERNEL_TLS_KEY`, `SIGHUP` reloads) and can serve `/admin` and `/metrics` on their own address (`-admin-addr`, optional `KERNEL_TLS_CLIENT_CA`). Without them it serves plain HTTP on one port: put TLS and a block for `/admin` and `/metrics` in a proxy. Set `KERNEL_ENV=production` once the settings are in place: the kernel then refuses to start with plain HTTP, the admin API on the public port, a socket with no secret, or MariaDB `shared` SQL (without it nothing changes). The ready-made kernel no longer reads `KERNEL_ADMIN_TOKEN` (it had all scopes and no expiry). It logs a warning and ignores it. Give it scoped admin tokens with an expiry in a JSON file (`KERNEL_ADMIN_TOKENS_FILE`, example: `deploy/admin-tokens.example.json`; each entry has `name`, `token` of 16 characters or more, `scopes` and an optional `expires`). `kernelctl dev` writes a temporary file with one development token when you set none. `kernelctl` reads the token it sends from `KERNELCTL_TOKEN`, keep the socket in a private directory (same user, Linux peer check), and treat the features process as trusted code. A socket session can use only the features that its process said hello for (older clients are refused with a clear error). On MariaDB, feature SQL runs as a database user for each feature (`KERNEL_MARIADB_SQL=shared` turns that off and is deprecated); set `KERNEL_MARIADB_SECRET` or `KERNEL_MARIADB_SECRET_FILE` (32 characters or more, the same on every kernel) so that the feature passwords are derived and not stored, and `KERNEL_MARIADB_USER_HOST` to limit where they may connect from. Calls from one feature to another feature's scoped operation skip the scope: they are counted in `kernel_feature_calls_to_scoped_ops_total`, so review them. Read https://gopcorn.github.io/security/ before you advise on a deployment.
- `go work use` silently skips folders without a `go.mod`; every module needs at least one `.go` file or `go vet ./...` reports "matched no packages".
- `Use` after `Start` is an error. Load every feature before starting.
- A handler's timeout is a request: handlers must watch `ctx.Done()`, or the caller still gets 504 but the work keeps running.
- Feature flags default to in-memory (lost on restart). Provide `kernel.WithFlagStore` with a persistent `kernel.FlagStore` for production.
- The `authenticate` function is yours: the kernel does not verify credentials.
- Use Conventional Commits scoped to the module, such as `feat(hello): add say operation`.

## Done checklist

- [ ] Feature packages import only `sdk`
- [ ] Every op has an explicit `Access`
- [ ] Inputs validated (`Validate()` or manual) and errors use `sdk.Err`
- [ ] Tests cover success and each refusal path; `go test -race ./...` passes
- [ ] `gofmt -l .` empty, `go vet ./...` clean
- [ ] Admin token and auth come from the environment, not source
