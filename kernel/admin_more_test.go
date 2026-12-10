// kernel/admin_more_test.go

package kernel

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

type moreEnv struct {
	k *Kernel
	t *testing.T
}

func newMoreEnv(t *testing.T, opts ...Option) moreEnv {
	t.Helper()
	base := []Option{WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
		WithAdminTokens(AdminToken{Name: "admin", Token: "a-long-admin-token-123", Scopes: []string{"*"}}),
		WithAdminTokens(
			AdminToken{Name: "viewer", Token: "viewer-token-0123456789", Scopes: []string{"read"}},
			AdminToken{Name: "limited", Token: "limited-token-0123456789", Scopes: []string{"read", "tokens:read"}},
			AdminToken{Name: "old", Token: "expired-token-0123456789", Scopes: []string{"read"}, Expires: time.Now().Add(-time.Hour)},
		)}
	k := New(append(base, opts...)...)
	if err := k.Use(gen{label: "v1"}); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	return moreEnv{k, t}
}

func (e moreEnv) do(method, path, token, body string) (int, string) {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	e.k.Handler().ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

const adminTok = "a-long-admin-token-123"

func TestLimitsChangeWhileRunning(t *testing.T) {
	e := newMoreEnv(t)
	code, body := e.do("GET", "/admin/limits", adminTok, "")
	if code != 200 || !strings.Contains(body, `"timeout_ms":10000`) {
		t.Fatalf("%d %s", code, body)
	}
	if c, _ := e.do("PUT", "/admin/limits", "viewer-token-0123456789", `{"timeout_ms":5000}`); c != 403 {
		t.Fatalf("a token without limits:write must get 403, got %d", c)
	}
	code, body = e.do("PUT", "/admin/limits", adminTok, `{"timeout_ms":2500,"max_in_flight":7,"rate_limit":{"per_second":5,"burst":9,"ops":{"g.who":{"per_second":1,"burst":2}}}}`)
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if e.k.timeoutDur() != 2500*time.Millisecond || e.k.maxInFlight.Load() != 7 {
		t.Fatalf("limits not applied: %v %d", e.k.timeoutDur(), e.k.maxInFlight.Load())
	}
	// The rate limit of g.who is 1 a second with a burst of 2: the third quick call over HTTP is refused.
	statuses := []int{}
	for i := 0; i < 4; i++ {
		c, _ := e.do("POST", "/v1/g/who", "", "")
		statuses = append(statuses, c)
	}
	if statuses[0] != 200 || statuses[2] != 429 {
		t.Fatalf("rate limit not in force: %v", statuses)
	}
	// Bad values change nothing.
	for _, bad := range []string{`{"timeout_ms":5}`, `{"timeout_ms":999999999}`, `{"max_in_flight":-1}`, `{"rate_limit":{"per_second":3,"burst":0}}`, `{"nope":1}`, `not json`} {
		before := e.k.timeoutDur()
		if c, _ := e.do("PUT", "/admin/limits", adminTok, bad); c != 400 {
			t.Errorf("%s: %d, want 400", bad, c)
		}
		if e.k.timeoutDur() != before {
			t.Errorf("%s changed the timeout", bad)
		}
	}
	// per_second 0 and no operations removes the rate limit.
	if c, _ := e.do("PUT", "/admin/limits", adminTok, `{"rate_limit":{"per_second":0,"burst":0}}`); c != 200 || e.k.limiter.Load() != nil {
		t.Fatalf("the rate limit must go: %d", c)
	}
	// Each change is in the audit trail.
	_, audit := e.do("GET", "/admin/audit?action=limits.set", adminTok, "")
	if !strings.Contains(audit, "timeout_ms") || !strings.Contains(audit, "10000 -\\u003e 2500") && !strings.Contains(audit, "10000 -> 2500") {
		t.Fatalf("audit: %s", audit)
	}
}

func TestAuditTrailFiltersAndExports(t *testing.T) {
	e := newMoreEnv(t)
	e.do("GET", "/admin/features", "wrong-token", "")                                // unauthenticated
	e.do("PUT", "/admin/features/g", "viewer-token-0123456789", `{"enabled":false}`) // forbidden
	e.do("PUT", "/admin/features/g", adminTok, `{"enabled":false}`)                  // ok
	var all []map[string]any
	_, body := e.do("GET", "/admin/audit", adminTok, "")
	if err := json.Unmarshal([]byte(body), &all); err != nil || len(all) < 3 {
		t.Fatalf("%v %s", err, body)
	}
	if all[0]["action"] != "flag.set" { // the newest first
		t.Fatalf("newest first: %v", all[0])
	}
	_, body = e.do("GET", "/admin/audit?outcome=forbidden", adminTok, "")
	if !strings.Contains(body, "viewer") || strings.Contains(body, "flag.set") {
		t.Fatalf("outcome filter: %s", body)
	}
	_, body = e.do("GET", "/admin/audit?actor=admin&limit=1", adminTok, "")
	if strings.Count(body, `"action"`) != 1 {
		t.Fatalf("limit: %s", body)
	}
	if c, b := e.do("GET", "/admin/audit?format=jsonl", adminTok, ""); c != 200 || strings.Count(b, "\n") < 3 || strings.Contains(b, "[") {
		t.Fatalf("jsonl: %d %q", c, b)
	}
	if strings.Contains(body, adminTok) {
		t.Fatal("an audit event must never hold a token")
	}
}

func TestAuditRingKeepsTheLastThousand(t *testing.T) {
	var r auditRing
	for i := 0; i < 1500; i++ {
		r.add(AuditEvent{Action: "a", Detail: map[string]string{"n": strings.Repeat("x", i%3)}, Feature: string(rune('a' + i%26))})
	}
	got := r.newestFirst()
	if len(got) != auditRingSize {
		t.Fatalf("%d events", len(got))
	}
}

func TestAdminTokensListRevokeAndExpire(t *testing.T) {
	e := newMoreEnv(t)
	if c, _ := e.do("GET", "/admin/tokens", "viewer-token-0123456789", ""); c != 403 {
		t.Fatalf("tokens:read is needed: %d", c)
	}
	if c, _ := e.do("GET", "/admin/features", "expired-token-0123456789", ""); c != 401 {
		t.Fatalf("an expired token must be refused: %d", c)
	}
	e.do("GET", "/admin/features", "viewer-token-0123456789", "") // a use
	_, body := e.do("GET", "/admin/tokens", adminTok, "")
	var list []tokenInfo
	if err := json.Unmarshal([]byte(body), &list); err != nil || len(list) != 4 {
		t.Fatalf("%v %s", err, body)
	}
	for _, ti := range list {
		if ti.Name == "viewer" && ti.LastUsed == nil {
			t.Fatal("last use must show")
		}
		if ti.Name == "old" && ti.Expires == nil {
			t.Fatal("the expiry must show")
		}
	}
	if strings.Contains(body, "viewer-token-0123456789") || strings.Contains(body, adminTok) {
		t.Fatal("the list must never hold a token")
	}
	// Revoke the viewer: it stops at once. The token that revokes cannot revoke itself.
	if c, _ := e.do("POST", "/admin/tokens/viewer/revoke", adminTok, ""); c != 200 {
		t.Fatalf("revoke: %d", c)
	}
	if c, _ := e.do("GET", "/admin/features", "viewer-token-0123456789", ""); c != 401 {
		t.Fatalf("a revoked token must be refused: %d", c)
	}
	if c, _ := e.do("POST", "/admin/tokens/admin/revoke", adminTok, ""); c != 409 {
		t.Fatalf("revoking yourself must be refused: %d", c)
	}
	if c, _ := e.do("POST", "/admin/tokens/nobody/revoke", adminTok, ""); c != 404 {
		t.Fatalf("unknown token: %d", c)
	}
}

func TestSecuritySummaryCountsWhatMatters(t *testing.T) {
	e := newMoreEnv(t, WithSecurityFacts(func() SecurityFacts { return SecurityFacts{TLS: true, StorageIsolation: "role"} }))
	e.do("GET", "/admin/features", "wrong", "")
	e.do("GET", "/admin/features", "wrong", "")
	_, body := e.do("GET", "/admin/security", adminTok, "")
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if out["admin_tokens"].(float64) != 4 || out["admin_tokens_all_scopes"].(float64) != 1 || out["failed_admin_signins_1h"].(float64) != 2 {
		t.Fatalf("%s", body)
	}
	if out["default_admin_token"] != false || out["facts"].(map[string]any)["tls"] != true {
		t.Fatalf("%s", body)
	}
	// The public development token is flagged.
	d := New(WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), WithAdminTokens(AdminToken{Name: "admin", Token: defaultDevToken, Scopes: []string{"*"}}))
	d.Use(gen{label: "x"})
	d.Start()
	r := httptest.NewRequest("GET", "/admin/security", nil)
	r.Header.Set("Authorization", "Bearer "+defaultDevToken)
	w := httptest.NewRecorder()
	d.Handler().ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), `"default_admin_token":true`) {
		t.Fatalf("%s", w.Body)
	}
}

type fakeEvents struct{ replayed string }

func (f *fakeEvents) Stats(context.Context) (EventStats, error) {
	return EventStats{Waiting: 3, OldestAgeMs: 4000, Durable: true, Topics: []TopicStats{{Topic: "t1", Waiting: 3, DeadLetters: 1}}}, nil
}
func (f *fakeEvents) Replay(_ context.Context, topic string) (int, error) {
	if topic == "bad" {
		return 0, errors.New("no such topic")
	}
	f.replayed = topic
	return 2, nil
}

func TestEventsStorageKeysAndProcesses(t *testing.T) {
	fe := &fakeEvents{}
	e := newMoreEnv(t, WithEventSource(fe),
		WithStorageInfo(func(context.Context) (StorageStatus, error) {
			return StorageStatus{Backends: []BackendStatus{{Kind: "postgres", Healthy: true, Open: 2, Max: 10}}, Migrations: []MigrationInfo{{Feature: "g", File: "0001.sql", Checksum: "abc"}}}, nil
		}),
		WithKeySource(fakeKeys{}))
	// events
	if _, body := e.do("GET", "/admin/events", adminTok, ""); !strings.Contains(body, `"waiting":3`) || !strings.Contains(body, `"topic":"t1"`) {
		t.Fatalf("%s", body)
	}
	if c, _ := e.do("POST", "/admin/events/replay", "viewer-token-0123456789", `{"topic":"t1"}`); c != 403 {
		t.Fatalf("events:write is needed: %d", c)
	}
	if c, b := e.do("POST", "/admin/events/replay", adminTok, `{"topic":"t1"}`); c != 200 || !strings.Contains(b, `"moved":2`) || fe.replayed != "t1" {
		t.Fatalf("%d %s", c, b)
	}
	if c, _ := e.do("POST", "/admin/events/replay", adminTok, `{"topic":"bad"}`); c != 502 {
		t.Fatalf("a failed replay: %d", c)
	}
	if _, a := e.do("GET", "/admin/audit?action=events.replay", adminTok, ""); !strings.Contains(a, `"outcome":"ok"`) || !strings.Contains(a, `"outcome":"error"`) {
		t.Fatalf("replays must be audited: %s", a)
	}
	// storage
	if _, body := e.do("GET", "/admin/storage", adminTok, ""); !strings.Contains(body, `"kind":"postgres"`) || !strings.Contains(body, `"checksum":"abc"`) {
		t.Fatalf("%s", body)
	}
	// keys
	if c, _ := e.do("GET", "/admin/keys", "viewer-token-0123456789", ""); c != 403 {
		t.Fatalf("keys:read is needed: %d", c)
	}
	if _, body := e.do("GET", "/admin/keys", adminTok, ""); !strings.Contains(body, `"name":"alice"`) || strings.Contains(body, "sha256") {
		t.Fatalf("%s", body)
	}
	if c, _ := e.do("POST", "/admin/keys/alice/revoke", adminTok, ""); c != 200 {
		t.Fatalf("revoke key: %d", c)
	}
	if c, _ := e.do("POST", "/admin/keys/nobody/revoke", adminTok, ""); c != 404 {
		t.Fatalf("unknown key: %d", c)
	}
	// Without a source the answers are empty, not errors.
	bare := newMoreEnv(t)
	for _, p := range []string{"/admin/events", "/admin/storage", "/admin/keys", "/admin/processes"} {
		if c, _ := bare.do("GET", p, adminTok, ""); c != 200 {
			t.Errorf("%s without a source: %d", p, c)
		}
	}
	// processes group the features by the process in their meta.
	if _, body := e.do("GET", "/admin/processes", adminTok, ""); !strings.Contains(body, `"name":"p-v1"`) || !strings.Contains(body, `"features":["g"]`) {
		t.Fatalf("%s", body)
	}
	_ = sdk.Response{}
}

type fakeKeys struct{}

func (fakeKeys) Keys() []KeyInfo {
	return []KeyInfo{{Name: "alice", Provider: "keys", Subject: "alice", Requests: 5}}
}
func (fakeKeys) Revoke(name string) bool { return name == "alice" }

var _ = http.StatusOK
