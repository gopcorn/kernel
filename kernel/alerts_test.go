// kernel/alerts_test.go

package kernel

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

func TestAlertFiresAfterTheWindowAndResolves(t *testing.T) {
	var got []AlertEvent
	rule := AlertRule{Name: "orders-errors", Metric: "error_rate", Feature: "orders", Above: 5, ForSeconds: 30}
	k := New(WithLogger(quiet), WithAlerts([]AlertRule{rule}, func(e AlertEvent) { got = append(got, e) }))
	clock := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	k.now = func() time.Time { return clock }
	k.sampleNow() // the first sample is the baseline

	step := func(ok, bad int) {
		clock = clock.Add(10 * time.Second)
		bump(k, "orders", "place", 200, ok, time.Millisecond, "")
		bump(k, "orders", "place", 500, bad, time.Millisecond, "boom")
		k.sampleNow()
	}
	step(90, 10) // 10% errors, but only one point of the three needed
	step(90, 10)
	if len(got) != 0 {
		t.Fatalf("fired too early: %+v", got)
	}
	step(90, 10)
	if len(got) != 1 || got[0].State != "firing" || got[0].Rule.Name != "orders-errors" {
		t.Fatalf("events = %+v, want one firing", got)
	}
	step(90, 10) // still bad: no second event
	if len(got) != 1 {
		t.Fatalf("fired again: %+v", got)
	}
	step(100, 0)
	step(100, 0)
	step(100, 0)
	if len(got) != 2 || got[1].State != "resolved" {
		t.Fatalf("events = %+v, want a resolve", got)
	}
}

func TestAlertIgnoresWindowsWithNoCalls(t *testing.T) {
	var got []AlertEvent
	k := New(WithLogger(quiet), WithAlerts([]AlertRule{{Name: "e", Metric: "error_rate", Above: 1, ForSeconds: 10}}, func(e AlertEvent) { got = append(got, e) }))
	clock := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	k.now = func() time.Time { return clock }
	k.sampleNow()
	for i := 0; i < 5; i++ {
		clock = clock.Add(10 * time.Second)
		k.sampleNow()
	}
	if len(got) != 0 {
		t.Errorf("an idle kernel fired: %+v", got)
	}
}

func TestAlertCircuitOpenAndEndpoint(t *testing.T) {
	k := New(WithLogger(quiet),
		WithAdminTokens(AdminToken{Name: "admin", Token: "s3cret", Scopes: []string{"*"}}),
		WithAlerts([]AlertRule{{Name: "breaker", Metric: "circuit_open", Above: 0}}, nil))
	k.add("pay", sdk.Op{Name: "x", Access: sdk.Public, Handle: ok})
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	k.sampleNow()
	_, body := do(t, "GET", srv.URL+"/admin/alerts", "s3cret", "")
	if !strings.Contains(body, `"name":"breaker"`) || !strings.Contains(body, `"state":"ok"`) {
		t.Errorf("alerts = %s", body)
	}
	if res, _ := do(t, "GET", srv.URL+"/admin/alerts", "", ""); res.StatusCode != 401 {
		t.Errorf("no token: %d", res.StatusCode)
	}
}

func TestValidateAlertRules(t *testing.T) {
	good := AlertRule{Name: "a", Metric: "p95_seconds", Above: 1}
	if err := ValidateAlertRules([]AlertRule{good}); err != nil {
		t.Fatal(err)
	}
	for name, rules := range map[string][]AlertRule{
		"no name":      {{Metric: "error_rate"}},
		"twice":        {good, good},
		"bad metric":   {{Name: "x", Metric: "cpu"}},
		"negative":     {{Name: "x", Metric: "error_rate", Above: -1}},
		"too long":     {{Name: "x", Metric: "error_rate", ForSeconds: 99999}},
		"feature+open": {{Name: "x", Metric: "circuit_open", Feature: "pay"}},
	} {
		if ValidateAlertRules(rules) == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}
