// kernel/prom.go

package kernel

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// bucketBounds are the latency buckets, in seconds, of kernel_request_duration_seconds.
var bucketBounds = []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

func bucketIndex(seconds float64) int {
	for i, b := range bucketBounds {
		if seconds <= b {
			return i
		}
	}
	return len(bucketBounds) // +Inf
}

// escape makes a value safe inside a Prometheus label.
func escape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s)
}

// prometheus writes the metrics in the Prometheus text format (version 0.0.4).
func (k *Kernel) prometheus(w http.ResponseWriter, _ *http.Request) {
	snap := k.metrics.snapshot()
	keys := make([]string, 0, len(snap))
	for key := range snap {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var b strings.Builder
	b.WriteString("# HELP kernel_requests_total Operation calls by feature, operation and status.\n# TYPE kernel_requests_total counter\n")
	for _, key := range keys {
		s := snap[key]
		statuses := make([]int, 0, len(s.ByStatus))
		for st := range s.ByStatus {
			statuses = append(statuses, st)
		}
		sort.Ints(statuses)
		for _, st := range statuses {
			fmt.Fprintf(&b, "kernel_requests_total{feature=%q,op=%q,status=\"%d\"} %d\n", escape(s.feature), escape(s.op), st, s.ByStatus[st])
		}
	}
	b.WriteString("# HELP kernel_request_duration_seconds Time spent in an operation call.\n# TYPE kernel_request_duration_seconds histogram\n")
	for _, key := range keys {
		s := snap[key]
		var cum int64
		for i, bound := range bucketBounds {
			cum += s.buckets[i]
			fmt.Fprintf(&b, "kernel_request_duration_seconds_bucket{feature=%q,op=%q,le=\"%g\"} %d\n", escape(s.feature), escape(s.op), bound, cum)
		}
		cum += s.buckets[len(bucketBounds)]
		fmt.Fprintf(&b, "kernel_request_duration_seconds_bucket{feature=%q,op=%q,le=\"+Inf\"} %d\n", escape(s.feature), escape(s.op), cum)
		fmt.Fprintf(&b, "kernel_request_duration_seconds_sum{feature=%q,op=%q} %g\n", escape(s.feature), escape(s.op), float64(s.TotalMicros)/1e6)
		fmt.Fprintf(&b, "kernel_request_duration_seconds_count{feature=%q,op=%q} %d\n", escape(s.feature), escape(s.op), s.Calls)
	}
	b.WriteString("# HELP kernel_in_flight Requests running now.\n# TYPE kernel_in_flight gauge\n")
	fmt.Fprintf(&b, "kernel_in_flight %d\n", k.inFlight.Load())
	b.WriteString("# HELP kernel_rate_backend_failures_total Calls that could not reach the shared rate limit backend.\n# TYPE kernel_rate_backend_failures_total counter\n")
	fmt.Fprintf(&b, "kernel_rate_backend_failures_total %d\n", k.rateBackendFailures.Load())
	if k.breakers != nil {
		b.WriteString("# HELP kernel_circuit_state Circuit state per feature: 0 closed, 1 open, 2 half-open.\n# TYPE kernel_circuit_state gauge\n")
		states := k.breakers.states()
		names := make([]string, 0, len(states))
		for n := range states {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			fmt.Fprintf(&b, "kernel_circuit_state{feature=%q} %d\n", escape(n), states[n])
		}
	}
	k.scoped.writePrometheus(&b)
	for _, src := range k.metricSources {
		src.WritePrometheus(&b)
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = w.Write([]byte(b.String()))
}
