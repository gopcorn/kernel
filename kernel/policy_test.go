// kernel/policy_test.go

package kernel

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

type auditRecorder struct {
	mu     sync.Mutex
	events []AuditEvent
}

func (a *auditRecorder) Record(_ context.Context, e AuditEvent) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, e)
}

func (a *auditRecorder) last() AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.events[len(a.events)-1]
}

// policyKernel loads "pay" (refund: User + payments:refund, balance: User,
// info: Public, ping: Internal) with the policy in body, and starts it.
func policyKernel(t *testing.T, body string) (*Kernel, string, *auditRecorder, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := &auditRecorder{}
	k := New(WithLogger(quiet), WithPolicyFile(path), WithAuditSink(rec), WithAdminTokens(
		AdminToken{Name: "ops", Token: "ops-token", Scopes: []string{"read", "policy:write"}},
		AdminToken{Name: "reader", Token: "read-token", Scopes: []string{"read"}}))
	if err := k.Use(fakeFeature{"pay", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "refund", Access: sdk.User, Requires: []string{"payments:refund"}, Handle: ok})
		h.Handle(sdk.Op{Name: "balance", Access: sdk.User, Handle: ok})
		h.Handle(sdk.Op{Name: "info", Access: sdk.Public, Handle: ok})
		h.Handle(sdk.Op{Name: "ping", Access: sdk.Internal, Handle: ok})
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	return k, path, rec, k.Start()
}

func payCall(k *Kernel, op string, c sdk.Caller) int {
	return k.Dispatch(context.Background(), sdk.Request{Feature: "pay", Op: op, Caller: c}).Status
}

var (
	anon     = sdk.Caller{}
	user     = sdk.Caller{Kind: sdk.EndUser, Subject: "u"}
	refunder = sdk.Caller{Kind: sdk.EndUser, Subject: "s", Scopes: sdk.Scopes("payments:refund")}
	auditor  = sdk.Caller{Kind: sdk.EndUser, Subject: "a", Scopes: sdk.Scopes("payments:refund", "audit:read")}
	operator = sdk.Caller{Kind: sdk.Operator, Subject: "o", Scopes: sdk.Scopes("payments:refund", "audit:read")}
	feature  = sdk.Caller{Kind: sdk.FromFeature, Feature: "orders"}
)

func TestPolicyTightens(t *testing.T) {
	k, _, _, err := policyKernel(t, `operations:
  pay.info: {access: user}
  pay.balance: {requires: [audit:read]}
  pay.refund: {access: admin, requires: [audit:read]}
`)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		op     string
		caller sdk.Caller
		want   int
	}{
		{"info", anon, 401}, // was Public
		{"info", user, 200},
		{"balance", user, 403}, // now needs audit:read
		{"balance", auditor, 200},
		{"refund", auditor, 403},  // now Admin
		{"refund", operator, 200}, // Admin, holding both scopes
		{"refund", sdk.Caller{Kind: sdk.Operator, Subject: "o", Scopes: sdk.Scopes("audit:read")}, 403}, // the op's own scope still counts
		{"refund", feature, 200}, // calls between features are not checked
		{"balance", feature, 200},
	}
	for _, tc := range cases {
		if got := payCall(k, tc.op, tc.caller); got != tc.want {
			t.Errorf("%s as %+v = %d, want %d", tc.op, tc.caller, got, tc.want)
		}
	}
}

func TestPolicyCannotLoosenOrGuess(t *testing.T) {
	cases := map[string]string{
		"unknown op":          "operations:\n  pay.refnud: {access: admin}",
		"unknown feature":     "operations:\n  wallet.credit: {access: admin}",
		"no dot":              "operations:\n  payrefund: {access: admin}",
		"internal":            "operations:\n  pay.ping: {access: admin}",
		"public access value": "operations:\n  pay.info: {access: public}",
		"bad access":          "operations:\n  pay.info: {access: root}",
		"scopes on public":    "operations:\n  pay.info: {requires: [a:b]}",
		"bad scope":           "operations:\n  pay.balance: {requires: ['a b']}",
		"empty rule":          "operations:\n  pay.balance: {}",
		"unknown field":       "operations:\n  pay.balance: {require: [a:b]}",
		"unknown top field":   "ops:\n  pay.balance: {access: admin}",
	}
	for name, body := range cases {
		if _, _, _, err := policyKernel(t, body); err == nil {
			t.Errorf("%s: Start accepted it", name)
		}
	}
	// The same level is allowed (it changes nothing); an empty file means no rules.
	for _, body := range []string{"operations:\n  pay.balance: {access: user}", ""} {
		if _, _, _, err := policyKernel(t, body); err != nil {
			t.Errorf("%q: %v", body, err)
		}
	}
}

func TestPolicyLowerAccessIsRefused(t *testing.T) {
	k := New(WithLogger(quiet))
	_ = k.Use(fakeFeature{"pay", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "close", Access: sdk.Admin, Handle: ok})
		return nil
	}})
	_, err := k.compilePolicy([]byte("operations:\n  pay.close: {access: user}"))
	if err == nil || !strings.Contains(err.Error(), "loosen") {
		t.Fatalf("err = %v", err)
	}
}

func adminReq(k *Kernel, method, path, token string) (int, string) {
	r := httptest.NewRequest(method, path, nil)
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	k.Handler().ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func TestPolicyReload(t *testing.T) {
	k, path, rec, err := policyKernel(t, "operations:\n  pay.info: {access: user}\n")
	if err != nil {
		t.Fatal(err)
	}
	if payCall(k, "info", anon) != 401 {
		t.Fatal("policy not applied at start")
	}
	if s, b := adminReq(k, "GET", "/admin/policy", "read-token"); s != 200 || !strings.Contains(b, `"pay.info":{"access":"user"}`) {
		t.Fatalf("show: %d %s", s, b)
	}

	// A reader may look but not reload.
	if s, _ := adminReq(k, "POST", "/admin/policy/reload", "read-token"); s != 403 {
		t.Fatalf("reload without policy:write: %d", s)
	}

	os.WriteFile(path, []byte("operations:\n  pay.balance: {access: admin}\n"), 0o600)
	s, b := adminReq(k, "POST", "/admin/policy/reload", "ops-token")
	if s != 200 || !strings.Contains(b, `"operations":["pay.balance"]`) {
		t.Fatalf("reload: %d %s", s, b)
	}
	if payCall(k, "info", anon) != 200 || payCall(k, "balance", user) != 403 {
		t.Fatal("the new policy must replace the old one completely")
	}
	if e := rec.last(); e.Action != "policy.reload" || e.Outcome != "ok" || e.Actor != "ops" || e.Detail["to"] == "" || e.Detail["from"] == e.Detail["to"] {
		t.Fatalf("audit: %+v", e)
	}

	// A broken file is refused, audited, and the policy in force stays.
	os.WriteFile(path, []byte("operations:\n  pay.balance: {access: user}\n  pay.nope: {access: admin}\n"), 0o600)
	if s, b := adminReq(k, "POST", "/admin/policy/reload", "ops-token"); s != 400 || !strings.Contains(b, "pay.nope") || !strings.Contains(b, "still in force") {
		t.Fatalf("bad reload: %d %s", s, b)
	}
	if payCall(k, "balance", user) != 403 {
		t.Fatal("a refused reload must keep the old policy")
	}
	if e := rec.last(); e.Outcome != "error" || !strings.Contains(e.Detail["error"], "pay.nope") {
		t.Fatalf("audit of refused reload: %+v", e)
	}
}

func TestPolicyReloadWithoutFile(t *testing.T) {
	k := New(WithLogger(quiet), WithAdminTokens(AdminToken{Name: "admin", Token: "tok", Scopes: []string{"*"}}))
	if s, _ := adminReq(k, "POST", "/admin/policy/reload", "tok"); s != 404 {
		t.Fatalf("reload with no file: %d", s)
	}
	if s, b := adminReq(k, "GET", "/admin/policy", "tok"); s != 200 || !strings.Contains(b, `"operations":{}`) {
		t.Fatalf("show with no file: %d %s", s, b)
	}
}

func TestCatalogShowsPolicy(t *testing.T) {
	k, _, _, err := policyKernel(t, "operations:\n  pay.refund: {access: admin, requires: [audit:read]}\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, b := adminReq(k, "GET", "/admin/catalog", "read-token"); !strings.Contains(b, `"requires":["payments:refund"],"policy_access":"admin","policy_requires":["audit:read"]`) {
		t.Fatalf("catalog: %s", b)
	}
}

func BenchmarkDispatchWithPolicy(b *testing.B) {
	path := filepath.Join(b.TempDir(), "p.yaml")
	os.WriteFile(path, []byte("operations:\n  pay.refund: {requires: [audit:read]}\n"), 0o600)
	k := New(WithLogger(quiet), WithPolicyFile(path))
	_ = k.Use(fakeFeature{"pay", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "refund", Access: sdk.User, Requires: []string{"payments:refund"}, Handle: ok})
		return nil
	}})
	if err := k.Start(); err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	for b.Loop() {
		_ = k.Dispatch(ctx, sdk.Request{Feature: "pay", Op: "refund", Caller: auditor})
	}
}

// Finding 9: reloads are serialised, so the audit's "from" and "to" always
// match the policy left in force. A reload waits while another holds the lock.
func TestPolicyReloadsAreSerialised(t *testing.T) {
	k, _, _, err := policyKernel(t, "operations:\n  pay.info: {access: user}\n")
	if err != nil {
		t.Fatal(err)
	}
	k.policyMu.Lock() // another reload is in progress
	done := make(chan int, 1)
	go func() { s, _ := adminReq(k, "POST", "/admin/policy/reload", "ops-token"); done <- s }()
	select {
	case <-done:
		t.Fatal("a reload ran while another held the lock")
	case <-time.After(100 * time.Millisecond):
	}
	k.policyMu.Unlock()
	select {
	case s := <-done:
		if s != 200 {
			t.Fatalf("reload after the lock was released: %d", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the reload never ran")
	}
}
