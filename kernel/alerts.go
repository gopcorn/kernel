// kernel/alerts.go

package kernel

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// AlertRule is one condition the kernel watches. It fires when the value stays
// above Above for ForSeconds, and resolves when it does not.
//
// Metric is one of:
//
//	error_rate         percent of calls that ended with status 500 or more (a window with no calls does not count)
//	p95_seconds        the latency slot that holds the 95th percentile
//	server_errors      calls with status 500 or more, per second
//	circuit_open       the number of features whose circuit breaker is open
//
// Feature limits the first three to one feature; empty means all of them.
type AlertRule struct {
	Name       string  `json:"name"`
	Metric     string  `json:"metric"`
	Feature    string  `json:"feature,omitempty"`
	Above      float64 `json:"above"`
	ForSeconds int     `json:"for_seconds,omitempty"` // default 60, at least 10 (the sampling step)
}

// AlertEvent is what a notifier receives when a rule changes state.
type AlertEvent struct {
	Rule    AlertRule `json:"rule"`
	State   string    `json:"state"` // "firing" or "resolved"
	Value   float64   `json:"value"`
	Time    time.Time `json:"time"`
	Message string    `json:"message"`
}

// AlertState is one row of GET /admin/alerts.
type AlertState struct {
	Rule  AlertRule  `json:"rule"`
	State string     `json:"state"` // "ok", "firing" or "no data"
	Value *float64   `json:"value,omitempty"`
	Since *time.Time `json:"since,omitempty"` // when it began to fire
}

// ValidateAlertRules checks rules the way WithAlerts will use them.
func ValidateAlertRules(rules []AlertRule) error {
	seen := map[string]bool{}
	for i, r := range rules {
		if r.Name == "" {
			return fmt.Errorf("alert %d has no name", i+1)
		}
		if seen[r.Name] {
			return fmt.Errorf("alert %q is listed twice", r.Name)
		}
		seen[r.Name] = true
		switch r.Metric {
		case "error_rate", "p95_seconds", "server_errors", "circuit_open":
		default:
			return fmt.Errorf("alert %q: metric must be error_rate, p95_seconds, server_errors or circuit_open", r.Name)
		}
		if r.Metric == "circuit_open" && r.Feature != "" {
			return fmt.Errorf("alert %q: circuit_open counts all features; leave feature empty", r.Name)
		}
		if r.Above < 0 {
			return fmt.Errorf("alert %q: above must not be negative", r.Name)
		}
		if r.ForSeconds < 0 || r.ForSeconds > 3600 {
			return fmt.Errorf("alert %q: for_seconds must be 0 to 3600", r.Name)
		}
	}
	return nil
}

// WithAlerts makes the kernel check rules every ten seconds. notify is called
// from the sampler goroutine, once when a rule starts to fire and once when it
// resolves; it must not block for long. A nil notify only logs, audits and
// shows the state in GET /admin/alerts.
//
// Each instance checks its own numbers. With several instances each one
// notifies for itself.
func WithAlerts(rules []AlertRule, notify func(AlertEvent)) Option {
	return func(k *Kernel) {
		k.alerts.rules = rules
		k.alerts.notify = notify
	}
}

type alertSet struct {
	mu     sync.Mutex
	rules  []AlertRule
	notify func(AlertEvent)
	state  map[string]*alertRun
}

type alertRun struct {
	firing bool
	since  time.Time
	value  float64
	known  bool
}

// valueOf measures one rule now. ok is false when there is nothing to judge
// (too few samples, or no calls in the window).
func (k *Kernel) alertValue(r AlertRule, now time.Time) (value float64, over bool, ok bool) {
	if r.Metric == "circuit_open" {
		n := 0
		if k.breakers == nil { // breakers are not switched on
			return 0, false, true
		}
		for _, s := range k.breakers.states() {
			if s.String() == "open" {
				n++
			}
		}
		return float64(n), float64(n) > r.Above, true
	}
	window := r.ForSeconds
	if window < 10 {
		window = 60
	}
	pts := k.sampler().series(now, "15m", r.Feature).Points
	need := window / int(fineStep.Seconds())
	if need < 1 {
		need = 1
	}
	if len(pts) < need {
		return 0, false, false
	}
	pts = pts[len(pts)-need:]
	over = true
	for _, p := range pts {
		var v float64
		switch r.Metric {
		case "error_rate":
			if p.Rate <= 0 {
				return 0, false, false
			}
			v = 100 * p.Server / p.Rate
		case "server_errors":
			v = p.Server
		case "p95_seconds":
			if p.P95 == nil {
				return 0, false, false
			}
			v = *p.P95
		}
		value = v // the newest point ends up here
		if v <= r.Above {
			over = false
		}
	}
	return value, over, true
}

// checkAlerts runs after every sample.
func (k *Kernel) checkAlerts() {
	a := &k.alerts
	if len(a.rules) == 0 {
		return
	}
	now := k.now()
	var events []AlertEvent
	a.mu.Lock()
	if a.state == nil {
		a.state = map[string]*alertRun{}
	}
	for _, r := range a.rules {
		st := a.state[r.Name]
		if st == nil {
			st = &alertRun{}
			a.state[r.Name] = st
		}
		v, over, ok := k.alertValue(r, now)
		st.known = ok
		if !ok {
			continue
		}
		st.value = v
		switch {
		case over && !st.firing:
			st.firing, st.since = true, now
			events = append(events, AlertEvent{Rule: r, State: "firing", Value: v, Time: now, Message: describeAlert(r, v, "above")})
		case !over && st.firing:
			st.firing = false
			events = append(events, AlertEvent{Rule: r, State: "resolved", Value: v, Time: now, Message: describeAlert(r, v, "back under")})
		}
	}
	notify := a.notify
	a.mu.Unlock()
	for _, e := range events {
		k.log.Warn("alert "+e.State, "rule", e.Rule.Name, "metric", e.Rule.Metric, "value", e.Value, "limit", e.Rule.Above)
		k.audit(context.Background(), nil, AuditEvent{Actor: "kernel", Action: "alert." + e.State, Feature: e.Rule.Feature, Outcome: "ok",
			Detail: map[string]string{"rule": e.Rule.Name, "metric": e.Rule.Metric, "value": fmt.Sprintf("%g", e.Value)}})
		if notify != nil {
			notify(e)
		}
	}
}

func describeAlert(r AlertRule, v float64, word string) string {
	where := "all features"
	if r.Feature != "" {
		where = r.Feature
	}
	return fmt.Sprintf("%s: %s is %g, %s %g (%s)", r.Name, r.Metric, v, word, r.Above, where)
}

// GET /admin/alerts   Scope: read. Every rule and whether it is firing.
func (k *Kernel) showAlerts(w http.ResponseWriter, _ *http.Request) {
	a := &k.alerts
	a.mu.Lock()
	out := make([]AlertState, 0, len(a.rules))
	for _, r := range a.rules {
		s := AlertState{Rule: r, State: "no data"}
		if st := a.state[r.Name]; st != nil && st.known {
			v := st.value
			s.Value, s.State = &v, "ok"
			if st.firing {
				t := st.since
				s.Since, s.State = &t, "firing"
			}
		}
		out = append(out, s)
	}
	a.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"alerts": out})
}
