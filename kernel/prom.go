// kernel/prom.go

package kernel

import (
	"bytes"
	"fmt"
	"net/http"
	"runtime"
	"sort"
	"strings"
)

// defaultBuckets are the latency buckets, in seconds, of kernel_request_duration_seconds.
// WithLatencyBuckets changes them.
var defaultBuckets = []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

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
	b.WriteString("# HELP kernel_request_errors_total Failed calls (status 400 and up) by feature, operation, status and error code. A separate metric, so kernel_requests_total keeps its labels.\n# TYPE kernel_request_errors_total counter\n")
	for _, key := range keys {
		s := snap[key]
		codes := make([]string, 0, len(s.ByCode))
		for c := range s.ByCode {
			codes = append(codes, c)
		}
		sort.Strings(codes)
		for _, c := range codes {
			status, code, _ := strings.Cut(c, " ")
			fmt.Fprintf(&b, "kernel_request_errors_total{feature=%q,op=%q,status=%q,code=%q} %d\n", escape(s.feature), escape(s.op), status, escape(code), s.ByCode[c])
		}
	}
	b.WriteString("# HELP kernel_request_duration_seconds Time spent in an operation call.\n# TYPE kernel_request_duration_seconds histogram\n")
	for _, key := range keys {
		s := snap[key]
		var cum int64
		for i, bound := range k.metrics.bounds {
			cum += s.buckets[i]
			fmt.Fprintf(&b, "kernel_request_duration_seconds_bucket{feature=%q,op=%q,le=\"%g\"} %d\n", escape(s.feature), escape(s.op), bound, cum)
		}
		cum += s.buckets[len(k.metrics.bounds)]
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
	b.WriteString("# HELP kernel_feature_enabled 1 when the feature is switched on, 0 when it is off.\n# TYPE kernel_feature_enabled gauge\n")
	procs := map[string]bool{}
	for _, name := range k.featureNames() {
		on := 0
		if k.enabled(name) {
			on = 1
		}
		fmt.Fprintf(&b, "kernel_feature_enabled{feature=%q} %d\n", escape(name), on)
		if p := k.feature(name).meta["process"]; p != "" {
			procs[p] = true
		}
	}
	b.WriteString("# HELP kernel_feature_processes Features processes connected over the socket.\n# TYPE kernel_feature_processes gauge\n")
	fmt.Fprintf(&b, "kernel_feature_processes %d\n", len(procs))
	if k.build.version != "" || k.build.config != "" {
		b.WriteString("# HELP kernel_build_info Version of the binary and hash of its config; the value is always 1.\n# TYPE kernel_build_info gauge\n")
		fmt.Fprintf(&b, "kernel_build_info{version=%q,config_hash=%q,go_version=%q,instance=%q} 1\n", escape(k.build.version), escape(k.build.config), runtime.Version(), escape(k.instanceID))
	}
	k.scoped.writePrometheus(&b)
	k.calls.writePrometheus(&b)
	k.writeSources(&b)
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = w.Write([]byte(b.String()))
}

// writeSources appends the lines of every metrics source. A metric name that is
// already in the output (from the kernel or from an earlier source) is skipped
// in a later source, once logged, because two TYPE lines for one name make a
// scrape fail.
func (k *Kernel) writeSources(b *strings.Builder) {
	seen := declaredFamilies(b.String())
	for i, src := range k.metricSources {
		var buf bytes.Buffer
		src.WritePrometheus(&buf)
		out, dropped := dropFamilies(buf.String(), seen)
		b.WriteString(out)
		for _, name := range dropped {
			k.warnDuplicateMetric(i, name)
		}
	}
}

func (k *Kernel) warnDuplicateMetric(source int, name string) {
	k.dupMu.Lock()
	first := !k.dupWarned[name]
	if k.dupWarned == nil {
		k.dupWarned = map[string]bool{}
	}
	k.dupWarned[name] = true
	k.dupMu.Unlock()
	if first {
		k.log.Warn("a metrics source repeats a metric name that is already exposed; its lines are skipped", "metric", name, "source", source)
	}
}

// declaredFamilies returns the names that have a # TYPE line in text.
func declaredFamilies(text string) map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		if name, ok := typeLine(line); ok {
			out[name] = true
		}
	}
	return out
}

func typeLine(line string) (string, bool) {
	rest, ok := strings.CutPrefix(line, "# TYPE ")
	if !ok {
		return "", false
	}
	name, _, _ := strings.Cut(rest, " ")
	return name, name != ""
}

// dropFamilies removes the families of text whose name is in seen, and adds the
// names it keeps to seen. A family is its # HELP and # TYPE lines and the sample
// lines that follow, up to the next # HELP or # TYPE line of another name.
func dropFamilies(text string, seen map[string]bool) (string, []string) {
	var out strings.Builder
	var dropped []string
	skipping := false
	cur := ""
	for _, line := range strings.SplitAfter(text, "\n") {
		if line == "" {
			continue
		}
		trim := strings.TrimRight(line, "\n")
		if rest, ok := strings.CutPrefix(trim, "# HELP "); ok {
			name, _, _ := strings.Cut(rest, " ")
			if name != cur {
				cur = name
				skipping = seen[name]
				if skipping {
					dropped = append(dropped, name)
				}
			}
		} else if name, ok := typeLine(trim); ok {
			if name != cur {
				cur = name
				skipping = seen[name]
				if skipping {
					dropped = append(dropped, name)
				}
			}
			if !skipping {
				seen[name] = true
			}
		}
		if !skipping {
			out.WriteString(line)
		}
	}
	return out.String(), dropped
}
