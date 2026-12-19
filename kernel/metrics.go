// kernel/metrics.go

package kernel

import (
	"encoding/json"
	"net/http"
	"strconv"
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
	// ByCode counts failed calls (status 400 and up) by "status code", for
	// example "409 insufficient_funds". Each operation keeps at most
	// maxErrorCodes different codes; more are counted as "other".
	ByCode map[string]int64 `json:"by_code,omitempty"`
	// P50Seconds, P95Seconds and P99Seconds are the upper bound of the latency
	// bucket that holds that share of the calls. Above the largest bound they
	// are the largest bound, so they are a floor there. They are 0 with no calls.
	P50Seconds float64 `json:"p50_seconds,omitempty"`
	P95Seconds float64 `json:"p95_seconds,omitempty"`
	P99Seconds float64 `json:"p99_seconds,omitempty"`

	feature, op string
	buckets     []int64 // one per bound, then +Inf; not cumulative
}

// maxErrorCodes is how many different error codes one operation may count
// before the rest are counted as "other". A code comes from a handler, and a
// handler that puts an id in its code must not grow the metrics for ever.
const maxErrorCodes = 20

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

// record counts one call. code is the error code of a failed call, or "".
func (m *metrics) record(key, feature, op string, status int, took time.Duration, code string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.ops[key]
	if s == nil {
		s = &opStats{ByStatus: map[int]int64{}, ByCode: map[string]int64{}, feature: feature, op: op, buckets: make([]int64, len(m.bounds)+1)}
		m.ops[key] = s
	}
	us := took.Microseconds()
	s.Calls++
	s.buckets[m.bucketIndex(took.Seconds())]++
	s.ByStatus[status]++
	if status >= 400 {
		if code == "" {
			code = sdk.StatusCode(status)
		}
		name := strconv.Itoa(status) + " " + code
		if _, seen := s.ByCode[name]; !seen && len(s.ByCode) >= maxErrorCodes {
			name = strconv.Itoa(status) + " other"
		}
		s.ByCode[name]++
	}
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
		c.ByCode = map[string]int64{}
		for name, n := range s.ByCode {
			c.ByCode[name] = n
		}
		for _, q := range []struct {
			to *float64
			q  float64
		}{{&c.P50Seconds, 0.5}, {&c.P95Seconds, 0.95}, {&c.P99Seconds, 0.99}} {
			if v := slotQuantile(m.bounds, c.buckets, q.q); v != nil {
				*q.to = *v
			}
		}
		out[key] = c
	}
	return out
}

func (k *Kernel) showMetrics(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, k.metrics.snapshot())
}

// errorCode reads the code from the body of a failed call, in the shape that
// sdk.Fail writes: {"error":{"code":"..."}}. It returns "" for any other body.
func errorCode(body []byte) string {
	var b struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &b) != nil || len(b.Error.Code) > 64 {
		return ""
	}
	// Only plain characters: the code becomes a metric label.
	for _, r := range b.Error.Code {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.' || r == ':') {
			return "invalid_code"
		}
	}
	return b.Error.Code
}
