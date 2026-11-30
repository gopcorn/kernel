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
}

type metrics struct {
	mu  sync.Mutex
	ops map[string]*opStats
}

func newMetrics() *metrics { return &metrics{ops: map[string]*opStats{}} }

// metricKey names the operation a request is for. A request for something
// that does not exist is counted as "_unmatched": the name came from the
// caller, and counting it by name would let anyone grow this map for ever.
func (k *Kernel) metricKey(r sdk.Request) string {
	if e := k.features[r.Feature]; e != nil {
		if _, ok := e.ops[r.Op]; ok {
			return r.Feature + "." + r.Op
		}
	}
	return "_unmatched"
}

func (m *metrics) record(key string, status int, took time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.ops[key]
	if s == nil {
		s = &opStats{ByStatus: map[int]int64{}}
		m.ops[key] = s
	}
	us := took.Microseconds()
	s.Calls++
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
