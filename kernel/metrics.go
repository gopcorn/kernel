// kernel/metrics.go

package kernel

import (
	"net/http"
	"sync"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// opStats is what the kernel counts for one operation.
type opStats struct {
	Calls        int64         `json:"calls"`
	ByStatus     map[int]int64 `json:"by_status"`
	TotalMicros  int64         `json:"total_micros"`
	SlowestMicro int64         `json:"slowest_micros"`

	feature, op string
	buckets     []int64 // one per bound, then +Inf; not cumulative
}

type metrics struct {
	mu     sync.Mutex
	ops    map[string]*opStats
	bounds []float64 // latency bucket bounds, in seconds, ascending
}

func newMetrics(bounds []float64) *metrics {
	if bounds == nil {
		bounds = defaultBuckets
	}
	return &metrics{ops: map[string]*opStats{}, bounds: bounds}
}

func (m *metrics) bucketIndex(seconds float64) int {
	for i, b := range m.bounds {
		if seconds <= b {
			return i
		}
	}
	return len(m.bounds) // +Inf
}

// metricKey names the operation a request is for. A request for something
// that does not exist is counted as "_unmatched": the name came from the
// caller, and counting it by name would let anyone grow this map for ever.
func (k *Kernel) metricKey(r sdk.Request) (key, feature, op string) {
	if e := k.feature(r.Feature); e != nil {
		if _, ok := e.ops[r.Op]; ok {
			return r.Feature + "." + r.Op, r.Feature, r.Op
		}
	}
	return "_unmatched", "_unmatched", "_unmatched"
}

func (m *metrics) record(key, feature, op string, status int, took time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.ops[key]
	if s == nil {
		s = &opStats{ByStatus: map[int]int64{}, feature: feature, op: op, buckets: make([]int64, len(m.bounds)+1)}
		m.ops[key] = s
	}
	us := took.Microseconds()
	s.Calls++
	s.buckets[m.bucketIndex(took.Seconds())]++
	s.ByStatus[status]++
	s.TotalMicros += us
	if us > s.SlowestMicro {
		s.SlowestMicro = us
	}
}

// snapshot copies the numbers so the caller can use them without the lock.
func (m *metrics) snapshot() map[string]opStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]opStats, len(m.ops))
	for key, s := range m.ops {
		c := *s
		c.ByStatus = map[int]int64{}
		c.buckets = append([]int64(nil), s.buckets...)
		for status, n := range s.ByStatus {
			c.ByStatus[status] = n
		}
		out[key] = c
	}
	return out
}

func (k *Kernel) showMetrics(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, k.metrics.snapshot())
}
