package temporal

import (
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	tclient "go.temporal.io/sdk/client"
)

// metrics is a client.MetricsHandler that keeps what the Temporal SDK reports
// and writes it in the Prometheus text format, with names starting with
// "temporal_". Counters stay counters, gauges stay gauges, and timers become
// a _seconds_sum and a _seconds_count (average latency is sum/count).
type metrics struct{ r *registry }

type registry struct {
	mu       sync.Mutex
	counters map[string]map[string]*float64 // name -> labels -> value
	gauges   map[string]map[string]*float64
	timerSum map[string]map[string]*float64
	timerCnt map[string]map[string]*float64
}

func newRegistry() *registry {
	return &registry{counters: map[string]map[string]*float64{}, gauges: map[string]map[string]*float64{},
		timerSum: map[string]map[string]*float64{}, timerCnt: map[string]map[string]*float64{}}
}

var bad = regexp.MustCompile(`[^a-zA-Z0-9_]`)

func promName(n string) string {
	return "temporal_" + strings.TrimPrefix(bad.ReplaceAllString(n, "_"), "temporal_")
}

func labelKey(tags map[string]string) string {
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%s=%q", bad.ReplaceAllString(k, "_"), tags[k])
	}
	return b.String()
}

func (r *registry) cell(m map[string]map[string]*float64, name string, tags map[string]string) *float64 {
	name = promName(name)
	if m[name] == nil {
		m[name] = map[string]*float64{}
	}
	k := labelKey(tags)
	if m[name][k] == nil {
		m[name][k] = new(float64)
	}
	return m[name][k]
}

type handler struct {
	r    *registry
	tags map[string]string
}

func (h handler) WithTags(t map[string]string) tclient.MetricsHandler {
	merged := make(map[string]string, len(h.tags)+len(t))
	for k, v := range h.tags {
		merged[k] = v
	}
	for k, v := range t {
		merged[k] = v
	}
	return handler{h.r, merged}
}

type counter struct {
	h    handler
	name string
}

func (c counter) Inc(d int64) {
	c.h.r.mu.Lock()
	*c.h.r.cell(c.h.r.counters, c.name, c.h.tags) += float64(d)
	c.h.r.mu.Unlock()
}

type gauge struct {
	h    handler
	name string
}

func (g gauge) Update(v float64) {
	g.h.r.mu.Lock()
	*g.h.r.cell(g.h.r.gauges, g.name, g.h.tags) = v
	g.h.r.mu.Unlock()
}

type timer struct {
	h    handler
	name string
}

func (t timer) Record(d time.Duration) {
	t.h.r.mu.Lock()
	*t.h.r.cell(t.h.r.timerSum, t.name, t.h.tags) += d.Seconds()
	*t.h.r.cell(t.h.r.timerCnt, t.name, t.h.tags)++
	t.h.r.mu.Unlock()
}

func (h handler) Counter(name string) tclient.MetricsCounter { return counter{h, name} }
func (h handler) Gauge(name string) tclient.MetricsGauge     { return gauge{h, name} }
func (h handler) Timer(name string) tclient.MetricsTimer     { return timer{h, name} }

// WritePrometheus makes the engine a kernel.MetricsSource.
func (r *registry) WritePrometheus(w io.Writer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	emit := func(m map[string]map[string]*float64, typ, suffix, help string) {
		names := make([]string, 0, len(m))
		for n := range m {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			full := n + suffix
			fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", full, help, full, typ)
			keys := make([]string, 0, len(m[n]))
			for k := range m[n] {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				v := *m[n][k]
				if math.IsNaN(v) || math.IsInf(v, 0) {
					continue
				}
				if k == "" {
					fmt.Fprintf(w, "%s %g\n", full, v)
				} else {
					fmt.Fprintf(w, "%s{%s} %g\n", full, k, v)
				}
			}
		}
	}
	counters := map[string]map[string]*float64{}
	for n, v := range r.counters {
		if !strings.HasSuffix(n, "_total") {
			n += "_total"
		}
		counters[n] = v
	}
	emit(counters, "counter", "", "Counter reported by the Temporal SDK.")
	emit(r.gauges, "gauge", "", "Gauge reported by the Temporal SDK.")
	emit(r.timerSum, "counter", "_seconds_total", "Total time reported by a Temporal SDK timer.")
	emit(r.timerCnt, "counter", "_recordings_total", "Number of recordings of a Temporal SDK timer.")
}
