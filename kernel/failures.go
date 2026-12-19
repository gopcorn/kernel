// kernel/failures.go

package kernel

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// failureKeep is how many failed calls the kernel remembers. A ring: the
// oldest is dropped. It is a sample to look at, not a record to keep.
const failureKeep = 200

// failures holds the last failed calls. It keeps no request body and no error
// text, only facts the kernel already puts in its metrics and logs, so nothing
// private is stored here.
type failures struct {
	mu   sync.Mutex
	ring []failure
	next int
	full bool
}

type failure struct {
	Time          time.Time `json:"time"`
	Feature       string    `json:"feature"`
	Op            string    `json:"op"`
	Status        int       `json:"status"`
	Code          string    `json:"code,omitempty"`
	DurationMs    float64   `json:"duration_ms"`
	Caller        string    `json:"caller"` // anonymous, user or feature
	CallerFeature string    `json:"caller_feature,omitempty"`
	Tenant        string    `json:"tenant,omitempty"`
	RequestID     string    `json:"request_id,omitempty"`
}

func (f *failures) add(x failure) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ring == nil {
		f.ring = make([]failure, failureKeep)
	}
	f.ring[f.next] = x
	f.next = (f.next + 1) % failureKeep
	if f.next == 0 {
		f.full = true
	}
}

// list returns the kept failures, newest first, that match feature and op
// (empty matches all), at most limit.
func (f *failures) list(feature, op string, limit int) []failure {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := f.next
	if f.full {
		n = failureKeep
	}
	out := []failure{}
	for i := 1; i <= n && len(out) < limit; i++ {
		x := f.ring[(f.next-i+failureKeep)%failureKeep]
		if (feature == "" || x.Feature == feature) && (op == "" || x.Op == op) {
			out = append(out, x)
		}
	}
	return out
}

// noteFailure keeps a call that ended with status 500 or more.
func (k *Kernel) noteFailure(ctx context.Context, r sdk.Request, feature, op string, res sdk.Response, d time.Duration) {
	if res.Status < 500 || feature == "_unmatched" {
		return
	}
	caller := "anonymous"
	switch {
	case r.Caller.Kind == sdk.FromFeature:
		caller = "feature"
	case r.Caller.Subject != "":
		caller = "user"
	}
	f := failure{
		Time: k.now(), Feature: feature, Op: op, Status: res.Status, Code: errorCode(res.Body),
		DurationMs: float64(d.Microseconds()) / 1000, Caller: caller, CallerFeature: r.Caller.Feature,
		Tenant: r.Caller.Tenant, RequestID: RequestID(ctx),
	}
	k.failed.add(f)
	k.stream.publish("failure", f)
}

// GET /admin/failures?feature=&op=&limit=   Scope: read.
//
// The last failed calls (status 500 or more), newest first. No bodies, no error text.
func (k *Kernel) showFailures(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > failureKeep {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "limit must be 1 to " + strconv.Itoa(failureKeep)})
			return
		}
		limit = n
	}
	q := r.URL.Query()
	writeJSON(w, http.StatusOK, map[string]any{"keep": failureKeep, "failures": k.failed.list(q.Get("feature"), q.Get("op"), limit)})
}
