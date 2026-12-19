// kernel/timeseries_test.go

package kernel

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

func TestRingKeepsTheNewestAndDropsTheOldest(t *testing.T) {
	r := newRing(3)
	for i := 1; i <= 5; i++ {
		r.add(tsSample{InFlight: int64(i)})
	}
	var got []int64
	for _, s := range r.all() {
		got = append(got, s.InFlight)
	}
	if fmt.Sprint(got) != "[3 4 5]" {
		t.Fatalf("got %v, want the last three in order", got)
	}
}

// bump adds calls to a feature through the real counters.
func bump(k *Kernel, feature, op string, status int, n int, took time.Duration, code string) {
	for i := 0; i < n; i++ {
		k.metrics.record(feature+"."+op, feature, op, status, took, code)
	}
}

func TestSeriesTurnsTotalsIntoRates(t *testing.T) {
	k := New(WithLogger(quiet))
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	s := k.sampler()

	s.take(base, k.metrics.snapshot(), 0)
	bump(k, "orders", "place", 200, 90, 8*time.Millisecond, "")
	bump(k, "orders", "place", 409, 10, 8*time.Millisecond, "insufficient_funds")
	bump(k, "wallet", "debit", 503, 5, 2*time.Second, "circuit_open")
	s.take(base.Add(10*time.Second), k.metrics.snapshot(), 3)

	all := s.series(base.Add(10*time.Second), "15m", "")
	if len(all.Points) != 1 {
		t.Fatalf("points: %+v", all.Points)
	}
	p := all.Points[0]
	if p.Rate != 10.5 || p.Client != 1 || p.Server != 0.5 || p.InFlight != 3 {
		t.Fatalf("rates: %+v", p)
	}
	if p.P50 == nil || *p.P50 != 0.01 {
		t.Fatalf("p50 should be the 10 ms bound, got %v", p.P50)
	}
	if p.P99 == nil || *p.P99 != 2.5 {
		t.Fatalf("p99 should be the 2.5 s bound, got %v", p.P99)
	}

	one := s.series(base.Add(10*time.Second), "15m", "orders")
	if one.Points[0].Rate != 10 || one.Points[0].Server != 0 {
		t.Fatalf("one feature: %+v", one.Points[0])
	}
	if none := s.series(base.Add(10*time.Second), "15m", "nope"); len(none.Points) != 1 || none.Points[0].Rate != 0 || none.Points[0].P95 != nil {
		t.Fatalf("an unknown feature has quiet points: %+v", none.Points)
	}
}

func TestSeriesRespectsRangeAndRings(t *testing.T) {
	k := New(WithLogger(quiet))
	s := k.sampler()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	// Two hours of samples, one every 10 s.
	for i := 0; i <= 720; i++ {
		bump(k, "a", "x", 200, 1, time.Millisecond, "")
		s.take(base.Add(time.Duration(i)*10*time.Second), k.metrics.snapshot(), 0)
	}
	now := base.Add(2 * time.Hour)
	if got := len(s.series(now, "15m", "").Points); got < 88 || got > 91 {
		t.Fatalf("15m should hold about 90 points, got %d", got)
	}
	if got := len(s.series(now, "1h", "").Points); got < 355 || got > 360 {
		t.Fatalf("1h should hold about 360 points, got %d", got)
	}
	six := s.series(now, "6h", "")
	if six.StepSeconds != 60 || len(six.Points) < 110 || len(six.Points) > 121 {
		t.Fatalf("6h uses the one-minute ring: step %d, %d points", six.StepSeconds, len(six.Points))
	}
	if six.Points[0].Rate < 0.09 || six.Points[0].Rate > 0.11 {
		t.Fatalf("one call every 10 s is 0.1 per second, got %v", six.Points[0].Rate)
	}
	if s.fine.full == false || len(s.fine.all()) != fineKeep {
		t.Fatalf("the fine ring must stop at %d samples, has %d", fineKeep, len(s.fine.all()))
	}
}

func TestSeriesSurvivesACounterThatStartsAgain(t *testing.T) {
	if got := delta(5, 100); got != 5 {
		t.Fatalf("a fallen counter has started again: want 5, got %d", got)
	}
	if got := delta(105, 100); got != 5 {
		t.Fatalf("got %d", got)
	}
}

func TestTimeSeriesEndpoint(t *testing.T) {
	k := New(WithLogger(quiet), WithAdminTokens(
		AdminToken{Name: "m", Token: "metrics-token-0123456789", Scopes: []string{"metrics"}},
		AdminToken{Name: "r", Token: "read-token-0123456789", Scopes: []string{"read"}}))
	k.add("echo", sdk.Op{Name: "say", Access: sdk.Public, Handle: ok})
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	k.sampleNow()
	bump(k, "echo", "say", 200, 20, time.Millisecond, "")
	time.Sleep(5 * time.Millisecond)
	k.sampleNow()

	res, body := do(t, "GET", srv.URL+"/admin/timeseries?range=1h&feature=echo", "metrics-token-0123456789", "")
	if res.StatusCode != 200 {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	var ts TimeSeries
	if err := json.Unmarshal([]byte(body), &ts); err != nil || ts.Range != "1h" || ts.Feature != "echo" || ts.StepSeconds != 10 || len(ts.Points) != 1 || ts.Since == 0 {
		t.Fatalf("%v %+v", err, ts)
	}
	if res, _ := do(t, "GET", srv.URL+"/admin/timeseries", "read-token-0123456789", ""); res.StatusCode != 403 {
		t.Fatalf("the read scope is not the metrics scope: %d", res.StatusCode)
	}
	if res, _ := do(t, "GET", srv.URL+"/admin/timeseries", "", ""); res.StatusCode != 401 {
		t.Fatalf("no token: %d", res.StatusCode)
	}
	if res, body := do(t, "GET", srv.URL+"/admin/timeseries?range=2d", "metrics-token-0123456789", ""); res.StatusCode != 400 || !strings.Contains(body, "range must be") {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	if res, body := do(t, "GET", srv.URL+"/admin/timeseries", "metrics-token-0123456789", ""); res.StatusCode != 200 || !strings.Contains(body, `"range":"15m"`) {
		t.Fatalf("the default range is 15m: %d %s", res.StatusCode, body)
	}
}

func TestStartTakesSamplesUntilStopped(t *testing.T) {
	k := New(WithLogger(quiet))
	k.add("echo", sdk.Op{Name: "say", Access: sdk.Public, Handle: ok})
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	if n := len(k.sampler().fine.all()); n != 1 {
		t.Fatalf("Start takes one sample at once, got %d", n)
	}
	_ = k.StopRunners(t.Context())
	k.stopSampler() // a second stop must be safe
}

func TestInfoHasUptimeAndTLS(t *testing.T) {
	k := New(WithLogger(quiet), WithAdminTokens(AdminToken{Name: "a", Token: "tok-0123456789abcdef", Scopes: []string{"read"}}),
		WithSecurityFacts(func() SecurityFacts { return SecurityFacts{TLS: true} }))
	k.startedAt = time.Now().Add(-90 * time.Second)
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	res, body := do(t, "GET", srv.URL+"/admin/info", "tok-0123456789abcdef", "")
	var got map[string]any
	if res.StatusCode != 200 || json.Unmarshal([]byte(body), &got) != nil {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	if up, _ := got["uptime_seconds"].(float64); up < 89 || up > 95 {
		t.Fatalf("uptime: %v", got["uptime_seconds"])
	}
	if got["tls"] != true || got["started_at"] == "" || got["go_version"] == nil {
		t.Fatalf("%v", got)
	}
}

func TestStorageStatusCarriesLatencyAndLag(t *testing.T) {
	lag := int64(41)
	k := New(WithLogger(quiet), WithAdminTokens(AdminToken{Name: "a", Token: "tok-0123456789abcdef", Scopes: []string{"read"}}),
		WithStorageInfo(func(context.Context) (StorageStatus, error) {
			return StorageStatus{Backends: []BackendStatus{
				{Kind: "postgres", Healthy: true, LatencyMs: 1.5},
				{Kind: "kafka", Healthy: true, ConsumerLag: &lag},
				{Kind: "redis", Healthy: true},
			}}, nil
		}))
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	_, body := do(t, "GET", srv.URL+"/admin/storage", "tok-0123456789abcdef", "")
	for _, want := range []string{`"latency_ms":1.5`, `"consumer_lag":41`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in %s", want, body)
		}
	}
	// A backend that cannot say leaves the field out, so the page can tell "0" from "unknown".
	if strings.Count(body, "consumer_lag") != 1 || strings.Count(body, "latency_ms") != 1 {
		t.Errorf("only the backends that know should have the fields: %s", body)
	}
}
