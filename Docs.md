# Use the kernel in your own projects

The kernel is a Go host for independent **features**, for example deposits, a wallet or withdrawals. A feature is a normal Go package that implements `sdk.Feature`. The kernel sends every call to a feature through one function, `Dispatch`. `Dispatch` does the same checks on every call. You can switch features on and off at runtime through an admin API.

- [Ways to use the kernel](#ways-to-use-the-kernel)
- [Quick start](#quick-start)
- [Secure the kernel](#secure-the-kernel)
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
  - [7. Calls between features](#7-calls-between-features)
  - [8. Run features in a separate process](#8-run-features-in-a-separate-process)
  - [9. Admin API](#9-admin-api)
  - [10. Test your feature](#10-test-your-feature)
  - [11. Reference](#11-reference)

---

## Ways to use the kernel

You have two ways to run your features. The first way is the default. Use it unless you have a reason to use the second.

**Default: a features process and the ready-made kernel.** You write features. You do not write a `main` for the kernel.

```
   curl, apps
       |  HTTP :8080
       v
  +----------------------------+  Postgres, Redis, Kafka ...
  | kernel (ready-made binary) |-------------------------------
  +----------------------------+  (the kernel has the credentials)
       |  Unix socket
       v
  +----------------------------+
  | your features process      |  cmd/features: client.Run(...)
  +----------------------------+
```

**Embedded: the kernel in your program.** You write one program with `kernel.New`, and your features run inside it.

```
   curl, apps
       |  HTTP :8080
       v
  +----------------------------+  Postgres, Redis, Kafka ...
  | your program (cmd/server)  |-------------------------------
  |  kernel.New + your features|  (your program has the credentials)
  +----------------------------+
```

| | **Features process and ready-made kernel** (default) | **Embedded kernel** |
| --- | --- | --- |
| What you run | The `kernel` binary, and your own program (`cmd/features`) | One program (`cmd/server`) that builds the kernel with `kernel.New` |
| Who writes `main` for the kernel | Nobody. You set the kernel with environment variables. | You |
| Where the database password and the broker address are | In the kernel only. Your features cannot read them. | In your program |
| New kernel version | Replace the `kernel` binary. Your code does not change. | Update the module and build again |
| Typed calls (`sdk.Provide`, `sdk.Require`) | Between features in the same features process | Between all features |
| Your own code in the kernel (a sign-in method that is not in the config, a storage adapter) | Not possible | Possible |

The two ways use the same features. A feature imports only the `sdk`, so it runs in both ways without a change.

How to start:

| You want | Do this |
| --- | --- |
| A new project in five minutes | `kernelctl new project`. It makes the default layout. See the [Quick start](#quick-start). |
| A new project with the kernel in your program | `kernelctl new project --embedded`. |
| To add the kernel to a project that you have | Install the `kernel` binary, then write `cmd/features/main.go`. See [section 8](#8-run-features-in-a-separate-process). |
| To try a single feature without a kernel | Test it with `sdktest`. See [section 10](#10-test-your-feature). |

---

## Quick start

This procedure takes approximately five minutes. It makes a project with one feature and runs it. The project uses the default layout: your features run in their own process, next to the ready-made kernel.

1. Install the two programs:

   ```sh
   go install github.com/gopcorn/kernel/cmd/kernelctl@latest
   go install github.com/gopcorn/kernel/cmd/kernel@latest
   ```

   `kernelctl` makes and controls projects. `kernel` is the ready-made kernel. To find your version, run `kernelctl version`.

2. Make a project. The project has a feature with the name `hello`:

   ```sh
   kernelctl new project github.com/acme/shop
   cd shop
   ```

3. Add a second feature with the name `orders`. The command also adds the feature to `cmd/features/main.go`:

   ```sh
   kernelctl new feature orders
   ```

4. Start the kernel and your features together:

   ```sh
   kernelctl dev
   ```

   The command builds `cmd/features`, starts `kernel` and starts your features process. It stops both when you press Ctrl-C. In development, the admin token is `change-me-please-0123`. The settings of the kernel come from `kernel.env`, if the file exists. See `kernel.env.example`.

5. In a second terminal, call the two features:

   ```sh
   curl -XPOST localhost:8080/v1/hello/say -d '{"name":"world"}'
   curl -XPOST localhost:8080/v1/orders/say -d '{"name":"Sam"}'
   ```

   Result: each call returns a JSON message. These operations are `Public`, so no sign-in is necessary.

6. Control the server while it runs:

   ```sh
   export KERNEL_ADMIN_TOKEN=change-me-please-0123
   kernelctl features                          # state, version, rollout and tenant switches
   kernelctl features off orders               # orders now answers 503 feature_disabled
   kernelctl features percent hello 10         # only 10% of users get hello
   kernelctl features tenant hello acme off    # hello is off for the tenant acme only
   kernelctl ops                               # each operation, its access level, scopes, guards and policy
   kernelctl auth check auth.yaml              # check a sign-in config before you deploy it
   kernelctl policy show                       # the policy file in force; "policy reload" reads it again
   ```

The dashboard is at `http://localhost:8080/admin/ui`. Paste the admin token to sign in.

To get a local database, cache and broker, run `make dev-up` in a checkout of the kernel repository. The command shows the environment variables to export. Put them in `kernel.env`.

### Without kernelctl dev

`kernelctl dev` is a convenience for development. It does what you do by hand in production:

```sh
kernel -socket /run/shop/kernel.sock &
KERNEL_SOCKET=/run/shop/kernel.sock FEATURES_SOCKET=/run/shop/features.sock ./features
```

You can start the two programs in any order. If the kernel restarts, the features process joins it again by itself. See [section 8](#8-run-features-in-a-separate-process).

### Install from a checkout

Use this procedure to work on the kernel itself, or to use changes that are not released yet. It gives you the `kernelctl` from the checkout and makes projects that use your local copy of the kernel.

1. Get the code and make the Go workspace:

   ```sh
   git clone https://github.com/gopcorn/kernel.git
   cd kernel
   make init
   ```

2. Install `kernelctl` from the checkout:

   ```sh
   go install ./cmd/kernelctl
   ```

3. Make projects with `--kernel-path`. Add `--embedded` to put the kernel in your program:

   ```sh
   kernelctl new project github.com/acme/shop ~/src/shop --kernel-path "$PWD"
   ```

---

## Secure the kernel

The kernel is the most trusted part of your system. It holds the database credentials, the cache and broker addresses, the secrets of the guards and the admin tokens. It can call every feature. A person who controls the kernel controls all your data. Protect it as you protect a database server.

This page tells you what to do today. Where the kernel does not protect you yet, the page says so.

### Who trusts whom

| Part | It holds | It can |
| --- | --- | --- |
| The kernel | Database credentials, the cache and broker addresses, guard and sign-in secrets, admin tokens | Read and write the data of all features, call all features, change switches and the policy |
| Your features process | Nothing from the list above | Ask the kernel to store, cache, publish and run SQL for its features. Call other features through the kernel |
| A caller (a user, a partner, a provider) | Its own credential | Call the operations that its access level, scopes and guards allow |
| An administrator | An admin token with scopes | Do what the scopes of the token allow in the admin API and the dashboard |

Treat your features process as trusted code. A feature in it can read and write the data of all features in the same process. The features process has no database password, but through the kernel it can run SQL for its features. A process cannot use the features of another process, because the kernel checks the session of each call.

### Do these first

1. **Use TLS.** The kernel can serve HTTPS itself. Set a certificate and a key:

   ```sh
   KERNEL_TLS_CERT=/etc/shop/tls.crt
   KERNEL_TLS_KEY=/etc/shop/tls.key
   ```

   The kernel refuses to start with only one of the two, or with a key that does not match the certificate. It accepts TLS 1.2 or later. Send `SIGHUP` to load a renewed certificate. If the new files do not load, the kernel keeps the old certificate and logs the error. Without these settings the kernel serves plain HTTP and logs a warning. In that case, put TLS in front of it with a reverse proxy or a load balancer.

2. **Keep the admin routes off the public network.** The admin API (`/admin/...`), the dashboard and `/metrics` can have their own listener. Set an address that only your operators can reach:

   ```sh
   kernel -addr :8080 -admin-addr 127.0.0.1:9090
   ```

   You can also set `KERNEL_ADMIN_ADDR`. Then the main address serves the operations, `/healthz` and `/readyz` only. `/admin` and `/metrics` answer 404 there. The admin address serves the admin API, the dashboard, `/metrics` and `/healthz`, and no operations. Both addresses use the TLS settings of step 1.

   To make the admin address stricter, ask for a client certificate. Only a client with a certificate from your CA can connect to it:

   ```sh
   KERNEL_TLS_CLIENT_CA=/etc/shop/ops-ca.pem
   ```

   `KERNEL_TLS_CLIENT_CA` needs TLS and an admin address. `kernelctl` reads `KERNEL_CACERT` (the CA that signed the kernel certificate), `KERNEL_CLIENT_CERT` and `KERNEL_CLIENT_KEY`.

   If you use a proxy and do not use an admin address, block `/admin` and `/metrics` in the proxy, and give your operators another way in, for example a VPN or a second internal host name.

   ```nginx
   limit_req_zone $binary_remote_addr zone=admin:1m rate=5r/s;     # in the http block

   server {
       listen 443 ssl;
       server_name api.example.com;
       ssl_certificate     /etc/ssl/api.crt;
       ssl_certificate_key /etc/ssl/api.key;

       location /admin   { return 404; }
       location /metrics { return 404; }
       location /        { proxy_pass http://127.0.0.1:8080; proxy_set_header Host $host; }
   }
   ```

   > **NOTE:** Behind a proxy, the address of the connection is the address of the proxy. The `AllowIPs` guard and the `trusted_header` provider use the address of the connection. Put the IP allow-list in the proxy, or give the kernel a private address that only the proxy can reach. See [Guards](#guards-webhooks-and-callbacks).

3. **Give each person their own scoped admin token.** Use `KERNEL_ADMIN_TOKENS_FILE` with one token for each person or tool, and only the scopes that it needs. Make each token with `openssl rand -hex 32`. Do not use `KERNEL_ADMIN_TOKEN` (all scopes) in production. The development value `change-me-please-0123` that `kernelctl dev` uses is public. The kernel reads the tokens file at startup, so restart the kernel to add or remove a token.

   The kernel blocks an address after 5 failed admin sign-ins in 5 minutes, for 15 minutes. Every admin request from that address then gets 429, also one with a good token. Each failed sign-in also waits 250 ms. Change this with `KERNEL_ADMIN_LOCKOUT=failures:window:block` (for example `3:1m:30m`), or turn it off with `KERNEL_ADMIN_LOCKOUT=off`. Behind a proxy, all callers share the address of the proxy, so a block affects all of them. Use a separate admin address (step 2), and limit sign-ins in the proxy as well. A token can have an `expires` date in the tokens file.

4. **Write the audit trail where you cannot change it.** Set `KERNEL_AUDIT_LOG` and ship the file to your log system. Each admin action and each refusal is a line with the name of the token, never the token. Alert on `admin.denied`.

5. **Make the socket private.** The kernel makes its socket with mode 0600 and, on Linux, accepts only a process of the same user. When a features process says hello, the kernel gives it a session. A session can use only the features that its process said hello for. A process cannot read the store or the cache of another process, publish for it, or call as one of its features. A process with no session can do nothing. For more, set `KERNEL_SOCKET_TOKEN_FILE` on the kernel and on the features process (`SocketSecretFile` in `client.Config`): a process without the secret cannot say hello. On Linux, `KERNEL_SOCKET_UIDS` lists other user IDs that may connect. Run the kernel and the features process as the same service user, and put the sockets in a directory that only that user can enter (mode 0700), for example `/run/shop`. On systems other than Linux there is no peer check. Use those systems for development only.

6. **Give the kernel the database rights that it needs, and no more.**

   | Storage | What to do |
   | --- | --- |
   | Postgres | Use a dedicated database and a dedicated role for the kernel. The role must be able to create roles and schemas in that database. It must not be a superuser. The kernel makes a schema and a login-less role for each feature, and runs the SQL of a feature as that role. Allow connections only from the kernel host, and use `sslmode=verify-full`. |
   | MariaDB or MySQL | The account in `MARIADB_DSN` needs `CREATE USER` and `GRANT OPTION`, so that the kernel can make one database user for each feature. The SQL of a feature runs as that user, with the rights `SELECT`, `INSERT`, `UPDATE`, `DELETE` and `CREATE TEMPORARY TABLES` on the database of the feature only. Use a dedicated account that can reach only the databases of your features. The passwords of the feature users are random. They are in the table `kernel_system.feature_users`, which no feature user can read. |
   | SQLite | Keep `SQLITE_DIR` in a directory that only the service user can read. |
   | MongoDB | Turn on authentication and TLS. The kernel uses key-value only. |
   | Redis, Kafka, RabbitMQ, NATS | Turn on authentication and TLS. Allow connections only from the kernel host. The features process never connects to them. |

7. **Keep secrets out of the code and the features process.** Give the kernel its secrets from your secret manager as environment variables. Do not commit `kernel.env`. The features process does not need `DATABASE_URL`, `REDIS_URL`, broker addresses or guard secrets. Do not give them to it. Settings that hold a secret (`DATABASE_URL`, `REDIS_URL`, `KERNEL_ADMIN_TOKEN` and others) can come from a file: set `NAME_FILE` in place of `NAME`. The secret of a guard can also come from `NAME_FILE`, and `SIGHUP` reads it again without a restart. Change a guard secret without downtime with `NAME_PREVIOUS`. See [Guards](#guards-webhooks-and-callbacks).

8. **Choose strong sign-in.** Use a `jwt` provider with RS256 or ES256 and your identity provider in place of a shared HS256 secret. Make API keys with `openssl rand -hex 24` or longer. Use `trusted_header` only if no client can reach the kernel without the gateway. Use a policy file to make sensitive operations stricter without a release. See [Sign-in](#sign-in).

9. **Set limits.** `KERNEL_RATE_LIMIT`, `KERNEL_RATE_LIMIT_OPS`, `KERNEL_MAX_BODY`, `KERNEL_TIMEOUT` and `KERNEL_MAX_IN_FLIGHT` protect the kernel and your features. The HTTP server also has timeouts for slow clients. Rate limits are for one kernel process. With more than one kernel, each has its own counters.

10. **Close the network around the kernel.** Only the proxy needs to reach the kernel port. Only the kernel needs to reach the database, the cache and the broker. A firewall or a network policy must say so. The kernel needs no other connection to the internet, except for the JWKS address of your identity provider.

### Run the programs with few rights

For systemd, start from this unit for the kernel. Use the same `User` for the features process.

```ini
[Service]
User=shop
Group=shop
EnvironmentFile=/etc/shop/kernel.env        # mode 0600, owner shop
ExecStart=/usr/local/bin/kernel -addr 127.0.0.1:8080 -socket /run/shop/kernel.sock
RuntimeDirectory=shop
RuntimeDirectoryMode=0700
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
CapabilityBoundingSet=
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
SystemCallFilter=@system-service
```

In a container, run as a user that is not root, use a read-only file system, drop all capabilities and set `no-new-privileges`. Put the two programs in containers that share a volume for the socket directory, and give both the same user ID.

### What the kernel does for you

- It checks every call in the same order: the feature, the operation, the switch, the access level, the scopes, the body size, the guards.
- It reads sign-in config strictly. An unknown field, a missing secret or a short secret stops the kernel at startup.
- The first sign-in provider that recognises a credential gives the only answer. A forged token cannot fall through to a weaker check.
- A guard can only refuse. A policy can only make rules stricter. A feature cannot read the credentials of a caller.
- It compares tokens and keys in constant time, and keeps only hashes of API keys.
- On Postgres, each feature has its own schema and role.
- It refuses to run a feature on an old kernel that does not enforce the checks of its operations.
- The dashboard keeps the admin token for the browser tab only, and sends a strict content security policy. Open the dashboard only over TLS, on a private network.

### Known limits

These are the places where the kernel does not protect you yet. Each one has a way to reduce the risk today.

| Limit | Effect | What to do today |
| --- | --- | --- |
| Without a separate admin address, the admin routes use the public port | Anybody who reaches the port can try admin tokens | Set `-admin-addr`, or block `/admin` and `/metrics` at the proxy (step 2) |
| The peer check is for Linux and for the same user | On other systems only the file mode protects the socket. On Linux, a process of the same user can connect and say hello for a feature name that is not taken, or take the name of a process that cannot be reached | Use a private socket directory. Use other systems for development only |
| Rate limits and circuit breakers are for one kernel process by default | With more than one kernel, the limits add up | Set `KERNEL_RATE_LIMIT_SCOPE=shared` (needs Redis or Valkey) for rate limits. Breakers stay for one process |
| Only Postgres has a durable outbox | With `KERNEL_EVENTS=at-most-once`, a stopped process can lose an event. Without that setting, the kernel refuses a broker on other storage | Use Postgres when you cannot lose events |

### Watch for attacks

- `kernel_auth_requests_total{result="rejected"}` goes up when somebody sends bad credentials.
- The audit log has `admin.denied` for each refused admin request.
- A rise in 401 `guard_failed` on a webhook can mean that somebody tests your endpoint.
- `kernelctl ops` shows each operation with its access level, scopes, guards and policy. Read it before each release.
- `kernelctl auth check auth.yaml` checks a sign-in config as the kernel does at startup. Run it in your pipeline.

### Report a vulnerability

Do not open a public issue for a security problem. Use the **Security** tab of the repository on GitHub to report it to the maintainers in private.

---

## Guides

Each guide uses the result of the guide before it. Each guide ends with something that you can run. The numbered sections after the guides are the reference.

| Guide | You make | You learn |
| --- | --- | --- |
| [1. One feature](#guide-1-one-feature) | A hit counter | Operations, access levels, the store, a test |
| [2. Two features that call each other](#guide-2-two-features-that-call-each-other) | Orders that charge a wallet | Typed calls, the on/off switch of a provider, sign-in with API keys, scopes |
| [3. A project with services](#guide-3-a-project-with-interconnected-features-and-services) | Orders, wallet and notifier on Postgres, Redis and Kafka | Separate processes, calls and events through the kernel, a production setup |

---

## Guide 1: one feature

In this guide, you make one feature, `counter`. It counts hits for each name. It uses the store of the kernel, so the same code works on memory, SQLite, Postgres or MongoDB.

**Before you start:** make a project. See the [Quick start](#quick-start).

### Step 1: Write the feature

1. Make the feature and add it to `cmd/features/main.go`:

   ```sh
   kernelctl new feature counter
   ```

2. Replace the contents of `features/counter/counter.go` with this code:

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

Important points in this code:

- `Access: sdk.Public` lets all callers use the operation. `sdk.User` needs a signed-in user. `sdk.Admin` needs an operator. If you do not set `Access`, all callers get 403.
- For a finer rule, add `Requires: []string{"counter:reset"}`. Then the caller must also hold that scope. A caller without it gets 403 `missing_scope`. See [Scopes](#scopes).
- `sdk.JSON` decodes the body, calls your function and encodes the answer. `sdk.Err(400, ...)` becomes an error response with that status.
- `InTx` writes all changes or no changes. A missing key returns `sdk.ErrNotFound`.
- The handler gets a context. The kernel cancels the context when the timeout ends. Give the context to all calls that can wait.

### Step 2: Run it

1. Start the kernel and the features process:

   ```sh
   kernelctl dev
   ```

2. In a second terminal, call the operation two times:

   ```sh
   curl -XPOST localhost:8080/v1/counter/hit -d '{"name":"home"}'
   curl -XPOST localhost:8080/v1/counter/hit -d '{"name":"home"}'
   ```

   Result: the first call returns `{"n":1}`. The second call returns `{"n":2}`.

3. Switch the feature off:

   ```sh
   KERNEL_ADMIN_TOKEN=change-me-please-0123 kernelctl features off counter
   ```

   Result: the next call returns 503 `feature_disabled`.

This kernel has no sign-in config, so all callers are anonymous. That is correct for a `Public` operation. Guide 2 adds sign-in.

### Step 3: Test it

You can test the feature without a database. The test uses a kernel in memory.

1. Replace the contents of `features/counter/counter_test.go` with this code:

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

2. The test makes a real kernel, so the project needs the `kernel` module. Get it, then run the tests:

   ```sh
   go get github.com/gopcorn/kernel/kernel@latest
   go test -race ./...
   ```

   Only the test imports the `kernel` module. The features process does not.

The data stays in memory until you give the kernel a storage. Guide 3 shows how.

---

## Guide 2: two features that call each other

In this guide, `orders` charges a `wallet` before it accepts an order. The orders feature does not import the code of the wallet. The two features share a small interface, and the kernel connects them. Then you add sign-in, so that each request comes from a known user.

```
POST /v1/orders/place  ->  kernel  ->  orders  --wallet.Debit-->  kernel  ->  wallet
```

**Before you start:**

- Install `kernelctl` v0.1.1 or later. This guide uses scopes and the sign-in config. See the [Quick start](#quick-start).
- Make a project. This guide uses the module name `github.com/acme/shop`.
- Make sure that `openssl` and `shasum` are available. On Linux, you can use `sha256sum` in place of `shasum -a 256`.

### Step 1: Make the two features

1. Make the features and add them to `cmd/features/main.go`:

   ```sh
   kernelctl new feature wallet
   kernelctl new feature orders
   ```

2. Remove the example test of the orders feature. The test is for an operation that you replace:

   ```sh
   rm features/orders/orders_test.go
   ```

### Step 2: Write the contract

The contract is a small interface. Callers use the contract. They never use the wallet code directly.

Make the file `api/wallet.go`:

```go
// Package api is the contract between the wallet and its callers.
package api

import "context"

// Wallet is the service that the wallet feature provides.
type Wallet interface {
	// Debit takes amount from the balance of the user.
	// It fails if the balance is too low.
	Debit(ctx context.Context, userID string, amount int64) error
	// Balance returns the balance of the user.
	Balance(ctx context.Context, userID string) (int64, error)
}
```

> **NOTE:** In a large project, put the contract in its own Go module. Then callers depend on the contract only.

### Step 3: Write the wallet

The wallet does two things:

- It provides the `api.Wallet` service to other features (`Provide`).
- It has two HTTP operations (`Init`). Staff use `credit` to add money. A user uses `balance` to read their balance.

Replace the contents of `features/wallet/wallet.go` with this code:

```go
// Package wallet keeps one balance for each user.
package wallet

import (
	"context"
	"errors"

	"github.com/acme/shop/api"
	"github.com/gopcorn/kernel/sdk"
)

type Feature struct{}

func (Feature) Name() string { return "wallet" }

// Provide publishes the api.Wallet service.
// The kernel calls Provide on all features before it calls Init.
func (Feature) Provide(h sdk.Host) error {
	sdk.Provide[api.Wallet](h, store{h}, func(get func() api.Wallet, gate sdk.Gate) api.Wallet {
		return guarded{get: get, gate: gate}
	})
	return nil
}

type creditReq struct {
	User   string `json:"user"`
	Amount int64  `json:"amount"`
}

type balanceResp struct {
	Amount int64 `json:"amount"`
}

// Init declares the operations that clients call over HTTP.
func (Feature) Init(h sdk.Host) error {
	w := store{h}

	// credit adds money to the wallet of a user.
	// Only an operator with the scope wallet:credit can call it.
	h.Handle(sdk.Op{
		Name:     "credit",
		Access:   sdk.Admin,
		Requires: []string{"wallet:credit"},
		Handle: sdk.JSON(func(ctx context.Context, r sdk.Request, in creditReq) (balanceResp, error) {
			if in.User == "" || in.Amount <= 0 {
				return balanceResp{}, sdk.Err(400, "bad_request", "user and a positive amount are required")
			}
			n, err := w.credit(ctx, in.User, in.Amount)
			return balanceResp{Amount: n}, err
		}),
	})

	// balance returns the balance of the user who calls it.
	h.Handle(sdk.Op{
		Name:   "balance",
		Access: sdk.User,
		Handle: sdk.JSON(func(ctx context.Context, r sdk.Request, _ struct{}) (balanceResp, error) {
			n, err := w.Balance(ctx, r.Caller.Subject)
			return balanceResp{Amount: n}, err
		}),
	})
	return nil
}

// store keeps the balances in the store of the wallet feature.
type store struct{ h sdk.Host }

type stored struct {
	Amount int64 `json:"amount"`
}

func (s store) Balance(ctx context.Context, userID string) (int64, error) {
	b, err := sdk.GetJSON[stored](ctx, s.h.Store(), "bal:"+userID)
	if errors.Is(err, sdk.ErrNotFound) {
		return 0, nil
	}
	return b.Amount, err
}

func (s store) Debit(ctx context.Context, userID string, amount int64) error {
	return s.h.Store().InTx(ctx, func(tx sdk.Tx) error {
		b, err := sdk.GetJSON[stored](ctx, tx, "bal:"+userID)
		if err != nil && !errors.Is(err, sdk.ErrNotFound) {
			return err
		}
		if b.Amount < amount {
			return sdk.Err(409, "insufficient_funds", "the balance is too low")
		}
		b.Amount -= amount
		return sdk.PutJSON(ctx, tx, "bal:"+userID, b)
	})
}

func (s store) credit(ctx context.Context, userID string, amount int64) (int64, error) {
	var out int64
	err := s.h.Store().InTx(ctx, func(tx sdk.Tx) error {
		b, err := sdk.GetJSON[stored](ctx, tx, "bal:"+userID)
		if err != nil && !errors.Is(err, sdk.ErrNotFound) {
			return err
		}
		b.Amount += amount
		out = b.Amount
		return sdk.PutJSON(ctx, tx, "bal:"+userID, b)
	})
	return out, err
}

// guarded checks the on/off switch of the wallet before each call.
// If the wallet is switched off, the call fails with a clear error.
type guarded struct {
	get  func() api.Wallet
	gate sdk.Gate
}

func (g guarded) Balance(ctx context.Context, userID string) (int64, error) {
	if err := g.gate(); err != nil {
		return 0, err
	}
	return g.get().Balance(ctx, userID)
}

func (g guarded) Debit(ctx context.Context, userID string, amount int64) error {
	if err := g.gate(); err != nil {
		return err
	}
	return g.get().Debit(ctx, userID, amount)
}
```

### Step 4: Write the orders feature

The orders feature gets the wallet service in `Init`. Each call to the service checks the on/off switch of the wallet.

Replace the contents of `features/orders/orders.go` with this code:

```go
// Package orders takes orders. It charges the wallet before it accepts one.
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
	// Require gets the wallet service. If no feature provides it,
	// the kernel does not start.
	wallet := sdk.Require[api.Wallet](h)

	h.Handle(sdk.Op{
		Name:   "place",
		Access: sdk.User,
		Handle: sdk.JSON(func(ctx context.Context, r sdk.Request, in placeReq) (placeResp, error) {
			if in.Item == "" || in.Price <= 0 {
				return placeResp{}, sdk.Err(400, "bad_request", "item and a positive price are required")
			}
			// Charge the user who signed in.
			if err := wallet.Debit(ctx, r.Caller.Subject, in.Price); err != nil {
				return placeResp{}, err
			}
			return placeResp{OK: true}, nil
		}),
	})
	return nil
}
```

`r.Caller.Subject` is the user who signed in. The kernel sets it from the sign-in config that you make in Step 6.

The kernel does these checks for you:

- If `orders` requires a wallet and no feature provides one, `Start` fails. You find the problem when the server starts, not on the first order.
- If two features require each other, `Start` fails.
- If you switch the wallet off, `place` returns the error from the gate. If you switch orders off, the wallet is not affected.
- An error from the wallet, for example `409 insufficient_funds`, goes back to the caller of `place` with its status.

### Step 5: Test the two features together

1. Replace the contents of `features/wallet/wallet_test.go` with this code. The test sets the caller directly, so it needs no sign-in config:

   ```go
   package wallet_test

   import (
   	"context"
   	"testing"
   	"time"

   	"github.com/acme/shop/features/orders"
   	"github.com/acme/shop/features/wallet"
   	"github.com/gopcorn/kernel/kernel"
   	"github.com/gopcorn/kernel/sdk"
   )

   func TestOrderCharges(t *testing.T) {
   	k := kernel.New(kernel.WithTimeout(time.Second))
   	for _, f := range []sdk.Feature{wallet.Feature{}, orders.Feature{}} {
   		if err := k.Use(f); err != nil {
   			t.Fatal(err)
   		}
   	}
   	if err := k.Start(); err != nil {
   		t.Fatal(err)
   	}
   	call := func(feature, op, body string, c sdk.Caller) int {
   		r := k.Dispatch(context.Background(), sdk.Request{Feature: feature, Op: op, Body: []byte(body), Caller: c})
   		return r.Status
   	}
   	alice := sdk.Caller{Kind: sdk.EndUser, Subject: "alice"}
   	staff := sdk.Caller{Kind: sdk.Operator, Subject: "staff-1", Scopes: sdk.Scopes("wallet:credit")}

   	if got := call("orders", "place", `{"item":"book","price":5}`, alice); got != 409 {
   		t.Fatalf("an empty wallet must refuse the order: got %d", got)
   	}
   	if got := call("wallet", "credit", `{"user":"alice","amount":20}`, staff); got != 200 {
   		t.Fatalf("staff credit: got %d", got)
   	}
   	if got := call("orders", "place", `{"item":"book","price":5}`, alice); got != 200 {
   		t.Fatalf("order after credit: got %d", got)
   	}
   	if got := call("wallet", "credit", `{"user":"alice","amount":20}`, alice); got != 403 {
   		t.Fatalf("a user must not credit: got %d", got)
   	}
   }
   ```

2. Update the module file and run the tests:

   ```sh
   go mod tidy
   go test -race ./...
   ```

   Result: all tests pass.

### Step 6: Set up sign-in

Without sign-in, all callers are anonymous. Then `place`, `credit` and `balance` answer 401. In this step, you give two API keys to two callers:

| Caller | Kind | Scopes | Can call |
| --- | --- | --- | --- |
| `alice` | End user | none | `orders.place`, `wallet.balance` |
| `staff-1` | Operator | `wallet:credit` | `wallet.credit` and the operations above |

The kernel keeps only a SHA-256 hash of each key. The keys stay with the callers.

1. Make two random keys. Keep this terminal open, because the next steps use these variables:

   ```sh
   ALICE_KEY=$(openssl rand -hex 24)
   STAFF_KEY=$(openssl rand -hex 24)
   ```

2. Write the keys file, `api-keys.yaml`. The file contains the hashes, not the keys:

   ```sh
   hash() { printf %s "$1" | shasum -a 256 | cut -d' ' -f1; }
   cat > api-keys.yaml <<EOF
   keys:
     - name: alice
       sha256: $(hash "$ALICE_KEY")
       subject: alice
     - name: staff
       sha256: $(hash "$STAFF_KEY")
       subject: staff-1
       operator: true
       scopes: [wallet:credit]
   EOF
   ```

3. Write the sign-in config, `auth.yaml`:

   ```yaml
   providers:
     - name: keys
       api_key:
         keys_file: api-keys.yaml
   ```

4. Check the config:

   ```sh
   kernelctl auth check auth.yaml
   ```

   Result: the command shows `auth.yaml is valid: 1 provider(s)`.

> **WARNING:** Do not commit the keys. Commit `api-keys.yaml` only if your repository is private. The file contains hashes only, but it shows the names and permissions of the callers.

### Step 7: Run it and call it

1. Start the kernel with the sign-in config. Stop `kernelctl dev` first if it runs:

   ```sh
   KERNEL_AUTH_CONFIG=$PWD/auth.yaml kernelctl dev
   ```

   Result: the log shows `sign-in providers: [keys]`.

2. In the terminal that has the keys, call the operations. Each comment shows the answer:

   ```sh
   # No key: the caller is anonymous.
   curl -XPOST localhost:8080/v1/orders/place -d '{"item":"book","price":5}'
   # 401 {"error":{"code":"unauthorized","message":"sign in first"}}

   # Alice orders, but her wallet is empty.
   curl -XPOST localhost:8080/v1/orders/place -H "X-Api-Key: $ALICE_KEY" -d '{"item":"book","price":5}'
   # 409 {"error":{"code":"insufficient_funds","message":"the balance is too low"}}

   # Staff add 20 to the wallet of Alice.
   curl -XPOST localhost:8080/v1/wallet/credit -H "X-Api-Key: $STAFF_KEY" -d '{"user":"alice","amount":20}'
   # 200 {"amount":20}

   # Alice orders again, then reads her balance.
   curl -XPOST localhost:8080/v1/orders/place -H "X-Api-Key: $ALICE_KEY" -d '{"item":"book","price":5}'
   # 200 {"ok":true}
   curl -XPOST localhost:8080/v1/wallet/balance -H "X-Api-Key: $ALICE_KEY"
   # 200 {"amount":15}

   # Alice tries to add money. She is not an operator.
   curl -XPOST localhost:8080/v1/wallet/credit -H "X-Api-Key: $ALICE_KEY" -d '{"user":"alice","amount":100}'
   # 403 {"error":{"code":"forbidden","message":"you may not call this operation"}}
   ```

3. Change the keys without a restart. Edit `api-keys.yaml`, then send `SIGHUP` to the kernel process. If the new file has an error, the server keeps the old keys and logs the error.

> **NOTE:** API keys are good for this guide and for machine clients. For people who sign in through a login page, use a `jwt` provider with your identity provider. See [Sign-in](#sign-in).

The two features run in one features process, so typed calls work between them. If you put a feature in another process, call it with `sdk.CallJSON` or `h.Call`. Guide 3 shows how.

---

## Guide 3: a project with interconnected features and services

In this guide, three features talk to each other only through the kernel. They use Postgres, Redis and Kafka, but they do not import any of them.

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

The features process has no database passwords and no broker addresses. It asks the kernel to store, cache and publish. The kernel has the credentials. The kernel gives each feature its own scope: its own schema or database, and its own cache key prefix.

| Feature | What it does | What it uses |
| --- | --- | --- |
| `wallet` | Keeps the balances. `credit` is for staff. `debit` is `Internal`, so only other features can call it. | Store |
| `orders` | Takes an order. It charges the wallet, saves the order, puts the latest order of the user in the cache and publishes `order.placed`. | Store, cache (Redis), bus (Kafka), a call to `wallet` |
| `notifier` | Reacts to `order.placed`. No client calls it. | Bus, store |

**Before you start:** do Guide 2. This guide uses the sign-in files from Guide 2, Step 6.

### Step 1: Write the features

1. Make the notifier, and remove the tests that the earlier steps made. The new wallet replaces the wallet of Guide 2, so its old test does not apply:

   ```sh
   kernelctl new feature notifier
   rm features/notifier/notifier_test.go features/wallet/wallet_test.go
   ```

2. Replace the contents of the three feature files with the code below. The imports use the path `github.com/acme/shop/features/...`.

The wallet:

```go
// Package wallet keeps balances. Its debit operation is Internal: only other
// features can call it. An outside caller cannot.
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
		Access: sdk.Admin, // staff add money to a wallet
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

The orders feature calls the wallet with `sdk.CallJSON`. The call goes back through the kernel, so flags, timeouts, limits and the circuit breaker apply to it. The key `"debit:"+in.ID` goes to the wallet as the idempotency key of the call.

> **NOTE:** This wallet does not use the idempotency key. A real wallet must store the key with the debit and ignore repeats.

```go
// Package orders takes an order. It charges the wallet, saves the order,
// keeps it in the cache and publishes it on the bus.
package orders

import (
	"context"
	"encoding/json"
	"time"

	"github.com/acme/shop/features/wallet"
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
	h.Keys(sdk.KeySpace{Name: "recent", TTL: 10 * time.Minute}) // in Redis when the kernel has REDIS_URL

	h.Handle(sdk.Op{
		Name:   "place",
		Access: sdk.User,
		Handle: sdk.JSON(func(ctx context.Context, r sdk.Request, in PlaceReq) (Order, error) {
			if in.ID == "" || in.Price <= 0 {
				return Order{}, sdk.Err(400, "bad_request", "id and a positive price are required")
			}
			// A call to another feature, through the kernel. Flags, timeouts,
			// limits and the circuit breaker apply to it.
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

	"github.com/acme/shop/features/orders"
	"github.com/gopcorn/kernel/sdk"
)

type Feature struct{}

func (Feature) Name() string { return "notifier" }

func (Feature) Init(h sdk.Host) error {
	// Delivery is at least once. The order ID makes a second run do nothing.
	h.Bus().Subscribe("order.placed", func(ctx context.Context, e sdk.Event) error {
		var o orders.Order
		if err := json.Unmarshal(e.Payload, &o); err != nil {
			return nil // a bad event can never succeed, so do not retry it
		}
		return h.Store().Put(ctx, "sent:"+o.ID, []byte(o.User))
	})
	return nil
}
```

### Step 2: The features process

`kernelctl new feature` adds each feature to `cmd/features/main.go`. The file looks like this:

```go
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/acme/shop/features/notifier"
	"github.com/acme/shop/features/orders"
	"github.com/acme/shop/features/wallet"
	"github.com/gopcorn/kernel/client"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := client.Run(ctx, client.Config{
		KernelSocket: os.Getenv("KERNEL_SOCKET"),
		OwnSocket:    os.Getenv("FEATURES_SOCKET"),
	},
		wallet.Feature{},
		orders.Feature{},
		notifier.Feature{},
	)
	if err != nil {
		log.Fatal(err)
	}
}
```

### Step 3: Run the kernel with your services

The ready-made kernel reads all of its settings from the environment. Postgres is the default for production. With Postgres, events go through the outbox. See [section 6](#6-storage-cache-and-events).

1. Start the services. To start them on your computer, run `make dev-up` in a checkout of the kernel repository. The command shows the variables to export. Or use your own services.

2. Copy `auth.yaml` and `api-keys.yaml` from Guide 2 into the project directory.

3. Put the settings in `kernel.env`. These values are for the services of `make dev-up PROFILES=kafka`. For your own services, use your own values:

   ```sh
   DATABASE_URL=postgres://postgres:dev@127.0.0.1:5432/postgres?sslmode=disable   # store, migrations, outbox
   VALKEY_URL=valkey://127.0.0.1:6379                                              # cache (or REDIS_URL)
   KAFKA_BROKERS=127.0.0.1:9092                                                    # events (or RABBITMQ_URL, NATS_URL)
   KERNEL_AUTH_CONFIG=auth.yaml                                                    # sign-in from Guide 2
   ```

4. Start the kernel and the features process:

   ```sh
   kernelctl dev
   ```

   Result: `GET /readyz` answers 200 after the three features connect. The kernel waits for all features of the features process. It needs no count.

In production, you start the two programs yourself. Start the kernel first:

```sh
./kernel -addr :8080 -socket /run/kernel/kernel.sock &
KERNEL_SOCKET=/run/kernel/kernel.sock FEATURES_SOCKET=/run/kernel/features.sock ./features
```

> **NOTE:** If the kernel restarts, the features process joins it again by itself, in a few seconds. You do not restart it.

### Step 4: Use it

Use the keys from Guide 2. The staff key is an operator, so it can call `wallet.credit`, which needs `Admin`.

```sh
# Staff add money to the wallet of Alice.
curl -XPOST localhost:8080/v1/wallet/credit -H "X-Api-Key: $STAFF_KEY" -d '{"user":"alice","amount":20}'

# Alice orders. The kernel charges her wallet, stores the order, caches it and publishes the event.
curl -XPOST localhost:8080/v1/orders/place -H "X-Api-Key: $ALICE_KEY" \
     -d '{"id":"o1","item":"book","price":5}'
curl -XPOST localhost:8080/v1/orders/recent -H "X-Api-Key: $ALICE_KEY"

# An outside caller cannot call an Internal operation.
curl -XPOST localhost:8080/v1/wallet/debit -H "X-Api-Key: $ALICE_KEY" -d '{}'    # 404 unknown_op
```

An order with too little money returns `409 insufficient_funds` from the wallet.

### What the kernel guarantees

| Situation | What happens |
| --- | --- |
| The wallet is switched off | `place` fails with `503 feature_disabled` from the wallet. Nothing is saved. |
| The wallet fails again and again | Its circuit opens (`503 circuit_open`), so orders stops its wait for the wallet. The circuit closes after the cooldown. |
| Kafka is down when an order arrives | The event waits in the Postgres outbox. It goes out when Kafka is available again. Without Postgres the kernel does not start with a broker, unless you set `KERNEL_EVENTS=at-most-once`. |
| `notifier` gets the same event two times | Delivery is at least once. Its handler writes a key from the order ID, so a second run changes nothing. |
| `notifier` fails on an event again and again | The kernel tries the event again, with a longer pause each time. Then it moves the event to `order.placed.dlq`. |
| A client sends too many `place` calls | Set `KERNEL_RATE_LIMIT_OPS=orders.place=5:10`. Callers above that limit get `429 rate_limited`. |

### Limits of a features process

- Features in different processes call each other with `sdk.CallJSON` or `h.Call`. Typed calls (`sdk.Provide` and `sdk.Require`) work between features in the same features process.
- SQL (`tx.(sdk.SQL)` inside `InTx`) runs on the kernel, on the connection of the transaction. One query returns 10,000 rows or fewer. Use `LIMIT` for more.
- To call a third-party API, for example a payment provider, use your own HTTP client in the feature. Use the `ctx` of the handler for the timeout. Only the store, cache and bus go through the kernel.

### Watch and control it

```sh
export KERNEL_ADMIN_TOKEN=change-me-please-0123
kernelctl features                           # state of wallet, orders and notifier
kernelctl features percent orders 10         # give orders to 10% of users
kernelctl features tenant orders acme off    # switch orders off for one tenant
curl -H "Authorization: Bearer $KERNEL_ADMIN_TOKEN" localhost:8080/metrics   # Prometheus
curl localhost:8080/readyz                   # 200 after the features connect
```

Next:

- [Section 8](#8-run-features-in-a-separate-process) tells more about the socket.
- [Section 6](#6-storage-cache-and-events) tells about Postgres migrations and the brokers.
- [Operations](#operations-limits-breakers-health-metrics-traces-and-audit) tells about limits, metrics and tracing.

---

## Reference

The sections that follow tell about each part in detail.

## 1. Concepts

| Term | Meaning |
| --- | --- |
| Feature | A Go value with `Name()` and `Init(h sdk.Host)`. It declares operations in `Init`. |
| Operation (`sdk.Op`) | One thing that a caller can call. It has a name, an access level and a handler. |
| Host (`sdk.Host`) | All that a feature can use: the store, cache, bus, logger and calls to other features. A feature cannot get to anything that is not on this list. |
| Access | `Public` (all callers), `User` (a signed-in user or an operator), `Admin` (an operator only), `Internal` (other features only). |
| Caller | Who calls: `Anonymous`, `EndUser`, `Operator` or `FromFeature`, with the subject, tenant and scopes. Sign-in sets the caller. |
| Scope | A named permission, for example `payments:refund`. A caller holds a set of scopes (`Caller.Scopes`). An operation can require some (`Op.Requires`). |
| Guard | A check on the request itself, for example a webhook signature. A guard can only refuse a request. |

Request bodies and response bodies are **opaque bytes**. The kernel does not read them. Each feature validates its own input.

### What happens on every call

`Dispatch` does these checks in a fixed order. The first check that fails gives the answer.

| # | Check | Status |
| --- | --- | --- |
| 1 | The feature exists | 404 `unknown_feature` |
| 2 | The operation exists. An `Internal` operation that an outside caller calls also gives 404. | 404 `unknown_op` |
| 3 | The feature is switched on | 503 `feature_disabled` |
| 4 | The access level lets the caller in. The policy file can raise the level. | 401 `unauthorized` / 403 `forbidden` |
| 4b | The caller holds each scope in `Requires` and in the policy file. Not checked for calls between features. | 403 `missing_scope` |
| 5 | The body is within the size limit | 413 `too_large` |
| 5b | The guards of the operation pass. Not checked for calls between features. | 401 `guard_failed` |
| 6 | The circuit of the feature is closed (only when circuit breakers are on) | 503 `circuit_open` |
| 7 | The handler runs with a timeout and panic recovery | 504 `timeout`, 500 `internal`, or the status of the handler |

Before step 1, for HTTP calls only, the rate limiter can answer 429 `rate_limited` (when it is on).

If a handler returns status `0`, the kernel sends `200`. If an operation has no `Access`, the kernel refuses all calls to it.

---

## 2. Modules and installation

This repository has several Go modules. Each module has its own versions and releases:

| Module | Import path | You use it to |
| --- | --- | --- |
| `sdk` | `github.com/gopcorn/kernel/sdk` | Write features. **Features import only this module.** |
| `kernel` | `github.com/gopcorn/kernel/kernel` | Make a kernel in your own `main`. The package `kernel/auth` reads sign-in configs. |
| `adapters` | `github.com/gopcorn/kernel/adapters` | Connect to storage, a cache and brokers: Postgres, MariaDB, SQLite, MongoDB, Redis/Valkey, RabbitMQ, Kafka, NATS, Redis Streams, and OpenTelemetry tracing. |
| `cmd/kernelctl` | `github.com/gopcorn/kernel/cmd/kernelctl` | Make projects and features, check sign-in configs, and control a running kernel. |
| `client` | `github.com/gopcorn/kernel/client` | Run features in a separate process over a Unix socket. |
| `conformance` | `github.com/gopcorn/kernel/conformance` | Test a kernel build. All builds must pass this suite. |
| `conformance/testfeatures` | `github.com/gopcorn/kernel/conformance/testfeatures` | Small features for tests. |

Install the modules that you need at a released version:

```sh
go get github.com/gopcorn/kernel/sdk@latest        # in a feature repository
go get github.com/gopcorn/kernel/kernel@latest     # in the repository that builds the kernel
go get github.com/gopcorn/kernel/adapters@latest   # for Postgres, Redis, brokers and the other adapters
```

Current releases: `sdk` v0.1.4, `kernel` v0.1.3, `adapters` v0.1.2, `conformance` v0.1.2, `client` v0.1.4, `proto` v0.1.2 and `kernelctl` v0.1.2. To find newer releases, use `git tag`.

> **NOTE:** Scopes, guards, the sign-in config (`kernel/auth`) and the policy file need `sdk` v0.1.3, `kernel` v0.1.2, `client` v0.1.3 and `kernelctl` v0.1.1, or later. The dashboard and `GET /admin/whoami` need `kernel` v0.1.3 or later. An `sdk.Err` from `Validate` keeps its status from `sdk` v0.1.4. Versions of features in a separate process show from `client` v0.1.4. `kernelctl` v0.1.2 makes files that are `gofmt`-clean. SQL, typed calls and traces in a features process, the default project layout and `kernelctl dev` need `sdk` v0.1.5, `proto` v0.1.3, `kernel` v0.1.4, `client` v0.1.5, `adapters` v0.1.3 and `kernelctl` v0.1.3, or later. `go install` of the ready-made kernel gets them from `cmd/kernel`.

> **NOTE:** You cannot install `client` v0.1.1, because it requires an `sdk` version that was not published. Use v0.1.2 or later. Before version 1.0, a minor release can change the API.

Rules:

- `sdk` imports no other module from this repository. `kernel` imports only `sdk`. To check this, run `make isolation MODPATH=github.com/gopcorn/kernel`.
- Your feature module imports `sdk`. For typed calls, it also imports the small `api` module of the other feature. It never imports the `kernel` module.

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
		Request:  sayReq{},  // for the catalog only
		Response: sayResp{}, // for the catalog only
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

Rules:

- `Name()` must be unique and not empty.
- The kernel calls `Init` one time, at startup. Call `h.Handle` for each operation in `Init`.
- Always set `Access`. If you do not set it, all callers get 403.
- `Requires` is optional. It lists scopes that the caller must also hold. See [Scopes](#scopes).
- `sdk.JSON` changes a typed function into a `Handler`. It decodes the body into your request type, calls your function and encodes the response.
- If the request type has a `Validate() error` method, `sdk.JSON` calls it before your function. A plain error, for example `errors.New("name is required")`, gives 422 `invalid_request` with the text of the error as the message. An `sdk.Err` from `Validate` keeps its own status, code and message (`sdk` v0.1.4 or later; older versions make it 422 too).
- To return an error with a status, return `sdk.Err(status, code, msg)`. For full control, write a `Handler` that returns `sdk.Response{Status: ..., Body: ...}`. `sdk.Fail(status, code, msg)` makes an error response.
- `sdk.Request` gives you `Feature`, `Op`, `Key`, `Body`, `Caller` and `Headers`. `Key` is the idempotency key from the `Idempotency-Key` header. `Headers` holds only the headers that the operation lists. See [Guards](#guards-webhooks-and-callbacks).
- Your handler gets a context. The kernel cancels it when the timeout ends. Give it to all calls that can block, because Go cannot stop a function from outside.

### Scopes

`Access` tells which kind of caller can use an operation. `Requires` adds a second rule: the caller must hold named permissions, called scopes.

```go
h.Handle(sdk.Op{
	Name:     "refund",
	Access:   sdk.User,                      // signed in...
	Requires: []string{"payments:refund"},   // ...and holds this scope
	Handle:   refund,
})
```

- The caller must hold **all** of the scopes in the list. If one is missing, the answer is 403 `missing_scope`. The answer names the scope.
- The sign-in sets `Caller.Scopes`. With a sign-in config, the scopes come from one of these:
  - the `scope` claim of a JWT (a string with spaces, or a list)
  - the entry of an API key in the keys file
  - the scopes header of a gateway
- Operators are not exempt. An operator needs the scope too.
- The kernel does not check scopes for a call from another feature (`FromFeature`). It does not check `Access` for those calls either. The feature that calls already checked its own caller.
- You can use `Requires` only with `sdk.User` or `sdk.Admin`. On `Public` or `Internal`, the kernel does not start. A scope name that is not valid also stops the start.
- Use the name format `feature:action`, for example `payments:refund`. A name has 1 to 128 characters. It can contain letters, digits and `_ . : - /`.
- `Caller.Scopes` is an `sdk.ScopeSet`. Make one with `sdk.Scopes("a:b", "c:d")` or `sdk.ParseScopes("a:b c:d")`. To make your own rule in a handler, use `Has`, `HasAll` or `Missing`.
- The catalog, `kernelctl ops` and the admin page show the scopes of each operation.

### Guards: webhooks and callbacks

Some requests do not come from a signed-in caller. For example: a callback from a payment provider, or a signed webhook. A guard checks such a request before the handler runs.

```go
h.Handle(sdk.Op{
	Name:    "event",
	Access:  sdk.Public,
	Headers: []string{"X-Event-Type"}, // the only header that the handler sees
	Guards: []sdk.Guard{sdk.HMACSHA256("X-Signature", "WEBHOOK_SECRET", sdk.HMACOptions{
		Prefix:          "sha256=",
		TimestampHeader: "X-Timestamp", // signed "<timestamp>.<body>"; older than 5 minutes is refused
	})},
	Handle: onEvent,
})
```

How guards work:

- **A guard can only refuse.** All guards in `Guards` must pass. If one fails, the answer is 401 `guard_failed`. The answer does not tell which check failed. The kernel logs the reason at debug level.
- **A guard does not sign a caller in.** On a `User` operation, the kernel checks `Access` and `Requires` first.
- **Order.** Guards run after the checks for access, scopes and body size. Thus a guard never reads a body that is too large. Guards do not run for calls between features. You cannot put guards on an `Internal` operation.
- **Headers.** A handler sees only the headers that its operation lists in `Headers`. It reads them with `r.Headers.Get(name)`. An operation can list 16 headers or fewer.
- **Headers that you cannot read.** These rules stop the kernel at startup if an operation breaks them:
  - You cannot list `Authorization`, `Cookie` or `Proxy-Authorization`, because they contain sign-in credentials.
  - You cannot list a header that the sign-in config uses, for example the `api_key` header or the `trusted_header` headers.
  - You cannot list the header of a `StaticKey` guard, because its value is the secret. A `Custom` guard cannot read it either.
- **What each guard sees.** A built-in guard sees only the headers that it reads. A `Custom` guard sees the headers that it lists and the headers of the operation. No guard sees the headers of another guard.

Built-in guards:

| Guard | What it checks |
| --- | --- |
| `sdk.HMACSHA256(header, secret, opts)` | A signature of the body, hex (default) or base64. It can remove a `Prefix`. With a timestamp header, it refuses old requests, so a copied request cannot be sent again later. The `Window` must be 1 second or more. |
| `sdk.StaticKey(header, secret)` | A shared key, compared in constant time. If the sender can sign, use a signature instead. |
| `sdk.AllowIPs(cidrs...)` | The connection comes from one of the networks. It uses the address of the connection, never `X-Forwarded-For`. |
| `sdk.Custom(headers, func)` | Your own check. It sees the headers that it lists. |

Secrets:

- `sdk.Secret("WEBHOOK_SECRET")` is the name of an environment variable. The process that runs the guard reads it.
- The secret must have 16 characters or more. If the variable is missing, the kernel does not start.
- To change a secret without downtime, put the new value in `WEBHOOK_SECRET`. Put the old value in `WEBHOOK_SECRET_PREVIOUS`. The guard accepts both values until you remove the old one.

Other points:

- **Features in a separate process.** Built-in guards go to the kernel as data and run there. The secret is in the environment of the kernel, so the features process does not need it. A `Custom` guard runs in the features process, before the handler. The kernel sends to the features process only the headers of the operation and of its `Custom` guards. Headers that only a built-in guard reads stay in the kernel.
- **Tests.** `sdktest.Host.RunGuards(ctx, op, sdk.GuardRequest{...})` runs the guards of an operation as the kernel does.
- `kernelctl ops`, the catalog and the admin page show the guards of each operation. They never show the secrets.

**M-Pesa callbacks.** The Safaricom Daraja API does not sign its callbacks (STK push results and C2B confirmations). Thus there is no signature to check. Do these two things:

1. Accept callbacks only from the IP addresses that Safaricom publishes.
2. Before you give value to the customer, confirm the payment with the Daraja query API. Use the callback only as a signal.

```go
// MPESA_CALLBACK_CIDRS holds the current callback ranges of Safaricom, with
// commas between them. Get them from the Daraja documentation. Keep them out
// of the code, because the list changes.
cidrs := strings.Split(os.Getenv("MPESA_CALLBACK_CIDRS"), ",")

h.Handle(sdk.Op{
	Name:   "stk_callback",
	Access: sdk.Public,
	Guards: []sdk.Guard{sdk.AllowIPs(cidrs...)},
	Handle: onSTKCallback, // record it, then confirm it with the STK query API before you credit
})
```

> **CAUTION:** Behind a load balancer, the address of the connection is the address of the load balancer. Then `AllowIPs` refuses Safaricom. In that case, put the allow-list in the load balancer. Always confirm the payment before you credit the customer.

### Register a feature

In the default layout, you list the features in `client.Run` in `cmd/features/main.go`. `kernelctl new feature` does it for you. In an embedded kernel, you can load features in two ways:

- In the `main` of the kernel, call `k.Use(feature)` for each feature.
- Or let each package register itself. Then the kernel loads all linked features at once.

To register a feature, add this code to its package:

```go
func init() { sdk.Register(Feature{}) }
```

`k.Start()` loads all features that `sdk.Register` received, in name order. To link the package, add a blank import in your `main`:

```go
import _ "github.com/you/hello"
```

`sdk.Register` panics if the name is empty or if two features have the same name.

---

## 4. Run the kernel

The default is the ready-made `kernel` binary and a separate features process. See [section 8](#8-run-features-in-a-separate-process) and [The ready-made binary](#the-ready-made-binary). This section is for the **embedded kernel**: you write your own `main`, and your features run in it. This example reads the sign-in config from `KERNEL_AUTH_CONFIG`:

```go
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/kernel/auth"

	_ "github.com/you/hello" // this package calls sdk.Register
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Sign-in comes from a config file. See "Sign-in" below.
	cfg, err := auth.LoadFile(os.Getenv("KERNEL_AUTH_CONFIG"))
	if err != nil {
		log.Fatal(err)
	}
	signIn, err := auth.New(cfg)
	if err != nil {
		log.Fatal(err)
	}
	signIn.Start(ctx) // gets the JWKS keys, then keeps them up to date

	k := kernel.New(
		kernel.WithAdminToken(os.Getenv("KERNEL_ADMIN_TOKEN")),
		kernel.WithAuthenticate(signIn.Authenticate),
		kernel.WithMetrics(signIn),
		kernel.WithProtectedHeaders(signIn.CredentialHeaders()...), // no feature can read a key
		kernel.WithTimeout(5*time.Second),
		kernel.WithMaxBody(1<<20),
		kernel.WithMaxInFlight(500),
	)
	if err := k.Start(); err != nil { // loads the features from sdk.Register
		log.Fatal(err)
	}
	srv := k.Server(":8080")
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()

	<-ctx.Done()
	k.Drain() // /readyz now answers 503
	shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdown)
}
```

Notes:

- `k.Use(f)` loads one feature. Call it before `Start`. After `Start`, the kernel is sealed and `Use` returns an error.
- `k.Handler()` returns an `http.Handler`. Use it to put the kernel inside your own server, in place of `k.Server`.
- Without `WithAdminToken`, the admin API refuses all callers.
- Without `WithAuthenticate`, all callers are anonymous.
- You can also write your own `func(*http.Request) sdk.Caller` and give it to `WithAuthenticate`. Make sure that it returns `sdk.Caller{}` (anonymous) for a request that it cannot verify.

### Options

| Option | Default | Purpose |
| --- | --- | --- |
| `WithTimeout(d)` | 10s | The maximum time for one handler. |
| `WithMaxBody(n)` | 1 MiB | The largest request body, in bytes. |
| `WithLogger(l)` | `slog.Default()` | The logger. Each line has the request ID. |
| `WithFlagStore(s)` | in memory | Where the on/off switches are kept. To keep them after a restart, implement `kernel.FlagStore` (`Load`, `Save`). |
| `WithAdminToken(t)` | none | The bearer token for `/admin`. |
| `WithAuthenticate(f)` | anonymous | Finds the `Caller` for each HTTP request. |
| `WithPolicyFile(path)` | none | A policy file that makes operations stricter. See [Policy file](#policy-file). |
| `WithProtectedHeaders(h...)` | `Authorization`, `Cookie`, `Proxy-Authorization` | Headers that no operation can read. Give it `auth.Chain.CredentialHeaders()`, so that no feature can read an API key or a gateway identity. |
| `WithMaxInFlight(n)` | no limit | Above `n` HTTP requests at the same time, the kernel answers 503 immediately. |
| `WithStorage(s)` | in memory | The database. See [section 6](#6-storage-cache-and-events). |
| `WithBus(b)` | in memory | The event bus. |
| `WithCache(c)` | in memory | The cache. |
| `WithMetrics(s...)` | none | More sources for `GET /metrics`, for example an `auth.Chain`. |

### The ready-made binary

`cmd/kernel` is a ready-made `main`. It sets all of the options above from the environment.

1. Get it. Use one of these:

   - Install it with Go:

     ```sh
     go install github.com/gopcorn/kernel/cmd/kernel@latest
     ```

   - On Linux, download `kernel-linux-amd64` or `kernel-linux-arm64` from the newest `kernel/v...` release, and check it with `checksums.txt`.

   - In a checkout of this repository, build it:

     ```sh
     go build -ldflags "-X main.version=v0.1.0" -o kernel ./cmd/kernel
     ```

2. Run it:

   ```sh
   KERNEL_ADMIN_TOKEN=change-me-please-0123 \
   KERNEL_AUTH_CONFIG=auth.yaml \
   DATABASE_URL=postgres://user:pass@localhost:5432/db \
   REDIS_URL=redis://localhost:6379 \
   ./kernel -addr :8080
   ```

| Flag or variable | Meaning |
| --- | --- |
| `-addr` | The listen address. The default is `:8080`. |
| `-admin-addr`, `KERNEL_ADMIN_ADDR` | A separate address for the admin API, the dashboard and `/metrics`. With it, the main address serves the operations, `/healthz` and `/readyz` only. See [Secure the kernel](#secure-the-kernel). |
| `KERNEL_TLS_CERT`, `KERNEL_TLS_KEY` | A certificate and a key. The kernel then serves HTTPS on both addresses, with TLS 1.2 or later. `SIGHUP` loads renewed files. Set both or neither. |
| `KERNEL_TLS_CLIENT_CA` | A CA file. The admin address then asks for a client certificate from this CA. It needs TLS and `-admin-addr`. |
| `-socket` | The Unix socket for a separate features process. See [section 8](#8-run-features-in-a-separate-process). |
| `-expect`, `-wait` | How many features must connect on the socket, and how long to wait for them. The default for `-expect` is 0: the kernel waits for all features of the first features process. |
| `-version` | Shows the version, then stops. |
| `KERNEL_ADMIN_TOKEN` | The admin bearer token. |
| `KERNEL_AUTH_CONFIG` | The sign-in config file. See [Sign-in](#sign-in). Use this variable or the three older variables that follow. Do not use both. |
| `KERNEL_JWT_SECRET` | Older. Turns on HS256 JWT sign-in. The secret must have 32 bytes or more. A token must have `sub` and `exp`. `"role":"operator"` makes the caller an operator. Other tokens make an end user. `tenant` sets `Caller.Tenant`. `scope` (a string with spaces, or a list) sets `Caller.Scopes`. A token with another `alg`, a bad signature, or no `exp` or an old `exp` gives an anonymous caller. |
| `KERNEL_JWT_ISSUER` | Older. If set, the `iss` of the token must be the same. |
| `KERNEL_USER_TOKEN` | Older. One shared token that means "an end user". Use JWT or API keys instead. |
| `KERNEL_FLAGS_FILE` | Keeps the feature flags in this JSON file, so they stay after a restart. For one kernel process only. |
| `KERNEL_POLICY_FILE` | A policy file that makes operations stricter. See [Policy file](#policy-file). |
| `MARIADB_DSN` | Uses MariaDB or MySQL storage in place of Postgres, for example `user:pass@tcp(127.0.0.1:3306)/`. Set only one of `DATABASE_URL` and `MARIADB_DSN`. It has the same key-value store, a database for each feature, migrations and request transactions. The kernel makes one database user for each feature, and the SQL of a feature runs as that user, on the database of the feature only. The account needs `CREATE USER` and `GRANT OPTION`. SQL commits when the `InTx` call ends, and it is not in the same transaction as the key-value changes of that call. It has no durable outbox. |
| `KERNEL_MARIADB_SQL` | `isolated` (the default) or `shared`. With `shared`, the SQL of a feature runs with the kernel account, as in earlier versions, and features can read each other's tables. Use it only when the account cannot make users. |
| `REDIS_URL` / `VALKEY_URL` | The cache. The kernel accepts `redis://`, `rediss://`, `valkey://` and `valkeys://` URLs. Valkey uses the same adapter. Set only one. |
| `KERNEL_ADMIN_TOKENS_FILE` | A JSON file of admin tokens with scopes. See [Operations](#operations-limits-breakers-health-metrics-traces-and-audit). `KERNEL_ADMIN_TOKEN` still works and has all scopes. |
| `KERNEL_AUDIT_LOG` | Adds admin actions (flag changes, policy reloads, refused attempts) to this file as JSON lines. |
| `KERNEL_ADMIN_LOCKOUT` | `off`, or `failures:window:block`. The default is `5:5m:15m`: 5 failed admin sign-ins in 5 minutes block the address for 15 minutes. |
| `KERNEL_SOCKET_TOKEN_FILE` | A file with a secret (16 characters or more). A features process must send it in its hello (`SocketSecretFile` in `client.Config`). |
| `KERNEL_SOCKET_UIDS` | Linux only: user IDs with commas between them that may connect to the socket, besides the user of the kernel. |
| `KERNEL_RATE_LIMIT_SCOPE` | `process` (the default) or `shared`. With `shared`, the rate limit counters are in Redis or Valkey, so that several kernels share one limit. If Redis fails, each kernel uses its own counters. |
| `NAME_FILE` | For `DATABASE_URL`, `MARIADB_DSN`, `MONGODB_URI`, `REDIS_URL`, `VALKEY_URL`, `RABBITMQ_URL`, `NATS_URL`, `STREAMS_URL`, `KERNEL_ADMIN_TOKEN`, `KERNEL_JWT_SECRET` and `KERNEL_USER_TOKEN`: a file that holds the value. Set `NAME` or `NAME_FILE`, not both. |
| `KERNEL_TIMEOUT` | The longest time a handler can run, for example `5s`. The default is 10 seconds. A handler that runs longer gets 504 `timeout`. |
| `KERNEL_MAX_IN_FLIGHT` | Above this number of requests at the same time, the kernel answers 503 `overloaded` at once. The default is no limit. |
| `KERNEL_MAX_BODY` | The largest request body in bytes. The default is 1 MiB. A larger body gets 413 `too_large`. |
| `KERNEL_RATE_LIMIT` | A limit for each operation and caller. `50:100` means 50 requests each second, with bursts of 100. |
| `KERNEL_RATE_LIMIT_OPS` | Limits for specified operations: `echo.say=5:10;wallet.pay=1:2`. |
| `KERNEL_CIRCUIT_BREAKER` | Circuit breakers are on by default. `off` turns them off. `KERNEL_BREAKER_COOLDOWN` (default `30s`) sets how long a circuit stays open. |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Sends traces to an OTLP/HTTP collector, for example `http://localhost:4318`. `OTEL_SERVICE_NAME` sets the service name (default `kernel`). |
| `KERNEL_DRAIN_DELAY` | At shutdown, `/readyz` answers 503 for this time before the server closes. The default is `5s`. |
| `SQLITE_DIR` | Uses SQLite storage: one file for each feature in this directory. Good for tests, laptops and small edge installations. Set only one storage. |
| `MONGODB_URI` | Uses MongoDB storage (key-value only; `InTx` needs a replica set), for example `mongodb://host:27017/?replicaSet=rs0`. Set only one storage. |
| `NATS_URL` | Sends events through NATS JetStream, for example `nats://host:4222`. The server must run with `-js`. Set only one broker. |
| `STREAMS_URL` | Sends events through Redis or Valkey Streams (`redis://` or `valkey://`). Set only one broker. |
| `RABBITMQ_URL` | Sends events through RabbitMQ, for example `amqp://user:pass@host:5672/`. Set only one broker. |
| `KAFKA_BROKERS` | Sends events through Kafka or Redpanda: `host1:9092,host2:9092`. Set only one broker. |
| `KERNEL_EVENTS` | `durable` (the default) or `at-most-once`. With a broker, the kernel needs an outbox, and only Postgres has one. Without Postgres, the kernel refuses to start unless this is `at-most-once`. |
| `KERNEL_EVENT_GROUP` | The consumer group for broker events. The default is `kernel`. Kernels in one group share the work. A different group gets its own copy of each event. |
| `DATABASE_URL` | Uses Postgres storage and the outbox. The feature flags are then in Postgres (`kernel.flags`), unless you set `KERNEL_FLAGS_FILE`. |

### Sign-in

The stock binary reads its sign-in rules from the YAML file in `KERNEL_AUTH_CONFIG`. A project from `kernelctl new project` does the same. To add an identity provider, an API key or a gateway, change the file. You do not change code.

To check a file before you deploy it:

```sh
kernelctl auth check auth.yaml           # as the kernel does at startup, with the secrets
kernelctl auth check --no-env auth.yaml  # on a computer that does not have the secrets
```

An example with all provider types:

```yaml
providers:                      # the kernel tries them in this order
  - name: idp                   # shows in logs and metrics
    jwt:
      algorithm: RS256          # HS256, RS256 or ES256; a token with another algorithm is refused
      jwks_url: https://login.example.com/.well-known/jwks.json
      issuer: https://login.example.com
      audience: shop            # optional: must be in the aud of the token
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
      scopes_header: X-Authenticated-Scopes   # optional, names with spaces between them
      from_cidrs: [10.0.0.0/8]
  - name: legacy
    bearer_token:
      token_env: KERNEL_USER_TOKEN   # one shared token; use API keys instead
```

How the kernel decides:

- **The first provider that recognises the credential decides. Its answer is final.** If that provider refuses the credential, the caller is anonymous. The next provider never tries it. Thus a forged token cannot get through a weaker check.
- A provider recognises a request by the shape of its credential:
  - `jwt`: a JWT. If the provider has an `issuer`, only JWTs from that issuer.
  - `api_key` and `trusted_header`: a header that is present.
  - `bearer_token`: a bearer token that is not a JWT.
- **No credential means anonymous.** It is not an error. `Public` operations still work. Other operations answer 401.
- **The kernel reads the file strictly.** These problems stop the kernel at startup:
  - an unknown field, or a field under the wrong provider
  - a missing secret, or a secret that is too short
  - a bad keys file

The provider types:

- **`jwt`**
  - HS256 reads its secret from the environment variable in `secret_env`. The secret must have 32 bytes or more. The secret is never in the file.
  - RS256 and ES256 get public keys from `jwks_url`. The URL must use https, except on localhost.
  - The kernel gets the keys at startup and again after each `jwks_refresh` (default 1h). It does this in the background.
  - A token with an unknown key id is refused. It also starts a refresh, but not more than one in each `jwks_min_refresh` (default 5m). Thus the kernel finds new keys quickly, but bad tokens cannot overload the identity provider.
  - A token must name its key id (`kid`). The kernel never uses keys that a token names itself (`jku`, `jwk`, `x5u`).
  - A token must have `exp`. The kernel checks `nbf` if it is present, and `iss` if you set `issuer`.
  - If you have more than one `jwt` provider, each one needs its own `issuer`.
- **`api_key`**
  - The keys file contains SHA-256 hashes. It never contains the keys:

    ```yaml
    keys:
      - name: acme-prod                 # shows in logs; it is not secret
        sha256: 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08
        subject: partner:acme
        tenant: acme                    # optional
        scopes: [catalog:read]          # optional
        operator: false                 # optional
    ```

  - To make a hash, run `printf %s "$KEY" | shasum -a 256`. [Guide 2, Step 6](#step-6-set-up-sign-in) shows the full procedure.
  - To add or remove keys without a restart, edit the file, then send `SIGHUP` to the kernel. If the new file has an error, the kernel keeps the old keys and logs the error.
- **`trusted_header`**
  - Use it for a gateway that signed the user in before.
  - The headers count only on connections from `from_cidrs`. The kernel uses the address of the connection. It never reads `X-Forwarded-For`.
  - The kernel removes these headers from all other requests.
  - The caller is always an end user, never an operator.

  > **WARNING:** If a client can get to the kernel without the gateway, do not use `trusted_header`. Use a `jwt` provider with a token that the gateway signs.

- **`bearer_token`**
  - One shared token, sent as `Authorization: Bearer`. The token must have 16 characters or more.
  - It is only for tokens that are not JWTs.
  - You can have only one `bearer_token` provider. A second one would never get a request.

The older variables still work when `KERNEL_AUTH_CONFIG` is not set:

- `KERNEL_JWT_SECRET` and `KERNEL_JWT_ISSUER` become a `jwt` provider with the name `jwt`.
- `KERNEL_USER_TOKEN` becomes a `bearer_token` provider with the name `user-token`.
- If you set the file and an older variable, the kernel does not start.

Logs and metrics:

- At startup, the kernel logs the names of the providers. It never logs secrets.
- The kernel logs each refused credential at debug level, with the provider and the reason. It never logs the credential.
- `GET /metrics` counts the results in `kernel_auth_requests_total{provider,result}`. `result` is `accepted`, `rejected`, or `none` (no provider recognised the request).
- Set an alert for a fast increase in `rejected`.

Cost of each request, measured on one core of a laptop:

| Provider | Time |
| --- | --- |
| HS256 | approximately 1.2 µs |
| RS256 | approximately 29 µs |
| ES256 | approximately 56 µs |
| API key or gateway header | approximately 0.1 µs |
| No credential | approximately 0.06 µs |

To use the sign-in config in your own `main`, see the example at the start of this section.

---

## 5. Call it over HTTP

Each operation is `POST /v1/{feature}/{op}`:

```sh
curl -X POST localhost:8080/v1/hello/say \
  -H 'Content-Type: application/json' \
  -H "X-Api-Key: $ALICE_KEY" \
  -H 'Idempotency-Key: 7f3c...' \
  -d '{"name":"Sam"}'
```

- The sign-in header depends on your config. This example uses an API key. A `jwt` provider uses `Authorization: Bearer <token>`.
- The kernel gives the body and the `Idempotency-Key` header to the feature without changes.
- The response status and body are the same as the handler returned.
- To find related log lines, send `X-Request-ID` (64 characters or fewer). If you do not send one, the kernel makes one. The response always has it.
- Errors from the kernel and from `sdk.Err` are JSON: `{"error":{"code":"...","message":"..."}}`.

---

## 6. Storage, cache and events

### Store (key/value, for each feature)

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

`InTx` commits all writes or no writes. `Get` returns `sdk.ErrNotFound` for a missing key.

### Postgres: schema, migrations, transactions

When the kernel has Postgres storage, each feature gets its **own schema and database role**. A feature can have its own SQL tables. It gives its SQL migrations to the kernel in `Init`.

Example: a `reviews` feature with two migrations. The first makes the table. The second changes it later.

`features/reviews/migrations/0001_create_reviews.sql`:

```sql
-- One review for each product and author.
CREATE TABLE reviews (
	product_id text NOT NULL,
	author     text NOT NULL,
	stars      int  NOT NULL CHECK (stars BETWEEN 1 AND 5),
	PRIMARY KEY (product_id, author)
);
```

`features/reviews/migrations/0002_add_comment.sql`:

```sql
-- A later change: reviews can have a comment.
ALTER TABLE reviews ADD COLUMN comment text NOT NULL DEFAULT '';
```

The feature gives the files to the kernel, and uses SQL inside a transaction:

```go
//go:embed migrations/*.sql
var migrations embed.FS

func (f Feature) Init(h sdk.Host) error {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return err
	}
	h.Schema(sdk.Schema{Migrations: sub})

	h.Handle(sdk.Op{
		Name:   "add",
		Access: sdk.User,
		Handle: sdk.JSON(func(ctx context.Context, r sdk.Request, in addReq) (struct{}, error) {
			return struct{}{}, h.Store().InTx(ctx, func(tx sdk.Tx) error {
				db, ok := tx.(sdk.SQL) // SQL comes from the transaction, not from the Store
				if !ok {
					return sdk.Err(501, "no_sql", "this storage has no SQL")
				}
				_, err := db.Exec(ctx,
					`INSERT INTO reviews (product_id, author, stars, comment) VALUES ($1, $2, $3, $4)
					 ON CONFLICT (product_id, author) DO UPDATE SET stars = EXCLUDED.stars, comment = EXCLUDED.comment`,
					in.Product, r.Caller.Subject, in.Stars, in.Comment)
				return err
			})
		}),
	})
	return nil
}
```

- Name the files `NNNN_name.sql`, for example `0001_create_reviews.sql`.
- The kernel applies each file one time, in name order, and only forward. It uses an advisory lock. A checksum finds files that changed after they were applied: never change an applied file. To change a table, add a new file.
- `tx.(sdk.SQL)` gives `Exec`, `Query` and `QueryRow`. The `Store` itself does not implement `sdk.SQL`. MariaDB and SQLite also give SQL, with `?` for values. MongoDB gives no SQL and refuses migrations. A query with no row gives an error for which `errors.Is(err, sdk.ErrNotFound)` is true, also when the feature runs in a features process.
- The kernel uses **one transaction for each request**. It opens the transaction before the handler. It commits the transaction if the handler succeeds.
- To use Postgres in your own `main`, add this code. The `main.go` of `cmd/kernel` shows the full version.

```go
pool, _ := postgres.Open(ctx, os.Getenv("DATABASE_URL"), 10)
store := postgres.New(pool)
_ = store.SetupOutbox(ctx)
outbox := postgres.NewOutbox(store, slog.Default())
go outbox.Run(ctx, time.Second)
k := kernel.New(kernel.WithStorage(store), kernel.WithBus(outbox))
```

### Cache key spaces

A feature declares each cache key space that it uses, with a TTL:

```go
h.Keys(sdk.KeySpace{Name: "session", TTL: 15 * time.Minute})
sessions := h.Key("session")

_ = sessions.Set(ctx, "u1", []byte("..."))
v, ok, err := sessions.Get(ctx, "u1")
```

- A space needs a positive `TTL` or `Persistent: true`. It cannot have both, and it cannot have neither.
- `h.Key` panics for a space that is not declared. The kernel changes the panic into a startup error.
- For Redis, use `redis.New(rdb)` from `adapters/redis` and give it to `kernel.WithCache`.

### Events (bus)

```go
// publish
_ = h.Bus().Publish(ctx, sdk.Event{Topic: "deposit.confirmed", Payload: body})

// subscribe, in Init
h.Bus().Subscribe("deposit.confirmed", func(ctx context.Context, e sdk.Event) error {
	return credit(ctx, e.Payload)
})
```

- With Postgres, events go through an **outbox**. The kernel writes the outbox row in the same transaction as your data.
- Delivery is **at least once**. A handler can run more than one time for the same event. Thus make each handler idempotent. For example, store the event ID and ignore repeats.
- The events of a switched-off feature wait in the outbox. The kernel does not drop them. See `DESIGN.md`.

### Message brokers (RabbitMQ, Kafka)

Set `RABBITMQ_URL` or `KAFKA_BROKERS`. Then the kernel sends events through the broker. Your feature code does not change: it still calls `h.Bus().Publish` and `Subscribe`.

```text
Publish (in a request)  ->  outbox row (same transaction as your data)
                        ->  relay publishes to the broker and waits for its confirmation
                        ->  broker  ->  handlers (retry, then dead letter)
```

- **No event is lost.** The relay marks an outbox row as sent only after the broker confirms it. If the broker is down, the events wait in the outbox. They go out when the broker is available again. Tests stop real RabbitMQ and Redpanda containers during a publish to prove this.
- **At least once.** A relay can stop after the confirmation and before it marks the row. Then it publishes the row again. Make handlers idempotent.
- **Retries and dead letters.** The kernel tries a failed handler again, up to 5 times. The pause starts at 200 ms and doubles, up to 10 s. After that, the event goes to `<topic>.dlq` and the kernel continues. Other handlers of the same event are not affected. Repair the cause, then use `broker.Replay` to move the dead letters back.
- **A switched-off feature** does not run its handlers. Its events go to the dead-letter topic after the retries. Switch the feature on again, then replay them.
- **Without Postgres** (MariaDB, SQLite, MongoDB or no database), there is no outbox. With a broker, the kernel **refuses to start** and names the storage, the broker and the setting. If lost events are acceptable, set `KERNEL_EVENTS=at-most-once`. Then events go to the broker directly, and an event is lost if the process stops between a commit and its publish. Without a broker, the bus is in memory and events do not survive a restart.
- RabbitMQ uses one durable topic exchange (`kernel.events`) and one durable queue for each group and topic. Kafka uses one topic for each event topic, with one partition by default. It commits an offset only after the handler succeeds. When it makes a new topic, it waits until the topic has a leader before the first publish. Use `adapters` v0.1.2 or later: older versions can fail the first publish to a new topic on a slow broker.

### Select storage and brokers

Each adapter below passes the same contract tests (`conformance/adaptertest`) on a real server. Thus features work the same on all of them. Select the adapter that you already operate.

| Storage | Use it for | Notes |
| --- | --- | --- |
| Postgres (`DATABASE_URL`) | Production (default) | A schema and a role for each feature, request transactions, a durable outbox. |
| MariaDB/MySQL (`MARIADB_DSN`) | When you already use it | A database and a database user for each feature (SQL isolation). SQL is a separate transaction from the key-value changes of the same call. DDL is not transactional. No outbox. |
| SQLite (`SQLITE_DIR`) | Tests, laptops, edge | One file for each feature. Pure Go, no cgo. Only one process can own the files. No outbox. |
| MongoDB (`MONGODB_URI`) | When you already use it | Key-value only. There is no SQL, so the kernel refuses migrations. `InTx` needs a replica set. No outbox. |

| Broker | Delivery | Notes |
| --- | --- | --- |
| Kafka / Redpanda (`KAFKA_BROKERS`) | Replicated log, acks=all | Best for high volume and replay. |
| RabbitMQ (`RABBITMQ_URL`) | Persistent queues, publisher confirms | Best for work queues and routing. |
| NATS JetStream (`NATS_URL`) | Persistent stream, explicit acks | Small. One binary to operate. |
| Redis/Valkey Streams (`STREAMS_URL`) | Consumer groups. Durable only as far as the AOF of the server. | Use it when you already operate Redis or Valkey and accept its durability. |

Not available: S3-compatible object storage. It needs a new `Blobs` port in `sdk`. That is a change to the `Host` interface, which all implementations must follow. Thus it is a separate project, not one more adapter.

---

## 7. Calls between features

### Untyped call

```go
res, err := h.Call(ctx, "wallet", "balance", "", body)
```

- The call goes back through `Dispatch`. Thus flags, timeouts and recovery apply.
- A caller of kind `FromFeature` can use `Internal` operations.
- `sdk.CallJSON[Req, Resp](ctx, h, feature, op, key, in)` is the typed JSON version.

### Typed call (recommended)

A typed call is a Go call. It works between features in the same process: in the same features process, or in the embedded kernel. Features in different processes use the untyped call.

A feature that gives a service does these steps:

1. It defines a small interface in its own `api` module.
2. It implements `sdk.Provides`.
3. It publishes the interface with `sdk.Provide`.

```go
// wallet/api (its own module)
type Wallet interface {
	Balance(ctx context.Context, userID string) (int64, error)
}

// in the wallet feature
func (Feature) Provide(h sdk.Host) error {
	sdk.Provide[api.Wallet](h, store{h}, func(get func() api.Wallet, gate sdk.Gate) api.Wallet {
		return guarded{get: get, gate: gate} // calls gate() first, then get().Balance(...)
	})
	return nil
}
```

Another feature gets the service in `Init`:

```go
wallet := sdk.Require[api.Wallet](h)
bal, err := wallet.Balance(ctx, "u1")
```

- The kernel, and the features process, call `Provide` on all features before they call `Init` on any feature.
- The value from `Require` checks the flag of the provider on each call. If the provider is switched off, the call returns a clear error. It does not run.
- The kernel refuses dependency loops between features at startup.

[Guide 2](#guide-2-two-features-that-call-each-other) shows a full example.

---

## 8. Run features in a separate process

This is the default way to run the kernel. The kernel is the ready-made `kernel` binary. Your features are a second program. They talk over a Unix domain socket (gRPC, mode 0600). The kernel checks the peer credentials.

`kernelctl new project` makes this layout for you. To add it to an existing project, do these steps.

1. Install the kernel:

   ```sh
   go install github.com/gopcorn/kernel/cmd/kernel@latest
   ```

2. Get the client module:

   ```sh
   go get github.com/gopcorn/kernel/client@latest
   ```

3. Write the features process, for example `cmd/features/main.go`:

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

4. Start the kernel, then the features process:

   ```sh
   kernel -addr :8080 -socket /run/kernel/kernel.sock
   ```

The kernel waits until all features of the features process have connected, then it starts. The first hello of a features process tells the kernel how many features to wait for. To use more than one features process, give the total with `-expect N`. `-wait` (default 30 seconds) is the longest wait.

Instead of the flags, you can set `KERNEL_SOCKET` and `KERNEL_ADDR`.

A feature in a separate process can use all that an in-process feature can use. These are the differences:

- `Store`, `Keys`/`Key`, `Cache`, `Bus` and `Schema` go through the kernel. The kernel uses the scope of the feature: its own schema or database and its own key prefix. The data stays in the database of the kernel. The features process has no database credentials.
- `Store.InTx` is one transaction on the kernel for the time of the call. Each `Get`, `Put` or `Delete` call is a separate transaction. None of them join the request transaction of the kernel.
- **Writes in `InTx` do not wait.** A `Put` or `Delete` inside `InTx` goes to the kernel at once, and the call returns without waiting for the answer. If the write fails, the error comes with the next `Get`, `Query` or `Exec`, or with the end of the `InTx` call. The transaction cannot commit after a failed write, also if your code ignored the error. This saves a trip to the kernel for each write.
- **Calls to a features process use long-lived streams.** The kernel keeps four streams to each features process, and sends each request on one of them. A call does not pay for a new stream. Measured on one machine: a call that does nothing takes about 7.5 µs and 76 allocations, against 14 µs and 197 allocations with a stream for each call. A features process from an older client version is called the old way.
- **SQL** works as in the kernel process: use `tx.(sdk.SQL)` inside `InTx`. The statements run on the kernel, on the connection of the transaction, so a failed `InTx` rolls them back with the key/value changes. On MariaDB, the SQL runs as the database user of the feature, in its own transaction. It commits just before the other changes of the `InTx` call, and it rolls back when the call returns an error. `Query` sends all rows in one message, with 10,000 rows at most. Use `LIMIT` for a larger result, and read it in pages. A query with no row gives an error for which `errors.Is(err, sdk.ErrNotFound)` is true. Time values come back in UTC. A column of a type that the socket does not know, for example a Postgres `numeric`, comes back as text. Cast it in the query if you need a number.
- **Typed calls** (`sdk.Provide` and `sdk.Require`) work between features in the same features process. Before each call, the features process asks the kernel whether the provider is on, and keeps a positive answer for one second. A switched-off provider answers `503 feature_disabled`. To call a feature in another process, use `sdk.CallJSON` or `h.Call`.
- `Subscribe` handlers run in the features process. The kernel sends the events to them over the socket. If a handler returns an error, the bus tries again.
- Declare `Keys`, `Schema` and `Subscribe` in `Init`. The feature sends them to the kernel when it connects, before the kernel starts.
- Sign-in, scopes, built-in guards and the policy file run in the kernel. `Custom` guards run in the features process.
- When the features process connects, the kernel tells it which checks it enforces. If an operation uses `Requires`, `Headers` or `Guards` and the kernel does not enforce them, the features process does not start. Upgrade the kernel. The same applies to typed calls, which need a kernel that reports which features are on.
- A call from one feature to another never carries the headers of the original HTTP request.
- The features process sends the `Version()` of each feature to the kernel. `kernelctl features`, the catalog and the dashboard show it.
- **Deploy while the kernel runs.** Start the new version of the features process after you stop the old one. It says hello to the kernel, and the kernel swaps its features in one step for each feature. A call that already runs finishes on the old version. The switch, the rollout and the circuit of each feature stay as they were. The operations, the key spaces, the event topics and the migrations can all change. `kernelctl features` shows the process and the generation of each feature.
- A new process can take a feature name from a running process only if it listens on the same socket (the same place, deployed again), or if the old process cannot be reached. A process that runs on another socket cannot take the feature of a process that runs.
- If the kernel restarts, the features process says hello again by itself. It waits for the kernel and tries again until the kernel accepts it. Until then, calls from the features process to the kernel fail at once with `503 kernel_unavailable`.
- A feature that provides typed services (`sdk.Provide`) cannot be replaced while the kernel runs. Restart the kernel and the features process for such a deploy.

To try it with the example feature:

```sh
./kernel -socket /tmp/k.sock &
go run ./client/example -socket /tmp/k.sock -own /tmp/f.sock &
curl -X POST localhost:8080/v1/echo/say -d 'hi'
```

### Put the kernel in your program instead

If you need code in the kernel that the settings cannot give, build the kernel in your own program. Make the project with `kernelctl new project --embedded`, or copy `cmd/kernel` and add `k.Use` for your features. See [section 4](#4-run-the-kernel). Features in one program can use typed calls with each other, and with any feature in the kernel process.

### Operations: limits, breakers, health, metrics, traces and audit

**Rate limiting.** `KERNEL_RATE_LIMIT` (or `kernel.WithRateLimits`) limits HTTP requests. It uses a token bucket for each caller and operation.

- The caller is the signed-in subject. When nobody is signed in, the caller is the remote address. Behind a proxy, that address is the address of the proxy. In that case, limit by user, or put the limiter in the proxy.
- Above the limit, the answer is `429 rate_limited` with `Retry-After`. The handler does not run.
- Calls between features have no limit.

**Circuit breakers.** Each feature has a circuit.

- The circuit opens when 10 or more of the last 20 calls ran and half or more of them failed with status 500 or higher.
- An open circuit stays open for 30 seconds. During that time, calls get `503 circuit_open` immediately, with `Retry-After`.
- Then the kernel lets one test call through. If it succeeds, the circuit closes. If it fails, the circuit opens again.
- Only 5xx answers count. A feature that returns 4xx never opens its circuit.
- Each feature has its own circuit. One broken feature does not affect other features. To change the settings, use `kernel.WithCircuitBreaker`.

**Health.**

- `GET /healthz` shows that the process serves requests. It checks nothing else.
- `GET /readyz` shows that the kernel is ready. It answers 503 during startup, during drain, and when a dependency check fails. The stock binary checks Postgres or MariaDB, and the cache. To add your own checks, use `kernel.WithReadinessCheck`.

**Graceful shutdown.** On SIGTERM, the stock binary calls `Drain`. Then `/readyz` answers 503. The binary waits for `KERNEL_DRAIN_DELAY`, then lets running requests finish, for 15 seconds at most.

**Metrics.** `GET /metrics` needs an admin token with the `metrics` scope. It uses the Prometheus text format:

- `kernel_requests_total{feature,op,status}`
- `kernel_request_duration_seconds` (histogram)
- `kernel_in_flight`
- `kernel_circuit_state{feature}`
- `kernel_auth_requests_total{provider,result}`, with a sign-in config

`GET /admin/metrics` gives the same data as JSON.

**Tracing.** Set `OTEL_EXPORTER_OTLP_ENDPOINT`. Then each operation call becomes an OpenTelemetry span `feature.op`.

- A call from one feature to another is a child span. Thus one trace follows a full request.
- An incoming `traceparent` header continues the trace of the caller.
- In code: `kernel.WithTracer(otel.New(tracerProvider, nil))` from `adapters/otel`.

**Admin tokens with scopes, and the audit log.** Put the tokens in a JSON file (`KERNEL_ADMIN_TOKENS_FILE`). Each token must have 16 characters or more. A token can have an `expires` date (`"2027-03-01"` is the end of that day in UTC) or a time (`"2027-03-01T12:00:00Z"`). The kernel refuses a token after that time, as if it were unknown:

```json
[
  {"name": "ops",    "token": "a-long-random-token-1", "scopes": ["read", "metrics", "flags:write"]},
  {"name": "viewer", "token": "a-long-random-token-2", "scopes": ["read"], "expires": "2027-03-01"},
  {"name": "echo-owner", "token": "a-long-random-token-3", "scopes": ["flags:write:echo"]}
]
```

| Admin scope | Lets the token |
| --- | --- |
| `*` | Do all admin actions. |
| `read` | List features, and read the catalog and the policy. |
| `metrics` | Read the metrics. |
| `flags:write` | Switch any feature on or off. |
| `flags:write:<feature>` | Switch one feature on or off. |
| `policy:write` | Reload the policy file. |
| `limits:write` | Change the timeout, the requests in flight and the rate limits. |
| `events:write` | Replay dead letters. |
| `tokens:read`, `tokens:write` | List the admin tokens by name, and revoke one. |
| `keys:read`, `keys:write` | List the API keys by name, and revoke one. |

- An unknown token gets 401. A known token without the scope gets 403.
- The kernel writes each flag change, each policy reload and each refused admin request to the audit log. The log is `KERNEL_AUDIT_LOG`, or the normal log with `audit=true`.
- Each audit entry tells who did the action. It uses the name of the token, never the token.
- The entry also has the action, the feature, the old and new values, the request ID and the remote address.

---

## 9. Admin API

All admin routes need `Authorization: Bearer <admin token>`. The token must have the correct scope. See [Operations](#operations-limits-breakers-health-metrics-traces-and-audit).

| Route | Scope | Purpose |
| --- | --- | --- |
| `GET /admin/features` | `read` | All features: name, state, operations, version, rollout percent, tenant switches, circuit state. |
| `PUT /admin/features/{name}` | `flags:write` | `{"enabled": false}` switches a feature for all callers. `{"percent": 10}` gives it to 10% of users. 100 removes the limit. You can send one or both. |
| `PUT /admin/features/{name}/tenants/{tenant}` | `flags:write` | `{"enabled": true\|false\|null}` sets the switch of one tenant. `null` removes it. |
| `GET /admin/catalog` | `read` | The operations with their access level, scopes, headers, guards, policy additions, request and response shape, and the version of each feature. `kernelctl ops [feature]` shows the access columns. |
| `GET /admin/policy` | `read` | The policy in force: its rules, its file, its SHA-256 and its load time. |
| `POST /admin/policy/reload` | `policy:write` | Reads the policy file again. If the file has an error, the kernel refuses it and keeps the old policy. The audit log records both results. |
| `GET /admin/processes` | `read` | The features processes: name, since when, and the features that each runs. `GET /admin/features` also shows the process and the generation of each feature. |
| `GET /admin/limits` | `read` | The timeout, the limit of requests in flight and the rate limits now in force. |
| `PUT /admin/limits` | `limits:write` | Changes them while the kernel runs: `{"timeout_ms": 5000, "max_in_flight": 500, "rate_limit": {"per_second": 20, "burst": 40, "ops": {"orders.place": {"per_second": 1, "burst": 5}}}}`. Each field is optional. A bad value changes nothing. The change lasts until the kernel restarts, and goes to the audit log with the old and new values. |
| `GET /admin/events` | `read` | The events: how many wait in the outbox and for how long, retries and dead letters since the kernel started, and for each topic who listens to it. |
| `POST /admin/events/replay` | `events:write` | `{"topic": "order.placed"}` moves the dead letters of a topic back to its handlers, and says how many. The audit log records it. |
| `GET /admin/storage` | `read` | The state of the database, the cache and the broker, and the migrations that the kernel applied, with their checksums. |
| `GET /admin/audit` | `read` | The last 1,000 audit events, the newest first. Filters: `actor`, `action` (a prefix), `outcome`, `q` and `limit`. With `format=jsonl`, one JSON line for each event. |
| `GET /admin/tokens` | `tokens:read` | The admin tokens by name: scopes, last use, expiry and source address. It never shows a token. |
| `POST /admin/tokens/{name}/revoke` | `tokens:write` | Stops a token at once. It lasts until the kernel restarts. A token cannot revoke itself. |
| `GET /admin/keys` | `keys:read` | The API keys by name: subject, tenant, scopes, last use and number of requests. |
| `POST /admin/keys/{name}/revoke` | `keys:write` | Stops an API key at once. It lasts until the keys file is read again. |
| `GET /admin/security` | `read` | A summary: the admin tokens, those with all scopes, whether the development token is in use, failed admin sign-ins in the last hour, and the facts of the kernel (TLS, admin address, features socket, SQL isolation). |
| `GET /admin/metrics` | `metrics` | Counts of calls and statuses, as JSON. |
| `GET /metrics` | `metrics` | The same counts, in the Prometheus text format. |
| `GET /admin/whoami` | any valid token | The name and scopes of the token that calls it. It never returns the token. The dashboard uses it to show who is signed in and to disable actions the token cannot do. |
| `GET /admin/ui` | none for the page; its calls need a token | The dashboard. See below. |

```sh
curl -X PUT localhost:8080/admin/features/hello \
  -H "Authorization: Bearer $KERNEL_ADMIN_TOKEN" -d '{"enabled": false}'
# now POST /v1/hello/say returns 503 feature_disabled
```

### Dashboard

The kernel serves a dashboard at `/admin/ui`. It uses only the admin API, with the token that you paste. The token stays in the browser tab. The page forgets it when you close the tab, and after 15 minutes without a click or a key. The page shows a "Not encrypted" mark when it is open over plain HTTP from another computer.

| View | What it shows and does |
| --- | --- |
| Overview | Readiness, requests per second, the share of server errors, p95 latency, events waiting in the outbox, items that need attention (plain HTTP, the development token, tokens with all scopes, old events), a summary of each feature and where it runs, a security summary, sign-in results and the state of the storage. |
| Features | Switch a feature on or off, set a rollout (0, 10, 50 or 100 %), and add or remove tenant switches. It also shows the circuit state, the operations of each feature, the process that runs it, and the limits (timeout, requests in flight, rate limit), which you can change with the scope `limits:write`. |
| Operations | Each operation with its access level, required scopes, guards, policy additions and request fields. You can search and filter by access level. |
| Events | Waiting events, retries and dead letters, and each topic with its listeners. You can replay the dead letters of a topic (scope `events:write`). |
| Storage | The database, the cache and the broker with their state and connections, and the migrations that the kernel applied for each feature. |
| Access | Accepted and rejected sign-ins for each provider, the scopes of your token, the admin tokens and the API keys (last use, expiry, revoke), and the policy file. You can reload the policy. |
| Audit | The last 1,000 audit events. You can filter them, search them and export them as JSON lines. |

- The dashboard refreshes every 10 seconds while the tab is visible.
- Rates come from the difference between two reads of `/metrics`. Thus the first rates show after a few seconds. Latency shows as the upper limit of a histogram bucket, for example "≤ 25 ms".
- Actions that your token cannot do are disabled, with the reason. For example, "Reload policy" needs the scope `policy:write`.
- The traffic numbers need the scope `metrics`. Without it, the page shows the rest.
- Each change goes to the audit log under the name of your token.
- On a phone, the sections move to a bar at the bottom of the screen.

### Policy file

A feature declares who can call each operation. An operator can make those rules stricter without a new release of the feature. Use a policy file in `KERNEL_POLICY_FILE` (or `kernel.WithPolicyFile` in your own `main`):

```yaml
operations:                     # one entry for each feature.op
  wallet.credit:
    access: admin               # raise User to Admin
    requires: [wallet:credit]   # added to the Requires of the operation
  orders.cancel:
    requires: [orders:cancel]
```

Rules:

- **A policy can only make rules stricter.** `access` can raise an operation to `user` or `admin`. It can never lower it. `requires` adds scopes. It never removes the scopes that the feature declared.
- The kernel refuses scopes on a `Public` operation, because anonymous callers hold no scopes. It also refuses all rules for an `Internal` operation.
- **Errors stop the kernel.** The kernel reads the file at startup, after it loads all features. These errors stop the start: an unknown operation, a rule that makes access lower, an unknown field, or a bad scope name. An empty file means no rules.
- Like `Requires`, a policy does not apply to calls between features. Operators are not exempt.

To change the policy without a restart:

1. Edit the policy file.
2. Run `kernelctl policy reload` (or send `POST /admin/policy/reload` with the admin scope `policy:write`).

   Result: the kernel replaces the full policy. If the file has an error, the kernel refuses it, tells you the reason and keeps the old policy.

3. Run `kernelctl policy show` (or send `GET /admin/policy` with the scope `read`). It shows the rules, the file and the load time.

The audit log records each reload as `policy.reload`. The entry has the name of the admin token and the first 12 characters of the SHA-256 of the old file and the new file. `kernelctl ops` and the catalog show what the policy adds to each operation.

### Tenants, rollouts and versions

**Tenants.** A `Caller` has a `Tenant`, which is a customer organisation. The sign-in sets it. For example, the `jwt` provider reads the `tenant` claim. Your feature uses the tenant to keep the data of each tenant apart: put `caller.Tenant` at the start of the storage keys. The kernel uses the tenant for two things:

- *Tenant switches.* The switch of a tenant is stronger than the global switch **in both directions**. You can switch a feature off for one customer. You can also switch a feature on for one customer while it is off for all others (a beta). To remove the switch of a tenant, send `null`. Then the tenant follows the global switch again.
- *Tenant quotas.* `RateLimits.PerTenant` (and `Tenants` for exceptions) is one limit of requests each second. All users of a tenant share it, across all operations.

**Rollouts.** `{"percent": 10}` gives a feature to 10% of users.

- The same user always gets the same result. The kernel uses a hash of the feature name and the user.
- The kernel puts callers without an identity in a random group. This gives the correct share of the traffic.
- Rollouts do not apply to calls between features, only to the first call from outside.
- To release a feature, increase the percent in steps (10, 50, 100). To stop a bad release without a new deployment, set it to 0.

**Order of decisions** for an outside call:

1. If the tenant has a switch, the kernel uses it.
2. If not, the kernel uses the global switch.
3. If a rollout is set, the kernel checks if the user is in it.

**Versions.** If a feature has a `Version() string` method (see `sdk.Versioned`), `/admin/features`, the catalog and `kernelctl features` show the version.

The switches, tenant switches and rollouts are in the flag store. The stock binary keeps them in Postgres, MariaDB, SQLite or MongoDB, as you use. Or it keeps them in a file, with `KERNEL_FLAGS_FILE`. If you write your own `kernel.FlagStore`, also implement `kernel.SettingStore` for tenant switches and rollouts. Without it, those two features answer 501.

---

## 10. Test your feature

### Unit test with the in-memory host

`sdk/sdktest` gives a fake host. It uses the memory adapters. Thus you can test a feature without a kernel or a database.

To test through the real checks, make a kernel in the test:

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

- To test scopes, set `Scopes` on the caller, for example `sdk.Caller{Kind: sdk.EndUser, Subject: "u1", Scopes: sdk.Scopes("payments:refund")}`.
- To test guards, use `sdktest.Host.RunGuards`. `Dispatch` without HTTP has no headers, so guards refuse those calls.
- Always run tests with `-race`.

### Conformance suite

`conformance.Run` checks that a kernel gives the documented statuses over HTTP. Run it on your own build:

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

A kernel that supports policy files must also pass `conformance.RunPolicy`. Its factory gets the path of the policy file. It returns the error from `Start`, because some tests expect the kernel to refuse a policy.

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

### Status codes

| Status | Code | Cause |
| --- | --- | --- |
| 401 | `unauthorized` | The operation needs a signed-in caller. |
| 401 | `guard_failed` | A guard refused the request: a bad signature, key or address. |
| 403 | `forbidden` | The caller is signed in, but the access level does not let them in. Or the operation has no access level. |
| 403 | `missing_scope` | The access level lets the caller in, but a required scope is missing. |
| 404 | `unknown_feature` / `unknown_op` | The feature or operation does not exist. Or an outside caller called an `Internal` operation. |
| 413 | `too_large` | The body is larger than `WithMaxBody`. |
| 429 | `rate_limited` | The caller sent too many requests. |
| 500 | `internal` | The handler or a guard panicked. The details are in the log, not in the response. |
| 503 | `feature_disabled` / `overloaded` / `circuit_open` | The feature is switched off, or the kernel is above `WithMaxInFlight`, or the circuit of the feature is open. |
| 504 | `timeout` | The handler ran longer than `WithTimeout`. |

### Develop the kernel

```sh
make init                                        # makes go.work (git ignores it)
make vet test
make isolation MODPATH=github.com/gopcorn/kernel
```

The modules require each other at the version `v0.0.0`. That version works only inside a workspace. If Go tries to download `sdk@v0.0.0` when it builds a module with third-party dependencies, add replace lines to your local `go.work`:

```sh
for m in sdk kernel proto adapters conformance client; do
  go work edit -replace github.com/gopcorn/kernel/$m@v0.0.0=./$m
done
```

The Postgres integration tests need a database:

```sh
export TEST_DATABASE_URL=postgres://postgres:pw@localhost:5432/postgres
(cd adapters && go test -race -tags integration ./...)
```

Commit messages use Conventional Commits with the module as the scope, for example `feat(sdk): add Request type`. Never commit `go.work`, `go.work.sum` or a token.
