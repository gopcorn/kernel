# Using the kernel in your own projects

The kernel is a Go host for independent **features** (deposits, wallet, withdrawals and so on). You write a feature as a normal Go package that implements `sdk.Feature`. The kernel routes every call to it through one function, `Dispatch`, applies the same checks to every call, and lets you switch features on and off at runtime from an admin API.

- [Quick start](#quick-start)
- [1. Concepts](#1-concepts)
- [2. Modules and installation](#2-modules-and-installation)
- [3. Write a feature](#3-write-a-feature)
- [4. Run the kernel](#4-run-the-kernel)
- [5. Call it over HTTP](#5-call-it-over-http)
- [6. Storage, cache and events](#6-storage-cache-and-events)
- [7. Features calling features](#7-features-calling-features)
- [8. Run features in a separate process](#8-run-features-in-a-separate-process)
- [9. Admin API](#9-admin-api)
- [10. Test your feature](#10-test-your-feature)
- [11. Reference](#11-reference)

---

## Quick start

Install the CLI, create a project and run it (about five minutes the first time):

```sh
go install github.com/gopcorn/kernel/cmd/kernelctl@latest

kernelctl new project github.com/acme/shop     # creates ./shop with a "hello" feature
cd shop
kernelctl new feature orders                   # adds features/orders and wires it into cmd/server

KERNEL_ADMIN_TOKEN=change-me-please-0123 go run ./cmd/server
curl -XPOST localhost:8080/v1/hello/say -d '{"name":"world"}'
curl -XPOST localhost:8080/v1/orders/say -d '{"name":"Sam"}'
```

Then, in another terminal, control it while it runs:

```sh
export KERNEL_ADMIN_TOKEN=change-me-please-0123
kernelctl features                          # list: state, version, rollout, tenant switches
kernelctl features off orders               # now 503 feature_disabled
kernelctl features percent hello 10         # only 10% of users get hello
kernelctl features tenant hello acme off    # acme alone is switched off
```

The admin page is at `http://localhost:8080/admin/ui`. For a local database, cache and broker, run `make dev-up` in a checkout of the kernel repository (it prints the environment variables to export).

To work on the kernel itself, `kernelctl new project <module> --kernel-path <checkout>` uses your local copy instead of released versions.

---

## 1. Concepts

| Term | Meaning |
| --- | --- |
| Feature | A Go value with `Name()` and `Init(h sdk.Host)`. It declares operations in `Init`. |
| Operation (`sdk.Op`) | One callable thing: a name, an access level and a handler. |
| Host (`sdk.Host`) | Everything a feature may use: store, cache, bus, logger, calls to other features. A feature cannot reach anything not on this list. |
| Access | `Public` (anyone), `User` (signed-in user or operator), `Admin` (operator only), `Internal` (other features only). |
| Caller | Who is calling: `Anonymous`, `EndUser`, `Operator` or `FromFeature`. You supply the code that works this out. |

Request and response bodies are **opaque bytes**. The kernel never parses them; each feature validates its own input.

### What happens on every call

`Dispatch` runs these checks in a fixed order. The first one that fails decides the answer.

| # | Check | Status |
| --- | --- | --- |
| 1 | Feature exists | 404 `unknown_feature` |
| 2 | Operation exists (an `Internal` op called from outside also gives 404) | 404 `unknown_op` |
| 3 | Feature is switched on | 503 `feature_disabled` |
| 4 | Caller is allowed | 401 `unauthorized` / 403 `forbidden` |
| 5 | Body within the size limit | 413 `too_large` |
| 6 | The feature's circuit is closed (only when circuit breakers are on) | 503 `circuit_open` |
| 7 | Handler runs with a timeout and panic recovery | 504 `timeout`, 500 `internal`, or the handler's own status |

Before step 1, over HTTP only, the rate limiter (when on) can answer 429 `rate_limited`.

A handler that returns status `0` is treated as `200`. An operation with no `Access` set (zero value) is refused: it fails closed.

---

## 2. Modules and installation

This repository holds several Go modules, each versioned and released separately:

| Module | Import path | You use it for |
| --- | --- | --- |
| `sdk` | `github.com/gopcorn/kernel/sdk` | Writing features. **Features import only this.** |
| `kernel` | `github.com/gopcorn/kernel/kernel` | Building a kernel in your own `main`. |
| `adapters` | `github.com/gopcorn/kernel/adapters` | Storage, cache and broker implementations: Postgres, MariaDB, SQLite, MongoDB, Redis/Valkey, RabbitMQ, Kafka, NATS, Redis Streams, and OpenTelemetry tracing. |
| `cmd/kernelctl` | `github.com/gopcorn/kernel/cmd/kernelctl` | The CLI: scaffolds projects and features, and controls a running kernel. |
| `client` | `github.com/gopcorn/kernel/client` | Running features in a separate process over a Unix socket. |
| `conformance` | `github.com/gopcorn/kernel/conformance` | Test suite any kernel build must pass. |
| `conformance/testfeatures` | `github.com/gopcorn/kernel/conformance/testfeatures` | Tiny features used in tests. |

Install what you need at a released version:

```sh
go get github.com/gopcorn/kernel/sdk@latest        # in a feature repo
go get github.com/gopcorn/kernel/kernel@latest     # in the repo that builds the kernel
go get github.com/gopcorn/kernel/adapters@latest   # for Postgres, Redis, brokers and the other adapters
```

Current releases: `sdk` v0.1.2, `kernel` v0.1.1, `adapters` v0.1.1, `conformance` v0.1.1, `client` v0.1.2, `proto` v0.1.0 and `kernelctl` v0.1.0. Check `git tag` for newer ones.

> `client` v0.1.1 requires an unpublished `sdk` version and cannot be installed. Use v0.1.2 or later. Versions before 1.0 can change between minor releases.

Rules to keep in mind:

- `sdk` imports nothing else from this repository, and `kernel` imports only `sdk`. `make isolation MODPATH=github.com/gopcorn/kernel` checks this.
- Your feature module should import `sdk` and, for typed calls, the other feature's small `api` module. It should never import the `kernel` module.

---

## 3. Write a feature

A minimal feature:

```go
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
type sayResp struct {
	Message string `json:"message"`
}

func (Feature) Init(h sdk.Host) error {
	h.Handle(sdk.Op{
		Name:     "say",
		Access:   sdk.Public,
		Request:  sayReq{},  // used by the catalog only
		Response: sayResp{}, // used by the catalog only
		Handle: sdk.JSON(func(ctx context.Context, r sdk.Request, in sayReq) (sayResp, error) {
			if in.Name == "" {
				return sayResp{}, sdk.Err(400, "bad_request", "name is required")
			}
			return sayResp{Message: "hello " + in.Name}, nil
		}),
	})
	return nil
}
```

Key points:

- `Name()` must be unique and non-empty. `Init` is called once at startup and is where you call `h.Handle` for each operation.
- Always set `Access`. Forgetting it means every caller gets 403.
- `sdk.JSON` wraps a typed function as a `Handler`: it decodes the body into your request type, calls you, and encodes the response. Return `sdk.Err(status, code, msg)` for an error with a status, or `sdk.Response{Status: ..., Body: ...}` from a hand-written `Handler` if you want full control. `sdk.Fail(status, code, msg)` builds an error response.
- `sdk.Request` gives you `Feature`, `Op`, `Key` (the idempotency key from the `Idempotency-Key` header), `Body` and `Caller`.
- Your handler receives a context that is cancelled when the timeout expires. Pass it to everything that can block, because Go cannot stop a function from outside.

### Registering

Either let the kernel's `main` call `k.Use(feature)` for each one, or register from your package so the kernel can load every linked feature at once:

```go
func init() { sdk.Register(Feature{}) }
```

`k.Start()` loads everything registered with `sdk.Register`, in name order. A blank import in your `main` pulls the package in:

```go
import _ "github.com/you/hello"
```

`sdk.Register` panics on an empty or repeated name.

---

## 4. Run the kernel

The simplest kernel is your own `main`:

```go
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
	_ "github.com/you/hello"
)

func main() {
	k := kernel.New(
		kernel.WithAdminToken(os.Getenv("KERNEL_ADMIN_TOKEN")),
		kernel.WithAuthenticate(authenticate),
		kernel.WithTimeout(5*time.Second),
		kernel.WithMaxBody(1<<20),
		kernel.WithMaxInFlight(500),
	)
	if err := k.Start(); err != nil { // loads sdk.Register'ed features, then seals the kernel
		log.Fatal(err)
	}
	srv := k.Server(":8080")
	go srv.ListenAndServe()

	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	<-stop.Done()
	ctx, done := context.WithTimeout(context.Background(), 15*time.Second)
	defer done()
	_ = srv.Shutdown(ctx)
}

// authenticate turns an HTTP request into a Caller. You write this: the
// kernel never checks passwords or tokens itself.
func authenticate(r *http.Request) sdk.Caller {
	// validate r.Header.Get("Authorization") against your own auth system
	return sdk.Caller{Kind: sdk.EndUser, Subject: "user-123"}
	// return sdk.Caller{} for anonymous; Kind: sdk.Operator for staff
}
```

Notes:

- `k.Use(f)` loads one feature explicitly (before `Start`). After `Start` the kernel is sealed and `Use` returns an error.
- `k.Handler()` returns an `http.Handler` if you want to mount the kernel inside your own server instead of using `k.Server`.
- Without `WithAdminToken` the admin API refuses everybody.
- `WithAuthenticate` defaults to "everyone is anonymous".

### Options

| Option | Default | Purpose |
| --- | --- | --- |
| `WithTimeout(d)` | 10s | Maximum run time of one handler. |
| `WithMaxBody(n)` | 1 MiB | Largest request body in bytes. |
| `WithLogger(l)` | `slog.Default()` | Logger. Each line carries the request ID. |
| `WithFlagStore(s)` | in memory | Where on/off switches are saved. Implement `kernel.FlagStore` (`Load`, `Save`) to persist them. |
| `WithAdminToken(t)` | none | Bearer token for `/admin`. |
| `WithAuthenticate(f)` | anonymous | Works out the `Caller` for each HTTP request. |
| `WithMaxInFlight(n)` | unlimited | Beyond `n` concurrent HTTP requests the kernel answers 503 at once. |
| `WithStorage(s)` | in memory | Database backend (see section 6). |
| `WithBus(b)` | in memory | Event bus. |
| `WithCache(c)` | in memory | Cache backend. |

### The ready-made binary

`cmd/kernel` is a ready-made `main` that wires everything above from the environment. Build and run it:

```sh
go build -ldflags "-X main.version=v0.1.0" -o kernel ./cmd/kernel
KERNEL_ADMIN_TOKEN=secret \
KERNEL_USER_TOKEN=usertoken \
DATABASE_URL=postgres://user:pass@localhost:5432/db \
REDIS_URL=redis://localhost:6379 \
./kernel -addr :8080
```

| Flag / variable | Meaning |
| --- | --- |
| `-addr` | Listen address (default `:8080`). |
| `-socket` | Unix socket for a separate features process (see section 8). |
| `-expect`, `-wait` | How many features must connect on the socket, and for how long to wait. |
| `-version` | Print the version and exit. |
| `KERNEL_ADMIN_TOKEN` | Admin bearer token. |
| `KERNEL_JWT_SECRET` | Turns on JWT sign-in (HS256, at least 32 bytes). A token must carry `sub` and `exp`; `"role":"operator"` makes the caller an operator, anything else an end user. An optional `tenant` claim sets `Caller.Tenant`. Tokens with `alg` other than HS256, bad signatures, or no/past `exp` are anonymous. |
| `KERNEL_JWT_ISSUER` | If set, the token's `iss` must match. |
| `KERNEL_USER_TOKEN` | Older shortcut: one shared token means "an end user". Prefer JWT. |
| `KERNEL_FLAGS_FILE` | Keep feature flags in this JSON file so they survive a restart (single kernel process). |
| `MARIADB_DSN` | Enables MariaDB/MySQL storage instead of Postgres, for example `user:pass@tcp(127.0.0.1:3306)/`. Set only one of `DATABASE_URL` and `MARIADB_DSN`. Same key-value store, per-feature database, migrations and request transactions; no per-feature role and no durable outbox yet. |
| `REDIS_URL` / `VALKEY_URL` | Cache backend. `redis://`, `rediss://`, `valkey://` and `valkeys://` URLs are accepted; Valkey uses the same adapter. Set only one. |
| `KERNEL_ADMIN_TOKENS_FILE` | JSON file of scoped admin tokens (see Operations). `KERNEL_ADMIN_TOKEN` still works and has every scope. |
| `KERNEL_AUDIT_LOG` | Append admin actions (flag changes, denied attempts) to this file as JSON lines. |
| `KERNEL_RATE_LIMIT` | Limit every operation per caller, `50:100` = 50 requests/second, burst 100. |
| `KERNEL_RATE_LIMIT_OPS` | Per-operation limits: `echo.say=5:10;wallet.pay=1:2`. |
| `KERNEL_CIRCUIT_BREAKER` | Circuit breakers are on by default; `off` disables them. `KERNEL_BREAKER_COOLDOWN` (default `30s`) sets how long a circuit stays open. |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Send traces to an OTLP/HTTP collector, for example `http://localhost:4318`. `OTEL_SERVICE_NAME` names the service (default `kernel`). |
| `KERNEL_DRAIN_DELAY` | On shutdown, report not ready for this long before closing (default `5s`). |
| `SQLITE_DIR` | Use SQLite storage: one file per feature in this directory. Good for tests, laptops and small edge installs. Set only one storage. |
| `MONGODB_URI` | Use MongoDB storage (key-value; needs a replica set for `InTx`), for example `mongodb://host:27017/?replicaSet=rs0`. Set only one storage. |
| `NATS_URL` | Send events through NATS JetStream, for example `nats://host:4222` (the server must run with `-js`). Set only one broker. |
| `STREAMS_URL` | Send events through Redis or Valkey Streams (`redis://` or `valkey://`). Set only one broker. |
| `RABBITMQ_URL` | Send events through RabbitMQ, for example `amqp://user:pass@host:5672/`. Set only one broker. |
| `KAFKA_BROKERS` | Send events through Kafka or Redpanda: `host1:9092,host2:9092`. Set only one broker. |
| `KERNEL_EVENT_GROUP` | Consumer group for broker events (default `kernel`). Kernels in one group share the work; a different group gets its own copy. |
| `DATABASE_URL` | Enables Postgres storage and the outbox. Feature flags are then stored in Postgres (`kernel.flags`) unless `KERNEL_FLAGS_FILE` is set. |

---

## 5. Call it over HTTP

Every operation is `POST /v1/{feature}/{op}`:

```sh
curl -X POST localhost:8080/v1/hello/say \
  -H 'Content-Type: application/json' \
  -H 'Authorization: Bearer usertoken' \
  -H 'Idempotency-Key: 7f3c...' \
  -d '{"name":"Sam"}'
```

- The body and the `Idempotency-Key` header are passed to the feature unchanged.
- The response status and body are exactly what the handler returned.
- Send `X-Request-ID` (up to 64 characters) to correlate logs; the kernel generates one if you do not, and echoes it in the response.
- Errors from the kernel and from `sdk.Err` are JSON: `{"error":{"code":"...","message":"..."}}`.

---

## 6. Storage, cache and events

### Store (key/value, per feature)

```go
err := h.Store().InTx(ctx, func(tx sdk.Tx) error {
	cur, err := sdk.GetJSON[Balance](ctx, tx, "balance:alice")
	if err != nil && !errors.Is(err, sdk.ErrNotFound) {
		return err
	}
	cur.Amount += 100
	return sdk.PutJSON(ctx, tx, "balance:alice", cur)
})
```

`InTx` commits all writes or none. `Get` returns `sdk.ErrNotFound` for a missing key.

### Postgres: schema, migrations, transactions

Give the kernel a Postgres storage and each feature gets its **own schema and database role**. A feature ships SQL migrations and hands them over in `Init`:

```go
//go:embed migrations/*.sql
var migrations embed.FS

func (f Feature) Init(h sdk.Host) error {
	sub, _ := fs.Sub(migrations, "migrations")
	h.Schema(sdk.Schema{Migrations: sub})
	// ...
}
```

- Files are named `NNNN_name.sql` (for example `0001_create_wallets.sql`). They are applied once each, in name order, forward only, under an advisory lock, with checksums that detect edited files.
- The kernel runs **one transaction per request**: it opens it before the handler and commits it if the handler succeeds.
- Wire it in your `main` (the `cmd/kernel` `main.go` shows the full version):

```go
pool, _ := postgres.Open(ctx, os.Getenv("DATABASE_URL"), 10)
store := postgres.New(pool)
_ = store.SetupOutbox(ctx)
outbox := postgres.NewOutbox(store, slog.Default())
go outbox.Run(ctx, time.Second)
k := kernel.New(kernel.WithStorage(store), kernel.WithBus(outbox))
```

### Cache key spaces

A feature declares every cache key space it uses, with a TTL:

```go
h.Keys(sdk.KeySpace{Name: "session", TTL: 15 * time.Minute})
sessions := h.Key("session")

_ = sessions.Set(ctx, "u1", []byte("..."))
v, ok, err := sessions.Get(ctx, "u1")
```

A space needs either a positive `TTL` or `Persistent: true` (never both, never neither). `h.Key` panics for an undeclared space, which becomes a startup error. For Redis use `redis.New(rdb)` from `adapters/redis` and pass it with `kernel.WithCache`.

### Events (bus)

```go
// publish
_ = h.Bus().Publish(ctx, sdk.Event{Topic: "deposit.confirmed", Payload: body})

// subscribe, from Init
h.Bus().Subscribe("deposit.confirmed", func(ctx context.Context, e sdk.Event) error {
	return credit(ctx, e.Payload)
})
```

With Postgres, events go through an **outbox** written in the same transaction as your data. Delivery is **at least once**: a handler may run more than once for the same event, so make handlers idempotent (for example, store the event ID and skip repeats). A switched-off feature's events wait in the outbox; they are not dropped. See `DESIGN.md`.

---

### Message brokers (RabbitMQ, Kafka)

Set `RABBITMQ_URL` or `KAFKA_BROKERS` and the kernel relays events through the broker instead of delivering them inside one process. Your feature code does not change: it still calls `h.Bus().Publish` and `Subscribe`.

```text
Publish (in a request)  ->  outbox row (same transaction as your data)
                        ->  relay publishes to the broker and waits for its confirmation
                        ->  broker  ->  handlers (retry, then dead-letter)
```

- **No event is lost.** The outbox row is marked sent only after the broker confirms it. If the broker is down, events wait in the outbox and go out when it returns. This is tested by stopping the real RabbitMQ and Redpanda containers mid-publish.
- **At least once.** A relay that crashes between the confirmation and marking the row sent publishes it again. Make handlers idempotent.
- **Retries and dead letters.** A handler that fails is retried up to 5 times with growing pauses (200ms, doubling to 10s). After that the event goes to `<topic>.dlq` and the kernel moves on. Other handlers of the same event are not affected. Fix the cause, then `broker.Replay` moves the dead letters back.
- **A switched-off feature** does not run its handlers; its events are retried, then dead-lettered, so switch it back on and replay.
- **Without Postgres** (MariaDB or no database), events go straight to the broker with no outbox, so an event can be lost if the process dies between a commit and its publish. The kernel logs a warning.
- RabbitMQ uses one durable topic exchange (`kernel.events`) and one durable queue per group and topic. Kafka uses one topic per event topic, one partition by default, and commits an offset only after the handler succeeds.

### Choosing storage and brokers

Every adapter below passes the same contract tests (`conformance/adaptertest`) against a real server, so features behave the same on any of them. Pick by what you operate, not by what your features need.

| Storage | Use it for | Notes |
| --- | --- | --- |
| Postgres (`DATABASE_URL`) | Production default | Schema and role per feature, request-wide transactions, durable outbox. |
| MariaDB/MySQL (`MARIADB_DSN`) | You already run it | Database per feature; no role isolation; DDL is not transactional; no outbox. |
| SQLite (`SQLITE_DIR`) | Tests, laptops, edge | One file per feature; pure Go, no cgo; one process should own the files; no outbox. |
| MongoDB (`MONGODB_URI`) | You already run it | Key-value only (no SQL, so migrations are refused); `InTx` needs a replica set; no outbox. |

| Broker | Delivery | Notes |
| --- | --- | --- |
| Kafka / Redpanda (`KAFKA_BROKERS`) | Replicated log, acks=all | Best for high volume and replay. |
| RabbitMQ (`RABBITMQ_URL`) | Persistent queues, publisher confirms | Best for work queues and routing. |
| NATS JetStream (`NATS_URL`) | Persistent stream, explicit acks | Lightweight; one binary to run. |
| Redis/Valkey Streams (`STREAMS_URL`) | Consumer groups; durable only as far as the server's AOF | Use when you already run Redis or Valkey and can accept its durability. |

Not built: S3-compatible object storage. It needs a new `Blobs` port in `sdk` (a change to the `Host` interface that every implementation has to follow), so it is its own piece of work rather than another adapter.

## 7. Features calling features

### Untyped call

```go
res, err := h.Call(ctx, "wallet", "balance", "", body)
```

Calls go back through `Dispatch`, so flags, timeouts and recovery apply. `FromFeature` callers may use `Internal` operations. `sdk.CallJSON[Req, Resp](ctx, h, feature, op, key, in)` is the typed-JSON version.

### Typed call (recommended)

A feature that offers a service defines a small interface in its own `api` module, implements `sdk.Provides`, and publishes it with `sdk.Provide`:

```go
// wallet/api (its own module)
type Wallet interface {
	Balance(ctx context.Context, userID string) (int64, error)
}

// in the wallet feature
func (f *Feature) Provide(h sdk.Host) error {
	sdk.Provide[api.Wallet](h, f.impl, func(get func() api.Wallet, gate sdk.Gate) api.Wallet {
		return guardedWallet{get: get, gate: gate} // calls gate() first, then get().Balance(...)
	})
	return nil
}
```

Another feature asks for it in `Init`:

```go
wallet := sdk.Require[api.Wallet](h)
bal, err := wallet.Balance(ctx, "u1")
```

The kernel calls `Provide` on every feature before any `Init`, and the value you get from `Require` checks the provider's flag on every call: if the provider is switched off, the call returns a clear error instead of running. Dependency cycles between features are rejected at startup.

---

## 8. Run features in a separate process

You can run the kernel and your features as two binaries talking over a Unix domain socket (gRPC, mode 0600, peer credentials checked).

Features process:

```go
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/gopcorn/kernel/client"
	"github.com/you/hello"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := client.Run(ctx, client.Config{
		KernelSocket: "/run/kernel/kernel.sock",
		OwnSocket:    "/run/kernel/features.sock",
	}, hello.Feature{})
	if err != nil {
		os.Exit(1)
	}
}
```

Kernel process:

```sh
./kernel -addr :8080 -socket /run/kernel/kernel.sock -expect 1 -wait 30s
```

The kernel waits until `-expect` features have said hello, then starts. A feature in the separate process can use everything an in-process one can, with these differences:

- `Store`, `Keys`/`Key`, `Cache`, `Bus` and `Schema` go through the kernel, which runs them on the feature's own scope (its own schema or database, its own key prefix). The data stays in the kernel's database; the feature process holds no database credentials.
- `Store.InTx` is one transaction on the kernel for the length of the call. Plain `Get`/`Put`/`Delete` calls are separate transactions, and none of them join the kernel's per-request transaction.
- `h.Store().(sdk.SQL)` is **not** available (rows do not cross the socket). A feature that needs its own SQL tables should run in-process.
- `Subscribe` handlers run in the feature process; the kernel delivers events to them over the socket. A handler error asks the bus to retry.
- Declare `Keys`, `Schema` and `Subscribe` in `Init`: they are sent to the kernel when the feature says hello, before the kernel starts.

Try it with the example feature:

```sh
./kernel -socket /tmp/k.sock &
go run ./client/example -socket /tmp/k.sock -own /tmp/f.sock &
curl -X POST localhost:8080/v1/echo/say -d 'hi'
```

---

### Operations: limits, breakers, health, metrics, traces, audit

**Rate limiting.** `KERNEL_RATE_LIMIT` (or `kernel.WithRateLimits`) limits requests that arrive over HTTP with a token bucket per caller and per operation. A caller is the signed-in subject, or the remote address when nobody is signed in (behind a proxy that address is the proxy's, so limit by user or run the limiter at the proxy). Over the limit: `429 rate_limited` with `Retry-After`; the handler never runs. Calls between features are not limited.

**Circuit breakers.** Each feature has a circuit. When at least 10 of its last 20 calls ran and half or more failed with status 500 or above, the circuit opens for 30 seconds: calls get `503 circuit_open` immediately (with `Retry-After`) and the feature is left alone. Then one probe is let through; success closes the circuit, failure reopens it. Only the kernel's view of 5xx counts, so a feature returning 4xx never trips it. Circuits are per feature, so one broken feature does not affect another. Tune with `kernel.WithCircuitBreaker`.

**Health.** `GET /healthz` is liveness (the process is serving; checks nothing else). `GET /readyz` is readiness: 503 while starting, while draining, or while a dependency check fails (the stock binary checks Postgres or MariaDB, and the cache). Add your own with `kernel.WithReadinessCheck`.

**Graceful shutdown.** On SIGTERM the stock binary calls `Drain` (so `/readyz` answers 503), waits `KERNEL_DRAIN_DELAY`, then lets running requests finish (up to 15 seconds).

**Metrics.** `GET /metrics` (admin token with the `metrics` scope) is the Prometheus text format: `kernel_requests_total{feature,op,status}`, `kernel_request_duration_seconds` (histogram), `kernel_in_flight`, `kernel_circuit_state{feature}`. `GET /admin/metrics` is the same data as JSON.

**Tracing.** Set `OTEL_EXPORTER_OTLP_ENDPOINT` and every operation call becomes an OpenTelemetry span `feature.op`. A call from one feature to another is a child span, so a single trace follows a whole request, and an incoming `traceparent` header continues the caller's trace. In code: `kernel.WithTracer(otel.New(tracerProvider, nil))` from `adapters/otel`.

**Scoped admin tokens and audit.** Put tokens in a JSON file (`KERNEL_ADMIN_TOKENS_FILE`), each at least 16 characters:

```json
[
  {"name": "ops",    "token": "a-long-random-token-1", "scopes": ["read", "metrics", "flags:write"]},
  {"name": "viewer", "token": "a-long-random-token-2", "scopes": ["read"]},
  {"name": "echo-owner", "token": "a-long-random-token-3", "scopes": ["flags:write:echo"]}
]
```

Scopes: `*` (everything), `read` (list features, catalog), `metrics`, `flags:write` (any feature), `flags:write:<feature>` (one feature). An unknown token is 401; a known token without the scope is 403. Every flag change and every denied admin request is written to the audit log (`KERNEL_AUDIT_LOG`, or the normal log with `audit=true`): who (the token's name, never the token), what, which feature, from and to, request ID and remote address.

## 9. Admin API

All admin routes need `Authorization: Bearer <admin token>` (a token with the right scope, see Operations).

| Route | Scope | Purpose |
| --- | --- | --- |
| `GET /admin/features` | `read` | Every feature: name, enabled, operations, version, rollout percent, tenant switches, circuit state. |
| `PUT /admin/features/{name}` | `flags:write` | `{"enabled": false}` switches a feature for everyone. `{"percent": 10}` limits it to 10% of users (100 removes the limit). Either or both. |
| `PUT /admin/features/{name}/tenants/{tenant}` | `flags:write` | `{"enabled": true\|false\|null}`: one tenant's own switch. `null` removes it. |
| `GET /admin/catalog` | `read` | Operations with their access level, request and response shape, and each feature's version. |
| `GET /admin/metrics` | `metrics` | Counters for calls and statuses, as JSON. |
| `GET /metrics` | `metrics` | The same in the Prometheus text format. |
| `GET /admin/ui` | none (the page); its calls need a token | A small web page for all of the above. |

```sh
curl -X PUT localhost:8080/admin/features/hello \
  -H 'Authorization: Bearer secret' -d '{"enabled": false}'
# now POST /v1/hello/say returns 503 feature_disabled
```

### Tenants, rollouts and versions

**Tenants.** A `Caller` has a `Tenant` (a customer organisation). Your `authenticate` function sets it (the stock binary reads the `tenant` claim of a JWT). The kernel uses it for two things, and your feature uses it to keep each tenant's data apart (prefix storage keys with `caller.Tenant`):

- *Per-tenant switches.* A tenant's own switch beats the global one **in both directions**: switch a feature off for one customer, or on for one customer while it is off for everybody else (a beta). Remove it with `null` and the tenant follows the global switch again.
- *Per-tenant quotas.* `RateLimits.PerTenant` (and `Tenants` for exceptions) is one request-per-second budget shared by all of a tenant's users, across every operation.

**Rollouts.** `{"percent": 10}` gives a feature to 10% of users. The same user always lands on the same side (a hash of the feature name and the user), so nobody flips between "has it" and "does not". Callers with no identity are placed at random, which gives the right share of traffic. Calls between features are not subject to a rollout, only the first call from outside. Raise the percent step by step (10, 50, 100) to roll out, set it to 0 to stop a bad release without redeploying.

**Order of decisions** for an outside call: the tenant's own switch if it has one; else the global switch; else, if a rollout is set, whether this user falls inside it.

**Versions.** A feature that has a `Version() string` method (see `sdk.Versioned`) shows it in `/admin/features`, the catalog and `kernelctl features`.

Switches, tenant switches and rollouts live in the flag store. The stock binary keeps them in Postgres, MariaDB, SQLite or MongoDB, whichever you run, or in a file with `KERNEL_FLAGS_FILE`. With your own `kernel.FlagStore`, also implement `kernel.SettingStore` to support tenant switches and rollouts; without it those two answer 501.

---

## 10. Test your feature

### Unit test with the in-memory host

`sdk/sdktest` provides a fake host backed by the memory adapters, so a feature can be tested without a kernel or a database. For a test that goes through the real checks, build a kernel in-process:

```go
k := kernel.New(kernel.WithTimeout(time.Second))
if err := k.Use(hello.Feature{}); err != nil { t.Fatal(err) }
if err := k.Start(); err != nil { t.Fatal(err) }

res := k.Dispatch(context.Background(), sdk.Request{
	Feature: "hello", Op: "say", Body: []byte(`{"name":"Sam"}`),
	Caller: sdk.Caller{Kind: sdk.EndUser, Subject: "u1"},
})
// res.Status == 200
```

Always run tests with `-race`.

### Conformance suite

`conformance.Run` checks that a kernel answers the documented statuses over HTTP. Run it against your own build:

```go
func TestConformance(t *testing.T) {
	conformance.Run(t, func(t *testing.T, features ...sdk.Feature) http.Handler {
		k := kernel.New(
			kernel.WithTimeout(conformance.Timeout),
			kernel.WithMaxBody(conformance.MaxBody),
			kernel.WithAdminToken(conformance.AdminToken),
			kernel.WithAuthenticate(conformance.Authenticate),
		)
		for _, f := range features {
			if err := k.Use(f); err != nil { t.Fatal(err) }
		}
		if err := k.Start(); err != nil { t.Fatal(err) }
		return k.Handler()
	})
}
```

---

## 11. Reference

### `sdk` essentials

```go
type Feature interface {
	Name() string
	Init(h Host) error
}

type Host interface {
	Handle(op Op)
	Call(ctx context.Context, feature, op, key string, body []byte) (Response, error)
	Store() Store
	Cache() Cache
	Bus() Bus
	Log() *slog.Logger
	Schema(s Schema)
	Keys(spaces ...KeySpace)
	Key(space string) KeyHandle
}

type Op struct {
	Name     string
	Access   Access // Public | User | Admin | Internal
	Request  any    // sample value, for the catalog
	Response any    // sample value, for the catalog
	Handle   Handler
}

type Handler func(ctx context.Context, req Request) Response
```

Helpers: `sdk.JSON`, `sdk.CallJSON`, `sdk.GetJSON`, `sdk.PutJSON`, `sdk.Err`, `sdk.Fail`, `sdk.Register`, `sdk.Provide`, `sdk.Require`, `sdk.ErrNotFound`.

### Status codes you will see

| Status | Code | Cause |
| --- | --- | --- |
| 401 | `unauthorized` | Operation needs a signed-in caller. |
| 403 | `forbidden` | Signed in but not allowed (or no access level set). |
| 404 | `unknown_feature` / `unknown_op` | Missing, or `Internal` called from outside. |
| 413 | `too_large` | Body over `WithMaxBody`. |
| 500 | `internal` | The handler panicked. Details are in the log, not the response. |
| 503 | `feature_disabled` / `overloaded` | Switched off, or over `WithMaxInFlight`. |
| 504 | `timeout` | The handler ran past `WithTimeout`. |

### Developing the kernel itself

```sh
make init                                        # creates go.work (gitignored)
make vet test
make isolation MODPATH=github.com/gopcorn/kernel
```

The modules require each other at placeholder version `v0.0.0`, which only resolves inside a workspace. If Go tries to download `sdk@v0.0.0` while building a module that has third-party dependencies, add replace lines to your local `go.work`:

```sh
for m in sdk kernel proto adapters conformance client; do
  go work edit -replace github.com/gopcorn/kernel/$m@v0.0.0=./$m
done
```

Postgres integration tests need a database:

```sh
export TEST_DATABASE_URL=postgres://postgres:pw@localhost:5432/postgres
(cd adapters && go test -race -tags integration ./...)
```

Commit conventions: Conventional Commits scoped to a module, such as `feat(sdk): add Request type`. Never commit `go.work`, `go.work.sum` or any token.
