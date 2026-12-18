# Metrics

The kernel serves Prometheus text on `/metrics` of the admin address (or of the
public address when there is no separate admin address). It needs an admin
token with the scope `metrics`.

```yaml
metrics:
  enabled: true            # false removes the endpoint
  path: /metrics
  address: ""              # also serve only the metrics on this listener, for example 127.0.0.1:9100
  runtime: true            # go_* and process_* metrics
  buckets: [0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10]   # request latency, seconds
```

Environment: `KERNEL_METRICS` (on/off), `KERNEL_METRICS_PATH`,
`KERNEL_METRICS_ADDR`, `KERNEL_METRICS_RUNTIME`, `KERNEL_METRICS_BUCKETS`.
`metrics.address` uses the same TLS as the other listeners and the same token
check; it only keeps the scraper away from the rest of the admin API.

## What is exposed

| Metric | Type | Labels |
| --- | --- | --- |
| `kernel_requests_total` | counter | feature, op, status |
| `kernel_request_duration_seconds` | histogram | feature, op |
| `kernel_in_flight` | gauge | |
| `kernel_feature_enabled` | gauge | feature |
| `kernel_feature_processes` | gauge | |
| `kernel_circuit_state` | gauge | feature (0 closed, 1 open, 2 half-open; only with the breaker on) |
| `kernel_rate_backend_failures_total` | counter | |
| `kernel_build_info` | gauge | version, config_hash, go_version |
| `kernel_db_pool_connections`, `_acquires_total`, `_empty_acquires_total`, `_acquire_wait_seconds_total` | | state |
| `kernel_outbox_unsent_events`, `kernel_outbox_oldest_unsent_seconds` | gauge | topic |
| `kernel_outbox_ok` | gauge | 1 when the outbox could be read |
| `kernel_events_published_total`, `_handled_total`, `kernel_event_retries_total`, `_dead_letters_total` | counter | topic (with a broker) |
| `kernel_cache_pool_*` | | with Redis or Valkey |
| `go_*`, `process_*` | | runtime |

A request for an operation that does not exist is counted under
`feature="_unmatched"`, so a caller cannot grow the label set. The outbox
numbers are read with one query, at most every 5 seconds.

## In your own program

`kernel.WithMetrics(src...)` takes any value with
`WritePrometheus(io.Writer)`. A name that is already exposed is skipped in a
later source and logged once. `adapters/prometheus.New(...)` gives the runtime
metrics and a registry for your own collectors; `postgres.NewMetrics`,
`mariadb.NewMetrics`, `redis.NewMetrics` and the event bus (`broker.Bus`) are
sources too. `kernel.WithBuildInfo`, `WithLatencyBuckets`, `WithMetricsPath`,
`WithoutMetrics` and `Kernel.MetricsServer(addr)` match the settings above.

## Scrape, alert, chart

`deploy/prometheus/` has a scrape config, alert rules (down, 5xx rate, p99,
outbox backlog, dead letters, open circuit, exhausted pool) and a Grafana
dashboard. `make dev-up PROFILES=prometheus` starts Prometheus on
`127.0.0.1:9091` with them; put the token in
`deploy/prometheus/kernel-metrics-token` first.

## Not done

OpenMetrics output and exemplars (trace ids on histogram buckets) are not
implemented; the format is Prometheus text 0.0.4.
