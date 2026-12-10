// kernel/ops_test.go

package kernel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// clock is a fake clock tests move by hand.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Unix(1_800_000_000, 0)} }
func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}
func (c *clock) advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func postOp(h http.Handler, path, remote, auth string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader("{}"))
	r.RemoteAddr = remote
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// ---- rate limiting --------------------------------------------------------

func TestRateLimitPerCallerAndOperation(t *testing.T) {
	clk := newClock()
	k := New(WithLogger(quiet), WithRateLimits(RateLimits{
		Default: RateRule{PerSecond: 1, Burst: 3},
		Ops:     map[string]RateRule{"echo.slow": {PerSecond: 0.5, Burst: 1}},
	}))
	k.now = clk.now
	k.add("echo",
		sdk.Op{Name: "say", Access: sdk.Public, Handle: ok},
		sdk.Op{Name: "slow", Access: sdk.Public, Handle: ok},
	)
	h := k.Handler()

	// the burst of 3 passes, the 4th is refused with Retry-After
	for i := 0; i < 3; i++ {
		if w := postOp(h, "/v1/echo/say", "1.1.1.1:5000", ""); w.Code != 200 {
			t.Fatalf("request %d: %d", i, w.Code)
		}
	}
	w := postOp(h, "/v1/echo/say", "1.1.1.1:5001", "") // same address, new port: same caller
	if w.Code != 429 || w.Header().Get("Retry-After") == "" || !strings.Contains(w.Body.String(), "rate_limited") {
		t.Fatalf("over the limit: %d %q retry=%q", w.Code, w.Body.String(), w.Header().Get("Retry-After"))
	}
	// another caller is unaffected
	if w := postOp(h, "/v1/echo/say", "2.2.2.2:1", ""); w.Code != 200 {
		t.Fatalf("a different caller was limited: %d", w.Code)
	}
	// another operation has its own bucket and its own rule
	if w := postOp(h, "/v1/echo/slow", "1.1.1.1:1", ""); w.Code != 200 {
		t.Fatalf("a different op shares the bucket: %d", w.Code)
	}
	if w := postOp(h, "/v1/echo/slow", "1.1.1.1:1", ""); w.Code != 429 {
		t.Fatalf("the per-op rule (burst 1) was not applied: %d", w.Code)
	}
	// the bucket refills with time
	clk.advance(2 * time.Second)
	if w := postOp(h, "/v1/echo/say", "1.1.1.1:1", ""); w.Code != 200 {
		t.Fatalf("tokens did not come back: %d", w.Code)
	}
}

func TestRateLimitKeysSignedInCallersBySubject(t *testing.T) {
	k := New(WithLogger(quiet),
		WithRateLimits(RateLimits{Default: RateRule{PerSecond: 1, Burst: 1}}),
		WithAuthenticate(func(r *http.Request) sdk.Caller {
			if u := r.Header.Get("X-User"); u != "" {
				return sdk.Caller{Kind: sdk.EndUser, Subject: u}
			}
			return sdk.Caller{}
		}))
	k.now = newClock().now
	k.add("echo", sdk.Op{Name: "say", Access: sdk.Public, Handle: ok})
	h := k.Handler()

	call := func(user, addr string) int {
		r := httptest.NewRequest("POST", "/v1/echo/say", strings.NewReader("{}"))
		r.RemoteAddr = addr
		r.Header.Set("X-User", user)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if call("alice", "9.9.9.9:1") != 200 || call("alice", "8.8.8.8:1") != 429 {
		t.Fatal("alice must be limited by her subject, whatever address she comes from")
	}
	if call("bob", "9.9.9.9:1") != 200 {
		t.Fatal("bob shares an address with alice but is a different caller")
	}
}

func TestRateLimitedRequestsAreCountedAndNeverRun(t *testing.T) {
	ran := 0
	k := New(WithLogger(quiet), WithRateLimits(RateLimits{Default: RateRule{PerSecond: 1, Burst: 1}}))
	k.now = newClock().now
	k.add("echo", sdk.Op{Name: "say", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response {
		ran++
		return sdk.Response{Status: 200}
	}})
	h := k.Handler()
	for i := 0; i < 5; i++ {
		postOp(h, "/v1/echo/say", "1.1.1.1:1", "")
	}
	if ran != 1 {
		t.Fatalf("handler ran %d times, want 1", ran)
	}
	if got := k.metrics.snapshot()["echo.say"].ByStatus[429]; got != 4 {
		t.Fatalf("429 count = %d, want 4", got)
	}
}

// ---- circuit breaker ------------------------------------------------------

func TestCircuitOpensThenProbesThenCloses(t *testing.T) {
	clk := newClock()
	failing := true
	calls := 0
	k := New(WithLogger(quiet), WithCircuitBreaker(CircuitBreaker{Window: 10, MinRequests: 5, FailureRatio: 0.5, Cooldown: 30 * time.Second}))
	k.now = clk.now
	k.add("pay", sdk.Op{Name: "charge", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response {
		calls++
		if failing {
			return sdk.Fail(500, "internal", "down")
		}
		return sdk.Response{Status: 200}
	}})
	call := func() sdk.Response {
		return k.Dispatch(context.Background(), sdk.Request{Feature: "pay", Op: "charge"})
	}

	for i := 0; i < 5; i++ {
		if r := call(); r.Status != 500 {
			t.Fatalf("call %d: %d", i, r.Status)
		}
	}
	callsBefore := calls
	for i := 0; i < 20; i++ {
		if r := call(); r.Status != 503 || !strings.Contains(string(r.Body), "circuit_open") {
			t.Fatalf("an open circuit must answer 503 circuit_open, got %d %s", r.Status, r.Body)
		}
	}
	if calls != callsBefore {
		t.Fatalf("handler ran %d more times while the circuit was open", calls-callsBefore)
	}
	if k.breakers.states()["pay"] != circuitOpen {
		t.Fatal("state should be open")
	}

	// after the cooldown one probe goes through; it fails, so the circuit reopens
	clk.advance(31 * time.Second)
	if r := call(); r.Status != 500 {
		t.Fatalf("the probe should reach the handler: %d", r.Status)
	}
	if r := call(); r.Status != 503 {
		t.Fatalf("a failed probe must reopen the circuit: %d", r.Status)
	}

	// the feature recovers: the next probe succeeds and the circuit closes
	failing = false
	clk.advance(31 * time.Second)
	if r := call(); r.Status != 200 {
		t.Fatalf("recovery probe: %d", r.Status)
	}
	for i := 0; i < 5; i++ {
		if r := call(); r.Status != 200 {
			t.Fatalf("after recovery call %d: %d", i, r.Status)
		}
	}
	if k.breakers.states()["pay"] != circuitClosed {
		t.Fatal("state should be closed")
	}
}

func TestCircuitIgnoresClientErrorsAndIsPerFeature(t *testing.T) {
	k := New(WithLogger(quiet), WithCircuitBreaker(CircuitBreaker{Window: 10, MinRequests: 5, Cooldown: time.Minute}))
	k.now = newClock().now
	k.add("a", sdk.Op{Name: "x", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response {
		return sdk.Fail(422, "invalid", "bad input")
	}})
	k.add("b", sdk.Op{Name: "x", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response {
		return sdk.Fail(500, "internal", "down")
	}})
	for i := 0; i < 30; i++ {
		if r := k.Dispatch(context.Background(), sdk.Request{Feature: "a", Op: "x"}); r.Status != 422 {
			t.Fatalf("4xx must never open a circuit: %d", r.Status)
		}
		k.Dispatch(context.Background(), sdk.Request{Feature: "b", Op: "x"})
	}
	if r := k.Dispatch(context.Background(), sdk.Request{Feature: "b", Op: "x"}); r.Status != 503 {
		t.Fatalf("feature b should be open: %d", r.Status)
	}
	if r := k.Dispatch(context.Background(), sdk.Request{Feature: "a", Op: "x"}); r.Status != 422 {
		t.Fatalf("feature a must be unaffected by b's circuit: %d", r.Status)
	}
}

func TestOpenCircuitSetsRetryAfter(t *testing.T) {
	k := New(WithLogger(quiet), WithCircuitBreaker(CircuitBreaker{Window: 4, MinRequests: 2, Cooldown: 45 * time.Second}))
	k.now = newClock().now
	k.add("b", sdk.Op{Name: "x", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response {
		return sdk.Fail(500, "internal", "down")
	}})
	h := k.Handler()
	for i := 0; i < 3; i++ {
		postOp(h, "/v1/b/x", "1.1.1.1:1", "")
	}
	w := postOp(h, "/v1/b/x", "1.1.1.1:1", "")
	if w.Code != 503 || w.Header().Get("Retry-After") != "46" {
		t.Fatalf("%d retry-after=%q", w.Code, w.Header().Get("Retry-After"))
	}
}

// ---- admin scopes and audit ----------------------------------------------

type recorder struct {
	mu     sync.Mutex
	events []AuditEvent
}

func (r *recorder) Record(_ context.Context, e AuditEvent) {
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
}
func (r *recorder) all() []AuditEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]AuditEvent(nil), r.events...)
}

func TestAdminScopes(t *testing.T) {
	rec := &recorder{}
	k := New(WithLogger(quiet), WithAuditSink(rec), WithAdminTokens(
		AdminToken{Name: "reader", Token: "r", Scopes: []string{"read"}},
		AdminToken{Name: "ops", Token: "o", Scopes: []string{"read", "metrics", "flags:write"}},
		AdminToken{Name: "echo-only", Token: "e", Scopes: []string{"flags:write:echo"}},
		AdminToken{Name: "unset", Token: "", Scopes: []string{"*"}}, // an empty token never matches
	))
	k.add("echo", sdk.Op{Name: "say", Access: sdk.Public, Handle: ok})
	k.add("wallet", sdk.Op{Name: "pay", Access: sdk.Public, Handle: ok})
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()

	type tc struct {
		name, method, path, token, body string
		want                            int
	}
	for _, c := range []tc{
		{"reader lists", "GET", "/admin/features", "r", "", 200},
		{"reader cannot read metrics", "GET", "/admin/metrics", "r", "", 403},
		{"reader cannot flip", "PUT", "/admin/features/echo", "r", `{"enabled":false}`, 403},
		{"ops flips", "PUT", "/admin/features/wallet", "o", `{"enabled":false}`, 200},
		{"ops reads metrics", "GET", "/admin/metrics", "o", "", 200},
		{"ops reads prometheus", "GET", "/metrics", "o", "", 200},
		{"echo-only flips echo", "PUT", "/admin/features/echo", "e", `{"enabled":false}`, 200},
		{"echo-only cannot flip wallet", "PUT", "/admin/features/wallet", "e", `{"enabled":true}`, 403},
		{"echo-only cannot list", "GET", "/admin/features", "e", "", 403},
		{"unknown token", "GET", "/admin/features", "nope", "", 401},
		{"no token", "GET", "/admin/features", "", "", 401},
		{"empty configured token never matches", "GET", "/admin/features", "", "", 401},
	} {
		if res, _ := do(t, c.method, srv.URL+c.path, c.token, c.body); res.StatusCode != c.want {
			t.Errorf("%s: status %d, want %d", c.name, res.StatusCode, c.want)
		}
	}

	var sets, denied int
	for _, e := range rec.all() {
		switch {
		case e.Action == "flag.set" && e.Outcome == "ok":
			sets++
			if e.Actor == "" || e.Feature == "" || e.Detail["to"] != "false" || e.Detail["from"] != "true" {
				t.Errorf("incomplete audit event: %+v", e)
			}
		case e.Action == "admin.denied":
			denied++
			for _, v := range e.Detail {
				if strings.Contains(v, "r") && v == "r" {
					t.Error("a token leaked into the audit log")
				}
			}
		}
	}
	if sets != 2 {
		t.Errorf("audited flag changes = %d, want 2", sets)
	}
	if denied < 6 {
		t.Errorf("audited denials = %d, want at least 6", denied)
	}
	for _, e := range rec.all() {
		if e.Action == "flag.set" && e.Actor != "ops" && e.Actor != "echo-only" {
			t.Errorf("flag change attributed to %q", e.Actor)
		}
	}
}

func TestSingleAdminTokenStillHasFullAccess(t *testing.T) {
	k := New(WithLogger(quiet), WithAdminTokens(AdminToken{Name: "admin", Token: "s3cret", Scopes: []string{"*"}}))
	k.add("echo", sdk.Op{Name: "say", Access: sdk.Public, Handle: ok})
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	for _, p := range []string{"/admin/features", "/admin/catalog", "/admin/metrics", "/metrics"} {
		if res, _ := do(t, "GET", srv.URL+p, "s3cret", ""); res.StatusCode != 200 {
			t.Errorf("%s: %d", p, res.StatusCode)
		}
	}
}

// ---- health, drain, metrics ----------------------------------------------

func TestHealthReadinessAndDrain(t *testing.T) {
	var dbUp = true
	var mu sync.Mutex
	k := New(WithLogger(quiet), WithReadinessCheck("db", func(context.Context) error {
		mu.Lock()
		defer mu.Unlock()
		if !dbUp {
			return context.DeadlineExceeded
		}
		return nil
	}))
	k.add("echo", sdk.Op{Name: "say", Access: sdk.Public, Handle: ok})
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	code := func(p string) int { res, _ := do(t, "GET", srv.URL+p, "", ""); return res.StatusCode }

	if code("/healthz") != 200 {
		t.Fatal("liveness must be up")
	}
	if code("/readyz") != 503 {
		t.Fatal("not ready before Start")
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	if code("/readyz") != 200 {
		t.Fatal("ready after Start")
	}
	mu.Lock()
	dbUp = false
	mu.Unlock()
	res, body := do(t, "GET", srv.URL+"/readyz", "", "")
	if res.StatusCode != 503 || !strings.Contains(body, `"db"`) {
		t.Fatalf("a failing dependency must make it not ready and name it: %d %s", res.StatusCode, body)
	}
	if code("/healthz") != 200 {
		t.Fatal("a failing dependency must not fail liveness (it would restart a healthy process)")
	}
	mu.Lock()
	dbUp = true
	mu.Unlock()
	k.Drain()
	if code("/readyz") != 503 || !k.Draining() {
		t.Fatal("draining must report not ready")
	}
	if res, _ := do(t, "POST", srv.URL+"/v1/echo/say", "", "{}"); res.StatusCode != 200 {
		t.Fatal("draining only stops new traffic from being sent; requests that arrive are still served")
	}
}

func TestPrometheusOutput(t *testing.T) {
	k := New(WithLogger(quiet), WithAdminTokens(AdminToken{Name: "admin", Token: "t", Scopes: []string{"*"}}), WithCircuitBreaker(CircuitBreaker{}))
	k.add("echo", sdk.Op{Name: "say", Access: sdk.Public, Handle: ok})
	for i := 0; i < 3; i++ {
		k.Dispatch(context.Background(), sdk.Request{Feature: "echo", Op: "say"})
	}
	k.Dispatch(context.Background(), sdk.Request{Feature: "echo", Op: "nope"})
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	res, body := do(t, "GET", srv.URL+"/metrics", "t", "")
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/plain") {
		t.Fatalf("%d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	for _, want := range []string{
		`kernel_requests_total{feature="echo",op="say",status="200"} 3`,
		`kernel_requests_total{feature="_unmatched",op="_unmatched",status="404"} 1`,
		`kernel_request_duration_seconds_count{feature="echo",op="say"} 3`,
		`kernel_request_duration_seconds_bucket{feature="echo",op="say",le="+Inf"} 3`,
		`kernel_circuit_state{feature="echo"} 0`,
		`# TYPE kernel_request_duration_seconds histogram`,
		`kernel_in_flight 0`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in:\n%s", want, body)
		}
	}
	if res, _ := do(t, "GET", srv.URL+"/metrics", "", ""); res.StatusCode != 401 {
		t.Errorf("metrics must need a token, got %d", res.StatusCode)
	}
}

// ---- tracing --------------------------------------------------------------

type spanLog struct {
	mu    sync.Mutex
	spans []string // "feature.op parent=<name>" in start order
}

type fakeTracer struct{ log *spanLog }
type parentKey struct{}

func (f fakeTracer) Extract(ctx context.Context, h http.Header) context.Context {
	if tp := h.Get("traceparent"); tp != "" {
		return context.WithValue(ctx, parentKey{}, "remote:"+tp)
	}
	return ctx
}

func (f fakeTracer) Start(ctx context.Context, feature, op string) (context.Context, func(int)) {
	parent, _ := ctx.Value(parentKey{}).(string)
	name := feature + "." + op
	f.log.mu.Lock()
	f.log.spans = append(f.log.spans, name+" parent="+parent)
	f.log.mu.Unlock()
	return context.WithValue(ctx, parentKey{}, name), func(int) {}
}

func TestTracerSeesNestedCallsAsChildren(t *testing.T) {
	log := &spanLog{}
	k := New(WithLogger(quiet), WithTracer(fakeTracer{log}))
	var host sdk.Host
	k.Use(fakeFeature{"front", func(h sdk.Host) error {
		host = h
		h.Handle(sdk.Op{Name: "go", Access: sdk.Public, Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
			res, _ := h.Call(ctx, "back", "work", "", nil)
			return res
		}})
		return nil
	}})
	k.add("back", sdk.Op{Name: "work", Access: sdk.Internal, Handle: ok})
	_ = host

	r := httptest.NewRequest("POST", "/v1/front/go", strings.NewReader("{}"))
	r.Header.Set("traceparent", "00-abc-def-01")
	w := httptest.NewRecorder()
	k.Handler().ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	log.mu.Lock()
	defer log.mu.Unlock()
	want := []string{"front.go parent=remote:00-abc-def-01", "back.work parent=front.go"}
	if len(log.spans) != 2 || log.spans[0] != want[0] || log.spans[1] != want[1] {
		t.Fatalf("spans = %v, want %v", log.spans, want)
	}
}
