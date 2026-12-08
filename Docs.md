# Using the kernel in your own projects

The kernel is a Go host for independent **features** (deposits, wallet, withdrawals and so on). You write a feature as a normal Go package that implements `sdk.Feature`. The kernel routes every call to it through one function, `Dispatch`, applies the same checks to every call, and lets you switch features on and off at runtime from an admin API.

- [Quick start](#quick-start)
- [Guide 1: one feature](#guide-1-one-feature)
- [Guide 2: two features that call each other](#guide-2-two-features-that-call-each-other)
- [Guide 3: a project with interconnected features and services](#guide-3-a-project-with-interconnected-features-and-services)
- Reference:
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
kernelctl ops                               # every operation, its access level, required scopes and guards
kernelctl auth check auth.yaml              # check a sign-in config before deploying it
```

The admin page is at `http://localhost:8080/admin/ui`. For a local database, cache and broker, run `make dev-up` in a checkout of the kernel repository (it prints the environment variables to export).

To work on the kernel itself, `kernelctl new project <module> --kernel-path <checkout>` uses your local copy instead of released versions.

---

## Guides

Three guides, each building on the last. Each one ends with something you can run. The numbered sections after them are the reference.

| Guide | You build | You learn |
| --- | --- | --- |
| [1. One feature](#guide-1-one-feature) | A hit counter | Operations, access levels, the store, a test |
| [2. Two features that call each other](#guide-2-two-features-that-call-each-other) | Orders that charge a wallet | Typed calls, the provider's on/off switch, startup checks |
| [3. A project with services](#guide-3-a-project-with-interconnected-features-and-services) | Orders, wallet and notifier on Postgres, Redis and Kafka | Separate processes, calls and events through the kernel, running it for real |

---

## Guide 1: one feature

Goal: one feature, `counter`, that counts hits per name. It uses the kernel's store, so the same code works on memory, SQLite, Postgres or MongoDB.

Make a project (see the quick start), then add `features/counter/counter.go`:

```go
package counter

import (
	"context"
	"errors"

	"github.com/gopcorn/kernel/sdk"
)

type Feature struct{}

func (Feature) Name() string { return "counter" }

type Count struct {
	N int `json:"n"`
}

type hitReq struct {
	Name string `json:"name"`
}

func (Feature) Init(h sdk.Host) error {
	h.Handle(sdk.Op{
		Name:     "hit",
		Access:   sdk.Public,
		Request:  hitReq{},
		Response: Count{},
		Handle: sdk.JSON(func(ctx context.Context, r sdk.Request, in hitReq) (Count, error) {
			if in.Name == "" {
				return Count{}, sdk.Err(400, "bad_request", "name is required")
			}
			var out Count
			err := h.Store().InTx(ctx, func(tx sdk.Tx) error {
				cur, err := sdk.GetJSON[Count](ctx, tx, "count:"+in.Name)
				if err != nil && !errors.Is(err, sdk.ErrNotFound) {
					return err
				}
				cur.N++
				out = cur
				return sdk.PutJSON(ctx, tx, "count:"+in.Name, cur)
			})
			return out, err
		}),
	})
	return nil
}
```

What to notice:

- `Access: sdk.Public` lets anyone call it. `sdk.User` needs a signed-in user, `sdk.Admin` an operator. Leave it out and every caller gets 403.
- For a finer rule add `Requires: []string{"counter:reset"}`: the caller must also hold that scope, or gets 403 `missing_scope` (see Scopes in section 3).
- `sdk.JSON` decodes the body, calls your function and encodes the answer. `sdk.Err(400, ...)` becomes an error response with that status.
- `InTx` writes all or nothing. A missing key returns `sdk.ErrNotFound`.
- The handler gets a context that is cancelled when the timeout passes. Hand it to everything that can wait.

Load it in `cmd/server/main.go` with `must(k.Use(counter.Feature{}))` (`kernelctl new feature counter` does this for you), run `go run ./cmd/server` and call it:

```sh
curl -XPOST localhost:8080/v1/counter/hit -d '{"name":"home"}'     # {"n":1}
curl -XPOST localhost:8080/v1/counter/hit -d '{"name":"home"}'     # {"n":2}
kernelctl features off counter                                    # now 503 feature_disabled
```

Test it without a database, using a kernel in the test:

```go
package counter

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
)

func TestHitCounts(t *testing.T) {
	k := kernel.New(kernel.WithTimeout(time.Second))
	if err := k.Use(Feature{}); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	hit := func() sdk.Response {
		return k.Dispatch(context.Background(), sdk.Request{Feature: "counter", Op: "hit", Body: []byte(`{"name":"home"}`)})
	}
	hit()
	if r := hit(); r.Status != 200 || !strings.Contains(string(r.Body), `"n":2`) {
		t.Fatalf("got %d %s", r.Status, r.Body)
	}
}
```

Run it with `go test -race ./...`. Data lives in memory until you give the kernel a storage (Guide 3).

---

## Guide 2: two features that call each other

Goal: `orders` charges a `wallet` before it accepts an order. Orders never imports the wallet's code. They share a small interface, and the kernel connects them.

```
POST /v1/orders/place  ->  kernel  ->  orders  --wallet.Debit-->  kernel  ->  wallet
```

**Step 1: the contract.** Put the interface in its own package. In a real project make it its own Go module (`wallet/api`), so callers depend on the contract and never on the wallet:

```go
// Package api is the small contract between wallet and its callers. In a real
// project this is its own module, so callers never import the wallet itself.
package api

import "context"

type Wallet interface {
	// Debit takes amount from the user's balance, or fails if it is too low.
	Debit(ctx context.Context, userID string, amount int64) error
	Balance(ctx context.Context, userID string) (int64, error)
}
```

**Step 2: the provider.** The wallet implements `sdk.Provides` and publishes the interface. The `guarded` wrapper asks the gate first, so a switched-off wallet gives a clear error instead of running:

```go
package wallet

import (
	"context"
	"errors"

	"github.com/acme/shop/api"
	"github.com/gopcorn/kernel/sdk"
)

type Feature struct{ h sdk.Host }

func (*Feature) Name() string { return "wallet" }

// Provide runs before any Init, so other features can Require the service.
func (f *Feature) Provide(h sdk.Host) error {
	sdk.Provide[api.Wallet](h, impl{f}, func(get func() api.Wallet, gate sdk.Gate) api.Wallet {
		return guarded{get: get, gate: gate}
	})
	return nil
}

func (f *Feature) Init(h sdk.Host) error { f.h = h; return nil }

type impl struct{ f *Feature }

type balance struct {
	Amount int64 `json:"amount"`
}

func (i impl) Balance(ctx context.Context, userID string) (int64, error) {
	b, err := sdk.GetJSON[balance](ctx, i.f.h.Store(), "bal:"+userID)
	if errors.Is(err, sdk.ErrNotFound) {
		return 0, nil
	}
	return b.Amount, err
}

func (i impl) Debit(ctx context.Context, userID string, amount int64) error {
	return i.f.h.Store().InTx(ctx, func(tx sdk.Tx) error {
		b, err := sdk.GetJSON[balance](ctx, tx, "bal:"+userID)
		if err != nil && !errors.Is(err, sdk.ErrNotFound) {
			return err
		}
		if b.Amount < amount {
			return sdk.Err(409, "insufficient_funds", "balance too low")
		}
		b.Amount -= amount
		return sdk.PutJSON(ctx, tx, "bal:"+userID, b)
	})
}

// guarded asks the gate first, so a switched-off wallet answers with a clear
// error instead of running.
type guarded struct {
	get  func() api.Wallet
	gate sdk.Gate
}

func (g guarded) Balance(ctx context.Context, u string) (int64, error) {
	if err := g.gate(); err != nil {
		return 0, err
	}
	return g.get().Balance(ctx, u)
}

func (g guarded) Debit(ctx context.Context, u string, n int64) error {
	if err := g.gate(); err != nil {
		return err
	}
	return g.get().Debit(ctx, u, n)
}
```

**Step 3: the caller.** `orders` asks for the interface in `Init`. It gets a value that checks the wallet's switch on every call:

```go
package orders

import (
	"context"

	"github.com/acme/shop/api"
	"github.com/gopcorn/kernel/sdk"
)

type Feature struct{}

func (Feature) Name() string { return "orders" }

type placeReq struct {
	Item  string `json:"item"`
	Price int64  `json:"price"`
}
type placeResp struct {
	OK bool `json:"ok"`
}

func (Feature) Init(h sdk.Host) error {
	wallet := sdk.Require[api.Wallet](h) // fails startup if no feature provides it
	h.Handle(sdk.Op{
		Name:   "place",
		Access: sdk.User,
		Handle: sdk.JSON(func(ctx context.Context, r sdk.Request, in placeReq) (placeResp, error) {
			if err := wallet.Debit(ctx, r.Caller.Subject, in.Price); err != nil {
				return placeResp{}, err
			}
			return placeResp{OK: true}, nil
		}),
	})
	return nil
}
```

**Step 4: load both.** Order does not matter, because the kernel calls every `Provide` before any `Init`:

```go
must(k.Use(&wallet.Feature{}))
must(k.Use(orders.Feature{}))
```

What the kernel does for you:

- If `orders` requires a wallet and nothing provides one, `Start` fails. You find out at boot, not on the first order.
- A dependency loop (orders needs wallet, wallet needs orders) is rejected at startup.
- If you switch the wallet off (`kernelctl features off wallet`), `place` returns an error from the gate. Switching off orders does not touch the wallet.
- An unrelated error in the wallet (`409 insufficient_funds`) travels back to the caller of `place` with its status.

Test both together:

```go
package wallet_test

import (
	"context"
	"testing"
	"time"

	"github.com/acme/shop/orders"
	"github.com/acme/shop/wallet"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
)

func TestOrderNeedsFunds(t *testing.T) {
	k := kernel.New(kernel.WithTimeout(time.Second))
	for _, f := range []sdk.Feature{&wallet.Feature{}, orders.Feature{}} {
		if err := k.Use(f); err != nil {
			t.Fatal(err)
		}
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	r := k.Dispatch(context.Background(), sdk.Request{
		Feature: "orders", Op: "place", Body: []byte(`{"item":"x","price":5}`),
		Caller: sdk.Caller{Kind: sdk.EndUser, Subject: "u1"},
	})
	if r.Status != 409 {
		t.Fatalf("an empty wallet must refuse: %d %s", r.Status, r.Body)
	}
}
```

Typed calls work only when both features run in the same process. To split them across processes, use untyped calls, as in Guide 3.

---

## Guide 3: a project with interconnected features and services

Goal: three features that talk to each other only through the kernel, and use Postgres, Redis and Kafka without importing any of them.

```
                    client
                      |
                      v  HTTP (:8080)
        +------------------------------+
        |            kernel            |---- Postgres (store, outbox)
        |  auth, limits, flags, audit  |---- Redis    (cache)
        +------------------------------+---- Kafka    (events)
            ^        ^        ^
            | Unix socket (gRPC)
        +------------------------------+
        |        features process      |
        |  wallet   orders   notifier  |
        +------------------------------+
```

The features process holds no database passwords and no broker addresses. It asks the kernel to store, cache and publish. The kernel has the credentials and puts each feature in its own scope: its own schema or database, its own cache key prefix.

| Feature | Does | Uses |
| --- | --- | --- |
| `wallet` | Holds balances. `credit` is for staff. `debit` is `Internal`, so only other features can call it. | Store |
| `orders` | Takes an order: charges the wallet, saves the order, caches the user's latest, announces `order.placed`. | Store, cache (Redis), bus (Kafka), a call to `wallet` |
| `notifier` | Reacts to `order.placed`. It is never called. | Bus, store |

**Step 1: the features.** The wallet:

```go
// Package wallet keeps balances. Its debit operation is Internal: only other
// features can call it, never an outside caller.
package wallet

import (
	"context"
	"errors"

	"github.com/gopcorn/kernel/sdk"
)

type Feature struct{}

func (Feature) Name() string { return "wallet" }

type balance struct {
	Amount int64 `json:"amount"`
}
type DebitReq struct {
	User   string `json:"user"`
	Amount int64  `json:"amount"`
}
type DebitResp struct {
	Left int64 `json:"left"`
}
type creditReq struct {
	User   string `json:"user"`
	Amount int64  `json:"amount"`
}

func (Feature) Init(h sdk.Host) error {
	h.Handle(sdk.Op{
		Name:   "credit",
		Access: sdk.Admin, // staff top up a wallet
		Handle: sdk.JSON(func(ctx context.Context, r sdk.Request, in creditReq) (balance, error) {
			var out balance
			err := h.Store().InTx(ctx, func(tx sdk.Tx) error {
				b, err := sdk.GetJSON[balance](ctx, tx, "bal:"+in.User)
				if err != nil && !errors.Is(err, sdk.ErrNotFound) {
					return err
				}
				b.Amount += in.Amount
				out = b
				return sdk.PutJSON(ctx, tx, "bal:"+in.User, b)
			})
			return out, err
		}),
	})
	h.Handle(sdk.Op{
		Name:   "debit",
		Access: sdk.Internal,
		Handle: sdk.JSON(func(ctx context.Context, r sdk.Request, in DebitReq) (DebitResp, error) {
			var out DebitResp
			err := h.Store().InTx(ctx, func(tx sdk.Tx) error {
				b, err := sdk.GetJSON[balance](ctx, tx, "bal:"+in.User)
				if err != nil && !errors.Is(err, sdk.ErrNotFound) {
					return err
				}
				if b.Amount < in.Amount {
					return sdk.Err(409, "insufficient_funds", "balance too low")
				}
				b.Amount -= in.Amount
				out = DebitResp{Left: b.Amount}
				return sdk.PutJSON(ctx, tx, "bal:"+in.User, b)
			})
			return out, err
		}),
	})
	return nil
}
```

Orders. Calls to other features use `sdk.CallJSON`, which goes back through the kernel, so flags, timeouts, limits and the circuit breaker apply to it. The key (`"debit:"+in.ID`) is passed to the wallet as the call's idempotency key. The wallet here does not dedupe on it, so a real wallet should store the key with the debit and skip repeats:

```go
// Package orders takes an order: it charges the wallet, saves the order,
// remembers it in the cache and announces it on the bus.
package orders

import (
	"context"
	"encoding/json"
	"time"

	"github.com/acme/shop/wallet"
	"github.com/gopcorn/kernel/sdk"
)

type Feature struct{}

func (Feature) Name() string { return "orders" }

type PlaceReq struct {
	ID    string `json:"id"`
	Item  string `json:"item"`
	Price int64  `json:"price"`
}
type Order struct {
	ID    string `json:"id"`
	User  string `json:"user"`
	Item  string `json:"item"`
	Price int64  `json:"price"`
}

func (Feature) Init(h sdk.Host) error {
	h.Keys(sdk.KeySpace{Name: "recent", TTL: 10 * time.Minute}) // lives in Redis when the kernel has REDIS_URL

	h.Handle(sdk.Op{
		Name:   "place",
		Access: sdk.User,
		Handle: sdk.JSON(func(ctx context.Context, r sdk.Request, in PlaceReq) (Order, error) {
			if in.ID == "" || in.Price <= 0 {
				return Order{}, sdk.Err(400, "bad_request", "id and a positive price are required")
			}
			// Another feature, through the kernel: flags, timeouts, limits and
			// the circuit breaker all apply to this call.
			if _, err := sdk.CallJSON[wallet.DebitReq, wallet.DebitResp](ctx, h,
				"wallet", "debit", "debit:"+in.ID, wallet.DebitReq{User: r.Caller.Subject, Amount: in.Price}); err != nil {
				return Order{}, err
			}
			o := Order{ID: in.ID, User: r.Caller.Subject, Item: in.Item, Price: in.Price}
			if err := h.Store().InTx(ctx, func(tx sdk.Tx) error {
				return sdk.PutJSON(ctx, tx, "order:"+o.ID, o)
			}); err != nil {
				return Order{}, err
			}
			body, _ := json.Marshal(o)
			_ = h.Key("recent").Set(ctx, o.User, body)
			if err := h.Bus().Publish(ctx, sdk.Event{Topic: "order.placed", Payload: body}); err != nil {
				return Order{}, err
			}
			return o, nil
		}),
	})
	h.Handle(sdk.Op{
		Name:   "recent",
		Access: sdk.User,
		Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
			v, ok, err := h.Key("recent").Get(ctx, r.Caller.Subject)
			if err != nil {
				return sdk.Fail(500, "internal", err.Error())
			}
			if !ok {
				return sdk.Fail(404, "not_found", "no recent order")
			}
			return sdk.Response{Status: 200, Body: v}
		},
	})
	return nil
}
```

The notifier:

```go
// Package notifier reacts to events. It never calls another feature.
package notifier

import (
	"context"
	"encoding/json"

	"github.com/acme/shop/orders"
	"github.com/gopcorn/kernel/sdk"
)

type Feature struct{}

func (Feature) Name() string { return "notifier" }

func (Feature) Init(h sdk.Host) error {
	// Delivery is at least once, so use the order ID to make this idempotent.
	h.Bus().Subscribe("order.placed", func(ctx context.Context, e sdk.Event) error {
		var o orders.Order
		if err := json.Unmarshal(e.Payload, &o); err != nil {
			return nil // a malformed event can never succeed; do not retry it
		}
		return h.Store().Put(ctx, "sent:"+o.ID, []byte(o.User))
	})
	return nil
}
```

**Step 2: one `main` for the features process.**

```go
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/acme/shop/notifier"
	"github.com/acme/shop/orders"
	"github.com/acme/shop/wallet"
	"github.com/gopcorn/kernel/client"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := client.Run(ctx, client.Config{
		KernelSocket: os.Getenv("KERNEL_SOCKET"),
		OwnSocket:    os.Getenv("FEATURES_SOCKET"),
	}, wallet.Feature{}, orders.Feature{}, notifier.Feature{})
	if err != nil {
		log.Fatal(err)
	}
}
```

**Step 3: run the kernel with your services.** The ready-made kernel reads everything from its environment. Start local services with `make dev-up` in a checkout of the kernel repository (it prints these variables), or point them at your own. Postgres is the production default, and with it events go through the outbox (see section 6).

```sh
export DATABASE_URL=postgres://postgres:pw@localhost:5432/postgres   # store, migrations, outbox
export REDIS_URL=redis://localhost:6379                              # cache
export KAFKA_BROKERS=localhost:9092                                  # events (or RABBITMQ_URL, NATS_URL)
export KERNEL_ADMIN_TOKEN=change-me-please-0123
export KERNEL_AUTH_CONFIG=/etc/kernel/auth.yaml                       # sign-in; see section 4

# -expect is the number of features that will connect (here 3)
./kernel -addr :8080 -socket /run/kernel/kernel.sock -expect 3 -wait 30s &
KERNEL_SOCKET=/run/kernel/kernel.sock FEATURES_SOCKET=/run/kernel/features.sock go run ./cmd/features
```

Start the kernel first. If the kernel restarts, restart the features process after it.

**Step 4: use it.** Tokens carry `sub` (the user) and, for staff, `"role":"operator"`.

```sh
# staff tops up alice's wallet
curl -XPOST localhost:8080/v1/wallet/credit -H "Authorization: Bearer $STAFF" -d '{"user":"alice","amount":20}'

# alice orders; the kernel charges her wallet, stores the order, caches it, publishes the event
curl -XPOST localhost:8080/v1/orders/place -H "Authorization: Bearer $ALICE" \
     -d '{"id":"o1","item":"book","price":5}'
curl -XPOST localhost:8080/v1/orders/recent -H "Authorization: Bearer $ALICE"

# an outside caller cannot reach an Internal operation
curl -XPOST localhost:8080/v1/wallet/debit -H "Authorization: Bearer $ALICE" -d '{}'    # 404 unknown_op
```

An order with too little money returns `409 insufficient_funds` from the wallet.

**What the kernel guarantees here**

| Situation | What happens |
| --- | --- |
| The wallet is switched off | `place` fails with the wallet's `503 feature_disabled`. Nothing is saved. |
| The wallet keeps failing | Its circuit opens (`503 circuit_open`), so orders stops waiting on it. It closes again after the cooldown. |
| Kafka is down when an order is placed | The event waits in the Postgres outbox and goes out when Kafka is back. With no Postgres the event can be lost, and the kernel logs a warning. |
| `notifier` sees the same event twice | Delivery is at least once. Its handler writes a key derived from the order ID, so a second run changes nothing. |
| `notifier` keeps failing on an event | The event is retried with backoff, then moved to `order.placed.dlq`. |
| Someone floods `place` | Set `KERNEL_RATE_LIMIT_OPS=orders.place=5:10` and callers beyond that get `429 rate_limited`. |

**Running a feature process has limits**

- Features in a separate process call each other with `sdk.CallJSON` or `h.Call`. Typed calls (`sdk.Provide` and `sdk.Require`) work only in-process.
- `h.Store().(sdk.SQL)` is not available there. A feature that needs its own SQL tables runs in the kernel's process, loaded with `k.Use`, and ships migrations with `h.Schema` (section 6).
- A third-party API (a payment provider, an SMS gateway) is called with your own HTTP client inside the feature, using the handler's `ctx` as the timeout. Only the stores, cache and bus go through the kernel.

**Watch and control it**

```sh
export KERNEL_ADMIN_TOKEN=change-me-please-0123
kernelctl features                           # state of wallet, orders, notifier
kernelctl features percent orders 10         # roll orders out to 10% of users
kernelctl features tenant orders acme off    # switch it off for one tenant
curl localhost:8080/metrics                  # Prometheus
curl localhost:8080/readyz                   # ready after features have joined
```

Next: section 8 for the socket in detail, section 6 for Postgres migrations and broker choices, and the operations part of section 8 for limits, metrics and tracing.

---

## Reference

The sections below describe each part in detail.

## 1. Concepts

| Term | Meaning |
| --- | --- |
| Feature | A Go value with `Name()` and `Init(h sdk.Host)`. It declares operations in `Init`. |
| Operation (`sdk.Op`) | One callable thing: a name, an access level and a handler. |
| Host (`sdk.Host`) | Everything a feature may use: store, cache, bus, logger, calls to other features. A feature cannot reach anything not on this list. |
| Access | `Public` (anyone), `User` (signed-in user or operator), `Admin` (operator only), `Internal` (other features only). |
| Caller | Who is calling: `Anonymous`, `EndUser`, `Operator` or `FromFeature`, plus the subject, tenant and scopes. You supply the code that works this out. |
| Scope | A named permission such as `payments:refund`. A caller holds a set of them (`Caller.Scopes`); an operation can require some (`Op.Requires`). |

Request and response bodies are **opaque bytes**. The kernel never parses them; each feature validates its own input.

### What happens on every call

`Dispatch` runs these checks in a fixed order. The first one that fails decides the answer.

| # | Check | Status |
| --- | --- | --- |
| 1 | Feature exists | 404 `unknown_feature` |
| 2 | Operation exists (an `Internal` op called from outside also gives 404) | 404 `unknown_op` |
| 3 | Feature is switched on | 503 `feature_disabled` |
| 4 | Caller is allowed by the access level | 401 `unauthorized` / 403 `forbidden` |
| 4b | Caller holds every scope in `Requires` (skipped for calls between features) | 403 `missing_scope` |
| 5 | Body within the size limit | 413 `too_large` |
| 5b | The operation's guards pass (skipped for calls between features) | 401 `guard_failed` |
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
- `Requires` (optional) lists scopes the caller must also hold. See Scopes below.
- `sdk.JSON` wraps a typed function as a `Handler`: it decodes the body into your request type, calls you, and encodes the response. Return `sdk.Err(status, code, msg)` for an error with a status, or `sdk.Response{Status: ..., Body: ...}` from a hand-written `Handler` if you want full control. `sdk.Fail(status, code, msg)` builds an error response.
- `sdk.Request` gives you `Feature`, `Op`, `Key` (the idempotency key from the `Idempotency-Key` header), `Body`, `Caller`, and `Headers` (only those the op lists; see Guards below).
- Your handler receives a context that is cancelled when the timeout expires. Pass it to everything that can block, because Go cannot stop a function from outside.

### Scopes

`Access` says what kind of caller may use an operation. `Requires` narrows it to callers who hold named permissions, called scopes:

```go
h.Handle(sdk.Op{
	Name:     "refund",
	Access:   sdk.User,                      // signed in...
	Requires: []string{"payments:refund"},   // ...and holding this scope
	Handle:   refund,
})
```

- The caller must hold **every** listed scope. One missing gives 403 `missing_scope`, naming the scope.
- Scopes come from `Caller.Scopes`, which your `authenticate` function fills in. With a sign-in config they come from the JWT `scope` claim (a space-separated string or a list), an API key's entry, or a gateway's scopes header.
- Operators are not exempt: an operator needs the scope like anyone else.
- A call from another feature (`FromFeature`) is not checked for scopes, just as it is not checked for `Access`. The calling feature has already checked its own caller.
- `Requires` is allowed only with `sdk.User` or `sdk.Admin`. On `Public` or `Internal` it stops startup, as does a name that is not a valid scope.
- Name scopes `feature:action`, for example `payments:refund`. A name is 1 to 128 letters, digits and `_ . : - /`.
- `sdk.Caller.Scopes` is an `sdk.ScopeSet`. Build one with `sdk.Scopes("a:b", "c:d")` or `sdk.ParseScopes("a:b c:d")`, and test it with `Has`, `HasAll` or `Missing` inside a handler that needs a rule of its own.
- The catalog, `kernelctl ops` and the admin page list each operation's required scopes.

### Guards: webhooks and callbacks

Some requests prove themselves rather than coming from a signed-in caller: a payment provider's callback, a signed webhook. A guard checks such a request before the handler runs.

```go
h.Handle(sdk.Op{
	Name:    "event",
	Access:  sdk.Public,
	Headers: []string{"X-Event-Type"}, // the only header the handler sees
	Guards: []sdk.Guard{sdk.HMACSHA256("X-Signature", "WEBHOOK_SECRET", sdk.HMACOptions{
		Prefix:          "sha256=",
		TimestampHeader: "X-Timestamp", // signed "<timestamp>.<body>"; older than 5 minutes is refused
	})},
	Handle: onEvent,
})
```

- **Guards only refuse.** Every guard in `Guards` must pass, or the answer is 401 `guard_failed`. The response never says which check failed; the reason is logged at debug level. Passing changes nothing about the caller: a guard on a `User` operation does not sign anyone in, and `Access` and `Requires` are checked first.
- **Order.** Guards run after the access, scope and body-size checks (see the table in section 1), so a guard never reads an oversized body. They do not run for calls from other features, and are not allowed on `Internal` operations.
- **Headers.** A handler sees only the headers its operation lists in `Headers`, through `r.Headers.Get(name)`. A guard also sees the headers it reads itself. `Authorization`, `Cookie` and `Proxy-Authorization` can never be listed: they carry sign-in credentials, which belong to the kernel. At most 16 headers per operation.
- **Built-in guards.**
  - `sdk.HMACSHA256(header, secret, opts)` checks a signature of the body, hex (default) or base64, with an optional `Prefix` and an optional timestamp header that stops replays.
  - `sdk.StaticKey(header, secret)` compares a shared key in constant time. Prefer a signature when the sender can make one.
  - `sdk.AllowIPs(cidrs...)` accepts only connections from the listed networks. It uses the connection's own address, never `X-Forwarded-For`; behind a proxy that is the proxy's address, so put the rule in the proxy instead.
  - `sdk.Custom(headers, func)` runs your own check. It sees the headers it lists.
- **Secrets.** `sdk.Secret("WEBHOOK_SECRET")` names an environment variable of the process that runs the guard. It must hold at least 16 characters, and a missing one stops startup. To rotate a secret without downtime, put the new value in `WEBHOOK_SECRET` and the old one in `WEBHOOK_SECRET_PREVIOUS`; both are accepted until you remove the old one.
- **Features in a separate process.** Built-in guards travel to the kernel as data and run there, with the kernel's environment holding the secret; the features process never needs it. A `Custom` guard runs in the features process, before the handler.
- **Testing.** `sdktest.Host.RunGuards(ctx, op, sdk.GuardRequest{...})` runs an operation's guards as the kernel would.
- `kernelctl ops`, the catalog and the admin page show each operation's guards, never their secrets.

**M-Pesa callbacks.** Safaricom's Daraja API does not sign its callbacks (STK push results, C2B confirmations), so there is no signature to check. The usual protection is to accept callbacks only from Safaricom's published IP addresses, and to treat the callback as a hint: confirm the payment with Daraja's query API before giving value.

```go
// MPESA_CALLBACK_CIDRS holds Safaricom's current callback ranges, comma-separated,
// taken from the Daraja documentation. Keep it outside the code: the list changes.
cidrs := strings.Split(os.Getenv("MPESA_CALLBACK_CIDRS"), ",")

h.Handle(sdk.Op{
	Name:   "stk_callback",
	Access: sdk.Public,
	Guards: []sdk.Guard{sdk.AllowIPs(cidrs...)},
	Handle: onSTKCallback, // record it, then confirm with the STK query API before crediting
})
```

If the kernel runs behind a load balancer, the connection's address is the load balancer's, and `AllowIPs` would refuse Safaricom. Then enforce the allow-list at the load balancer, and keep the confirm-before-crediting step either way.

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
- `WithAuthenticate` defaults to "everyone is anonymous". Instead of writing `authenticate` yourself you can load a sign-in config with `kernel/auth`; see Sign-in below.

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
| `WithMetrics(s...)` | none | Extra sources for `GET /metrics`, such as an `auth.Chain`. |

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
| `KERNEL_AUTH_CONFIG` | The sign-in config file (see Sign-in below). Use this or the three older variables that follow, not both. |
| `KERNEL_JWT_SECRET` | Older: turns on JWT sign-in (HS256, at least 32 bytes). A token must carry `sub` and `exp`; `"role":"operator"` makes the caller an operator, anything else an end user. An optional `tenant` claim sets `Caller.Tenant`, and an optional `scope` claim (space-separated, or a list) sets `Caller.Scopes`. Tokens with `alg` other than HS256, bad signatures, or no/past `exp` are anonymous. |
| `KERNEL_JWT_ISSUER` | Older: if set, the token's `iss` must match. |
| `KERNEL_USER_TOKEN` | Older: one shared token means "an end user". Prefer JWT or API keys. |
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

### Sign-in

The stock binary (and a project made with `kernelctl new project`) reads its sign-in rules from the YAML file named by `KERNEL_AUTH_CONFIG`. Adding an identity provider, an API key or a gateway is a change to that file, not to code. Check a file before you deploy it:

```sh
kernelctl auth check auth.yaml           # as the kernel would at startup, secrets included
kernelctl auth check --no-env auth.yaml  # on a machine without the secrets
```

```yaml
providers:                      # tried in this order
  - name: idp                   # shows in logs and metrics
    jwt:
      algorithm: RS256          # HS256, RS256 or ES256; tokens naming another are rejected
      jwks_url: https://login.example.com/.well-known/jwks.json
      issuer: https://login.example.com
      audience: shop            # optional: must be in the token's aud
      claims: {subject: sub, tenant: tenant, scopes: scope, role: role}   # these are the defaults
      operator_role: operator   # a role (string or list) that makes the caller an operator
  - name: partners
    api_key:
      header: X-Api-Key         # the default
      keys_file: api-keys.yaml  # relative to this file
  - name: gateway
    trusted_header:
      header: X-Authenticated-User
      tenant_header: X-Authenticated-Tenant   # optional
      scopes_header: X-Authenticated-Scopes   # optional, space-separated
      from_cidrs: [10.0.0.0/8]
  - name: legacy
    bearer_token:
      token_env: KERNEL_USER_TOKEN   # one shared token; prefer API keys
```

How a request is decided:

- **The first provider that recognises the credential decides, and its answer is final.** Providers recognise requests by shape: a JWT (from their issuer, when one is set), a header that is present, a bearer token that is not a JWT. A credential that provider rejects makes the caller anonymous; it is never tried by the next provider, so a forged token cannot fall through to a weaker check.
- **No credential means anonymous**, never an error. Public operations still work; others answer 401.
- **The decoding is strict.** An unknown field, a field under the wrong provider, a missing secret, a secret that is too short or a broken keys file stops the kernel from starting.

Each provider type:

- **`jwt`**. HS256 takes its secret from the environment variable named by `secret_env` (at least 32 bytes); the secret never goes in the file. RS256 and ES256 take public keys from `jwks_url` (https, except on localhost). The keys are fetched at start and every `jwks_refresh` (default 1h), in the background. A token with an unknown key id is rejected and starts a refresh, at most once per `jwks_min_refresh` (default 5m), so a key rotation is picked up quickly but a flood of bad tokens cannot hammer the identity provider. A token must name its key id (`kid`). Keys named inside a token (`jku`, `jwk`, `x5u`) are never used. A token needs `exp`; `nbf` and `iss` are checked when present or configured. With more than one `jwt` provider, each needs its own `issuer`.
- **`api_key`**. The keys file holds SHA-256 hashes, never the keys:

  ```yaml
  keys:
    - name: acme-prod                 # shows in logs; not secret
      sha256: 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08
      subject: partner:acme
      tenant: acme                    # optional
      scopes: [catalog:read]          # optional
      operator: false                 # optional
  ```

  Make a hash with `printf %s "$KEY" | shasum -a 256`. Send the kernel `SIGHUP` after editing the file to add or revoke keys without a restart; a file that fails to load keeps the old keys and logs the error.
- **`trusted_header`**. For a gateway that has already signed the user in. The headers count only on connections from `from_cidrs` (the connection's own address; `X-Forwarded-For` is never read) and are removed from every other request. The caller is always an end user, never an operator. If anything can reach the kernel without going through the gateway, prefer a `jwt` provider with a token the gateway signs.
- **`bearer_token`**. One shared token (at least 16 characters) sent as `Authorization: Bearer`, for tokens that are not JWTs.

The older variables still work when `KERNEL_AUTH_CONFIG` is not set: `KERNEL_JWT_SECRET` and `KERNEL_JWT_ISSUER` become a `jwt` provider named `jwt`, and `KERNEL_USER_TOKEN` a `bearer_token` provider named `user-token`. Setting both the file and the older variables is an error.

At startup the kernel logs the provider names (never secrets). Rejections are logged at debug level with the provider and the reason, never the credential. `GET /metrics` counts outcomes in `kernel_auth_requests_total{provider,result}`, where `result` is `accepted`, `rejected`, or `none` (no provider recognised the request). A sharp rise in `rejected` is worth an alert.

Cost per request, measured on one core of a laptop: HS256 about 1.2 µs, RS256 about 29 µs, ES256 about 56 µs, an API key or gateway header about 0.1 µs, and no credential about 0.06 µs.

In your own `main`, the same thing is a few lines:

```go
cfg, err := auth.LoadFile(os.Getenv("KERNEL_AUTH_CONFIG")) // github.com/gopcorn/kernel/kernel/auth
must(err)
chain, err := auth.New(cfg)
must(err)
chain.Start(ctx) // fetches JWKS keys, then keeps them fresh
k := kernel.New(kernel.WithAuthenticate(chain.Authenticate), kernel.WithMetrics(chain) /* , ... */)
```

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

**Metrics.** `GET /metrics` (admin token with the `metrics` scope) is the Prometheus text format: `kernel_requests_total{feature,op,status}`, `kernel_request_duration_seconds` (histogram), `kernel_in_flight`, `kernel_circuit_state{feature}`, and with a sign-in config `kernel_auth_requests_total{provider,result}`. `GET /admin/metrics` is the same data as JSON.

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
| `GET /admin/catalog` | `read` | Operations with their access level, required scopes, request and response shape, and each feature's version. `kernelctl ops [feature]` prints the access columns. |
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
	Access   Access   // Public | User | Admin | Internal
	Requires []string // scopes the caller must hold; User or Admin only
	Headers  []string // request headers the handler may read
	Guards   []Guard  // checks on the request itself: HMACSHA256, StaticKey, AllowIPs, Custom
	Request  any      // sample value, for the catalog
	Response any      // sample value, for the catalog
	Handle   Handler
}

type Handler func(ctx context.Context, req Request) Response
```

Helpers: `sdk.Scopes`, `sdk.ParseScopes`, `sdk.JSON`, `sdk.CallJSON`, `sdk.GetJSON`, `sdk.PutJSON`, `sdk.Err`, `sdk.Fail`, `sdk.Register`, `sdk.Provide`, `sdk.Require`, `sdk.ErrNotFound`.

### Status codes you will see

| Status | Code | Cause |
| --- | --- | --- |
| 401 | `unauthorized` | Operation needs a signed-in caller. |
| 403 | `forbidden` | Signed in but not allowed (or no access level set). |
| 401 | `guard_failed` | A guard refused the request (a bad signature, key or address). |
| 403 | `missing_scope` | Allowed by the access level, but missing a scope the operation requires. |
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
