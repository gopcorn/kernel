// kernel/callgraph.go

package kernel

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// maxCallEdges bounds the call graph. A caller cannot make it grow without
// limit: only calls between registered features and real operations count.
const maxCallEdges = 1000

// callGraph counts calls from one feature to an operation of another, so an
// operator can see who depends on what, and where in a chain a failure sits.
type callGraph struct {
	mu    sync.Mutex
	edges map[callEdge]*edgeStat
}

type callEdge struct{ from, feature, op string }

type edgeStat struct {
	OK, ClientErr, ServerErr int64
	Seconds                  float64
}

// note records one finished call from a feature. Calls from outside, and calls
// to something that does not exist, are not counted.
func (k *Kernel) noteCall(r sdk.Request, status int, d time.Duration) {
	if r.Caller.Kind != sdk.FromFeature || r.Caller.Feature == "" {
		return
	}
	if k.feature(r.Caller.Feature) == nil {
		return
	}
	e := k.feature(r.Feature)
	if e == nil {
		return
	}
	if _, ok := e.ops[r.Op]; !ok {
		return
	}
	key := callEdge{r.Caller.Feature, r.Feature, r.Op}
	g := &k.calls
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.edges == nil {
		g.edges = map[callEdge]*edgeStat{}
	}
	s := g.edges[key]
	if s == nil {
		if len(g.edges) >= maxCallEdges {
			return
		}
		s = &edgeStat{}
		g.edges[key] = s
	}
	switch {
	case status >= 500:
		s.ServerErr++
	case status >= 400:
		s.ClientErr++
	default:
		s.OK++
	}
	s.Seconds += d.Seconds()
}

// callEdgeJSON is one row of GET /admin/calls.
type callEdgeJSON struct {
	From         string  `json:"from"`
	Feature      string  `json:"feature"`
	Op           string  `json:"op"`
	Calls        int64   `json:"calls"`
	ClientErrors int64   `json:"client_errors"`
	ServerErrors int64   `json:"server_errors"`
	MeanSeconds  float64 `json:"mean_seconds"`
}

func (g *callGraph) snapshot() []callEdgeJSON {
	g.mu.Lock()
	out := make([]callEdgeJSON, 0, len(g.edges))
	for e, s := range g.edges {
		n := s.OK + s.ClientErr + s.ServerErr
		row := callEdgeJSON{From: e.from, Feature: e.feature, Op: e.op, Calls: n, ClientErrors: s.ClientErr, ServerErrors: s.ServerErr}
		if n > 0 {
			row.MeanSeconds = s.Seconds / float64(n)
		}
		out = append(out, row)
	}
	g.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.From != b.From {
			return a.From < b.From
		}
		if a.Feature != b.Feature {
			return a.Feature < b.Feature
		}
		return a.Op < b.Op
	})
	return out
}

// GET /admin/calls: who calls whom, since the kernel started. Scope: read.
func (k *Kernel) showCalls(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"edges": k.calls.snapshot(), "max_edges": maxCallEdges})
}

// writePrometheus writes kernel_feature_calls_total and the matching seconds.
func (g *callGraph) writePrometheus(b *strings.Builder) {
	rows := g.snapshot()
	g.mu.Lock()
	sums := make(map[callEdge]edgeStat, len(g.edges))
	for e, s := range g.edges {
		sums[e] = *s
	}
	g.mu.Unlock()
	b.WriteString("# HELP kernel_feature_calls_total Calls from one feature to an operation of another, by result class.\n# TYPE kernel_feature_calls_total counter\n")
	for _, r := range rows {
		s := sums[callEdge{r.From, r.Feature, r.Op}]
		for _, c := range []struct {
			class string
			n     int64
		}{{"2xx", s.OK}, {"4xx", s.ClientErr}, {"5xx", s.ServerErr}} {
			if c.n > 0 {
				fmt.Fprintf(b, "kernel_feature_calls_total{from=%q,feature=%q,op=%q,class=%q} %d\n", escape(r.From), escape(r.Feature), escape(r.Op), c.class, c.n)
			}
		}
	}
	b.WriteString("# HELP kernel_feature_call_seconds_sum Time spent in calls from one feature to another.\n# TYPE kernel_feature_call_seconds_sum counter\n")
	for _, r := range rows {
		s := sums[callEdge{r.From, r.Feature, r.Op}]
		fmt.Fprintf(b, "kernel_feature_call_seconds_sum{from=%q,feature=%q,op=%q} %g\n", escape(r.From), escape(r.Feature), escape(r.Op), s.Seconds)
	}
}
