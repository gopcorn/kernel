// Package prometheus adds Go runtime and process metrics to the kernel's
// /metrics, using the Prometheus client library. It is a kernel.MetricsSource:
//
//	src := prometheus.New(prometheus.Options{Runtime: true})
//	kernel.New(kernel.WithMetrics(src))
//
// Other code can register its own collectors with src.Registry().
package prometheus

import (
	"io"

	prom "github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/common/expfmt"
)

// Options says what the source exposes.
type Options struct {
	// Runtime adds go_* (goroutines, memory, GC) and process_* (CPU, memory,
	// open files) metrics.
	Runtime bool
}

// Source is a kernel.MetricsSource that writes a Prometheus registry.
type Source struct {
	reg *prom.Registry
}

// New builds a source with its own registry.
func New(o Options) *Source {
	reg := prom.NewRegistry()
	if o.Runtime {
		reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	}
	return &Source{reg: reg}
}

// Registry is where other collectors are registered.
func (s *Source) Registry() *prom.Registry { return s.reg }

// WritePrometheus writes every metric in the text format.
func (s *Source) WritePrometheus(w io.Writer) {
	families, err := s.reg.Gather()
	if err != nil && len(families) == 0 {
		return
	}
	enc := expfmt.NewEncoder(w, expfmt.NewFormat(expfmt.TypeTextPlain))
	for _, f := range families {
		_ = enc.Encode(f)
	}
}
