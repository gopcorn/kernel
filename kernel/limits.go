// kernel/limits.go

package kernel

import (
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strconv"
	"time"
)

func (k *Kernel) timeoutDur() time.Duration { return time.Duration(k.timeoutNs.Load()) }

// LimitsInfo is what GET /admin/limits returns and PUT /admin/limits accepts.
// A field that is nil in a PUT stays as it is.
type LimitsInfo struct {
	TimeoutMillis *int64         `json:"timeout_ms,omitempty"`
	MaxInFlight   *int64         `json:"max_in_flight,omitempty"` // 0 means no limit
	InFlight      *int64         `json:"in_flight,omitempty"`     // read only
	RateLimit     *RateLimitInfo `json:"rate_limit,omitempty"`
}

// RateLimitInfo is the default rule and the rules of named operations. A
// per-second rate of 0 and no operations mean no rate limit.
type RateLimitInfo struct {
	PerSecond float64                 `json:"per_second"`
	Burst     int                     `json:"burst"`
	Ops       map[string]RateRuleInfo `json:"ops,omitempty"`
}

// RuleInfo is one rate limit rule as GET /admin/limits shows it.
type RateRuleInfo struct {
	PerSecond float64 `json:"per_second"`
	Burst     int     `json:"burst"`
}

// limits are bounded, so a mistake in the dashboard cannot make the kernel
// refuse everything for ever or wait for ever.
const (
	minTimeout = 100 * time.Millisecond
	maxTimeout = 5 * time.Minute
)

func (k *Kernel) currentLimits() LimitsInfo {
	ms, max, in := k.timeoutDur().Milliseconds(), k.maxInFlight.Load(), k.inFlight.Load()
	out := LimitsInfo{TimeoutMillis: &ms, MaxInFlight: &max, InFlight: &in}
	if l := k.limiter.Load(); l != nil {
		ri := &RateLimitInfo{PerSecond: l.limits.Default.PerSecond, Burst: l.limits.Default.Burst}
		if len(l.limits.Ops) > 0 {
			ri.Ops = map[string]RateRuleInfo{}
			for n, r := range l.limits.Ops {
				ri.Ops[n] = RateRuleInfo{PerSecond: r.PerSecond, Burst: r.Burst}
			}
		}
		out.RateLimit = ri
	}
	return out
}

// GET /admin/limits
func (k *Kernel) showLimits(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, k.currentLimits())
}

// PUT /admin/limits changes the limits while the kernel runs. The change is
// not saved: after a restart the settings of the kernel apply again. Each
// change is audited with the old and the new value.
func (k *Kernel) setLimits(w http.ResponseWriter, r *http.Request) {
	var in LimitsInfo
	if !readJSON(w, r, &in) {
		return
	}
	// Check everything first, so a bad field changes nothing.
	if in.TimeoutMillis != nil {
		if d := time.Duration(*in.TimeoutMillis) * time.Millisecond; d < minTimeout || d > maxTimeout {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "timeout_ms must be from 100 to 300000"})
			return
		}
	}
	if in.MaxInFlight != nil && *in.MaxInFlight < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "max_in_flight cannot be negative"})
		return
	}
	var newLimiter *limiter
	clearLimiter := false
	if rl := in.RateLimit; rl != nil {
		rules := RateLimits{Default: RateRule{PerSecond: rl.PerSecond, Burst: rl.Burst}, Ops: map[string]RateRule{}}
		if rl.PerSecond < 0 || rl.Burst < 0 || (rl.PerSecond > 0 && rl.Burst < 1) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "per_second must be 0 or more, and burst 1 or more when per_second is set"})
			return
		}
		names := make([]string, 0, len(rl.Ops))
		for n := range rl.Ops {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			o := rl.Ops[n]
			if o.PerSecond <= 0 || o.Burst < 1 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "rate limit of " + n + ": per_second and burst must be positive"})
				return
			}
			rules.Ops[n] = RateRule{PerSecond: o.PerSecond, Burst: o.Burst}
		}
		if rl.PerSecond == 0 && len(rl.Ops) == 0 {
			clearLimiter = true
		} else {
			newLimiter = newLimiter0(rules, k)
		}
	}
	old := k.currentLimits()
	detail := map[string]string{}
	if in.TimeoutMillis != nil {
		k.timeoutNs.Store(int64(time.Duration(*in.TimeoutMillis) * time.Millisecond))
		detail["timeout_ms"] = itoa(*old.TimeoutMillis) + " -> " + itoa(*in.TimeoutMillis)
	}
	if in.MaxInFlight != nil {
		k.maxInFlight.Store(*in.MaxInFlight)
		detail["max_in_flight"] = itoa(*old.MaxInFlight) + " -> " + itoa(*in.MaxInFlight)
	}
	if newLimiter != nil {
		k.limiter.Store(newLimiter)
		detail["rate_limit"] = "changed"
	} else if clearLimiter {
		k.limiter.Store(nil)
		detail["rate_limit"] = "removed"
	}
	k.audit(r.Context(), r, AuditEvent{Action: "limits.set", Outcome: "ok", Detail: detail})
	writeJSON(w, http.StatusOK, k.currentLimits())
}

// readJSON decodes a small JSON body of an admin request. It answers 400 and
// returns false when the body is not valid.
func readJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "the body is not valid: " + err.Error()})
		return false
	}
	return true
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
