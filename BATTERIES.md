# Batteries

A battery is an integration the kernel can plug into: a database, a cache, a broker, a
sign-in method, an observability sink, a workflow engine. A feature never imports one. It
asks `sdk.Host` for `Store()`, `Cache()` or `Bus()`, and the operator picks the battery with
settings (see `deploy/production.env.example` and `kernel.env.example`).

Status: ✅ implemented · 🟡 partly implemented · ⬜ not started · 🧭 planned (see the plan)

Last checked against the code on `dev`, 2026-12-18.

## Summary

| Category | Done | Partial | Not started |
| --- | --- | --- | --- |
| Storage (SQL and document) | 4 | 0 | 3 |
| Cache and rate limiting | 3 | 0 | 2 |
| Events and messaging | 5 | 0 | 3 |
| Workflows | 0 | 0 | 2 |
| Observability | 3 | 2 | 5 |
| Sign-in and access | 6 | 0 | 3 |
| Secrets and config | 3 | 1 | 4 |
| Delivery to users | 0 | 0 | 5 |
| Files and objects | 0 | 0 | 3 |
| Edge and transport | 3 | 0 | 2 |
| **Total** | **27** | **3** | **32** |

## Storage

| Battery | Status | Where | Setting | Notes |
| --- | --- | --- | --- | --- |
| PostgreSQL | ✅ | `adapters/postgres` | `DATABASE_URL` | Store, SQL, migrations, per-feature roles, outbox, flags. The reference storage. |
| MariaDB / MySQL | ✅ | `adapters/mariadb` | `MARIADB_DSN` | Per-feature users, flags. Outbox is opt-in (`KERNEL_MARIADB_OUTBOX=on`). |
| SQLite | ✅ | `adapters/sqlite` | `SQLITE_DIR` | One file per feature. No outbox. For development and small installs. |
| MongoDB | ✅ | `adapters/mongodb` | `MONGODB_URI` | Document store. No outbox. |
| CockroachDB / YugabyteDB | ⬜ | | | Postgres wire protocol; probably works with `postgres` plus a conformance run. |
| Microsoft SQL Server | ⬜ | | | |
| DynamoDB | ⬜ | | | |

## Cache and rate limiting

| Battery | Status | Where | Setting | Notes |
| --- | --- | --- | --- | --- |
| Redis | ✅ | `adapters/redis` | `REDIS_URL` | `sdk.Cache`, shared rate limits, callback replay. |
| Valkey | ✅ | `adapters/redis` | `VALKEY_URL` | Same adapter; the dev stack uses it. |
| In-memory | ✅ | `sdk/memory` | (default) | Per process; lost on restart. |
| Memcached | ⬜ | | | |
| DragonflyDB / KeyDB | ⬜ | | | Redis protocol; likely works, not tested. |

## Events and messaging

| Battery | Status | Where | Setting | Notes |
| --- | --- | --- | --- | --- |
| Transactional outbox | ✅ | `adapters/postgres`, `adapters/mariadb` | (with the storage) | At-least-once delivery; `KERNEL_EVENTS` picks durable or at-most-once. |
| Apache Kafka / Redpanda | ✅ | `adapters/kafka` | `KAFKA_BROKERS` | Retry, then `<topic>.dlq`. |
| RabbitMQ | ✅ | `adapters/rabbitmq` | `RABBITMQ_URL` | |
| NATS | ✅ | `adapters/nats` | `NATS_URL` | |
| Redis Streams | ✅ | `adapters/streams` | `STREAMS_URL` | |
| Google Pub/Sub | ⬜ | | | |
| AWS SNS / SQS | ⬜ | | | |
| Azure Service Bus | ⬜ | | | |

## Workflows

| Battery | Status | Where | Setting | Notes |
| --- | --- | --- | --- | --- |
| Temporal | 🧭 | `adapters/temporal` (planned) | `TEMPORAL_ADDRESS` | Kernel-owned worker, built on the `Runner` (phase 4). Workflows start from events or operations; each step is a kernel operation. Phase 5. |
| Cron / scheduled operations | ⬜ | | | Can be a Temporal schedule once Temporal lands. |

## Observability

| Battery | Status | Where | Setting | Notes |
| --- | --- | --- | --- | --- |
| Prometheus: request metrics | ✅ | `kernel/prom.go` | `/metrics` on the admin address | `kernel_requests_total`, `kernel_request_duration_seconds`, rate-backend failures. |
| Prometheus: runtime and adapter metrics | 🟡 | | | Missing: Go runtime and process collectors, pool stats, outbox backlog, broker lag, breaker state. Phase 2. |
| OpenTelemetry traces | ✅ | `adapters/otel` | `OTEL_EXPORTER_OTLP_ENDPOINT` | W3C trace context passes to a features process. |
| Structured logs to stderr | 🟡 | `cmd/kernel/main.go` | none | JSON on stderr, fixed. No level, format, file or rotation setting yet. Phase 1. |
| Log file with rotation | 🧭 | `adapters/logging` (planned) | `KERNEL_LOG_*` | Size and age rotation, compression, reopen on SIGHUP. Phase 1. |
| Audit log file | ✅ | `cmd/kernel/ops.go` | `KERNEL_AUDIT_LOG` | Admin sign-ins and changes. No rotation of its own. |
| OpenTelemetry metrics and logs (OTLP) | ⬜ | | | |
| Sentry / error tracking | ⬜ | | | |
| Loki / Datadog / CloudWatch log shipping | ⬜ | | | Read stdout with the platform's agent, or add a sink. |
| pprof | ⬜ | | | Admin-only, off by default. |

## Sign-in and access

| Battery | Status | Where | Setting | Notes |
| --- | --- | --- | --- | --- |
| JWT (HS256, RS256, ES256) with JWKS | ✅ | `kernel/auth` | `KERNEL_AUTH_CONFIG`, `KERNEL_JWT_SECRET` | Background JWKS refresh. |
| API keys | ✅ | `kernel/auth` | `KERNEL_AUTH_CONFIG` | File of SHA-256 hashes, reloaded on SIGHUP. |
| Trusted gateway headers | ✅ | `kernel/auth` | `KERNEL_AUTH_CONFIG` | By connection address only. |
| Bearer token | ✅ | `kernel/auth` | `KERNEL_USER_TOKEN` | |
| Scoped admin tokens | ✅ | `cmd/kernel/ops.go` | `KERNEL_ADMIN_TOKENS_FILE` | Expiry, lockout. |
| Policy file | ✅ | `kernel/policy.go` | `KERNEL_POLICY_FILE` | Can only tighten. |
| `feature` sign-in provider | ⬜ | | | Deferred on purpose; see DESIGN.md. |
| OIDC login flow, sessions | ⬜ | | | The kernel checks tokens; it does not run a login page. |
| SAML / LDAP | ⬜ | | | |

## Secrets and config

| Battery | Status | Where | Setting | Notes |
| --- | --- | --- | --- | --- |
| `NAME_FILE` secrets | ✅ | `cmd/kernel/envfiles.go` | `*_FILE` | For mounted secrets. |
| Environment variables | ✅ | `cmd/kernel` | | The only config today. |
| Flags file | ✅ | `kernel/flags_file.go` | `KERNEL_FLAGS_FILE` | |
| Config file, embedded in the binary | 🧭 | `kernel/config` (planned) | `go:embed`, `-ldflags` | Phase 4. |
| HashiCorp Vault | ⬜ | | | |
| AWS Secrets Manager / GCP Secret Manager | ⬜ | | | |
| Kubernetes ConfigMap and Secret | 🟡 | | | Works through env and `*_FILE` today; no watcher. |
| etcd / Consul | ⬜ | | | |

## Delivery to users

| Battery | Status | Where | Setting | Notes |
| --- | --- | --- | --- | --- |
| SMTP email | ⬜ | | | |
| SMS (Twilio, Africa's Talking) | ⬜ | | | |
| Push (FCM, APNs) | ⬜ | | | |
| Outgoing webhooks | ⬜ | | | Signed, retried; fits the outbox. |
| Slack / Teams | ⬜ | | | |

## Files and objects

| Battery | Status | Where | Setting | Notes |
| --- | --- | --- | --- | --- |
| S3 and compatible (MinIO, R2) | ⬜ | | | |
| Google Cloud Storage | ⬜ | | | |
| Local disk | ⬜ | | | |

## Edge and transport

| Battery | Status | Where | Setting | Notes |
| --- | --- | --- | --- | --- |
| TLS and mTLS on the admin listener | ✅ | `cmd/kernel/tls.go` | `KERNEL_TLS_*` | |
| Unix socket to a features process | ✅ | `cmd/kernel/socket.go` | `KERNEL_SOCKET` | Peer credentials, secret. |
| Circuit breaker, rate limits, in-flight cap | ✅ | `kernel/breaker.go`, `kernel/ratelimit.go` | `KERNEL_CIRCUIT_BREAKER`, `KERNEL_RATE_LIMIT` | |
| gRPC for features over TCP | ⬜ | | | Socket only today. |
| Automatic certificates (ACME) | ⬜ | | | |

## How to add a battery

1. Write it in `adapters/<name>`. It implements an `sdk` port or a `kernel` option and is tested with `conformance/adaptertest` where one exists.
2. Add its setting to `cmd/kernel`, with a `_FILE` form if it holds a secret.
3. Add a compose profile in `docker-compose.yml` and a line in `make dev-env`.
4. Add a row here, and update `SKILL.md`, `COMPATIBILITY.md` and the docs site.
