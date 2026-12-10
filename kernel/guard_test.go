// kernel/guard_test.go

package kernel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gopcorn/kernel/sdk"
)

const hookKey = "hook-key-0123456789abcdef"

// hookKernel loads a feature "hook" whose ops echo what reaches them.
func hookKernel(t *testing.T, env map[string]string, ops ...sdk.Op) *Kernel {
	t.Helper()
	k := New(WithLogger(quiet), WithAdminTokens(AdminToken{Name: "admin", Token: "tok", Scopes: []string{"*"}}), WithMaxBody(64),
		WithAuthenticate(func(r *http.Request) sdk.Caller {
			if r.Header.Get("X-Test-User") != "" {
				return sdk.Caller{Kind: sdk.EndUser, Subject: r.Header.Get("X-Test-User")}
			}
			return sdk.Caller{}
		}))
	k.getenv = func(n string) (string, bool) { v, ok := env[n]; return v, ok }
	if err := k.Use(fakeFeature{"hook", func(h sdk.Host) error {
		for _, op := range ops {
			h.Handle(op)
		}
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	return k
}

// echoHeaders answers with the headers and caller that reached the handler.
func echoHeaders(_ context.Context, r sdk.Request) sdk.Response {
	b, _ := json.Marshal(map[string]any{"headers": r.Headers, "subject": r.Caller.Subject, "kind": r.Caller.Kind})
	return sdk.Response{Status: 200, Body: b}
}

func postHook(k *Kernel, op, remote, body string, headers map[string]string) (int, string) {
	r := httptest.NewRequest("POST", "/v1/hook/"+op, strings.NewReader(body))
	if remote != "" {
		r.RemoteAddr = remote
	}
	for h, v := range headers {
		r.Header.Set(h, v)
	}
	w := httptest.NewRecorder()
	k.Handler().ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func TestOnlyListedHeadersReachTheHandler(t *testing.T) {
	k := hookKernel(t, nil,
		sdk.Op{Name: "listed", Access: sdk.Public, Headers: []string{"x-visible"}, Handle: echoHeaders},
		sdk.Op{Name: "none", Access: sdk.Public, Handle: echoHeaders})
	all := map[string]string{"X-Visible": "yes", "X-Hidden": "no", "Authorization": "Bearer secret", "Cookie": "s=1"}
	_, body := postHook(k, "listed", "", "", all)
	if !strings.Contains(body, `"headers":{"X-Visible":"yes"}`) {
		t.Fatalf("listed: %s", body)
	}
	_, body = postHook(k, "none", "", "", all)
	if !strings.Contains(body, `"headers":null`) {
		t.Fatalf("an op that lists nothing gets no headers: %s", body)
	}
}

func TestStaticKeyGuard(t *testing.T) {
	k := hookKernel(t, map[string]string{"HOOK_KEY": hookKey},
		sdk.Op{Name: "in", Access: sdk.Public, Headers: []string{"X-Event"},
			Guards: []sdk.Guard{sdk.StaticKey("X-Hook-Key", "HOOK_KEY")}, Handle: echoHeaders})
	status, body := postHook(k, "in", "", "{}", map[string]string{"X-Hook-Key": hookKey, "X-Event": "paid"})
	if status != 200 || !strings.Contains(body, `"headers":{"X-Event":"paid"}`) {
		t.Fatalf("good key: %d %s", status, body)
	}
	if strings.Contains(body, hookKey) {
		t.Fatal("the guard's own header must not reach the handler unless listed")
	}
	for _, key := range []string{"", "wrong"} {
		status, body = postHook(k, "in", "", "{}", map[string]string{"X-Hook-Key": key})
		if status != 401 || !strings.Contains(body, "guard_failed") || strings.Contains(body, "key") {
			t.Errorf("key %q: %d %s (want 401 guard_failed, naming no reason)", key, status, body)
		}
	}
}

func TestAllowIPsGuardUsesTheConnection(t *testing.T) {
	k := hookKernel(t, nil, sdk.Op{Name: "in", Access: sdk.Public,
		Guards: []sdk.Guard{sdk.AllowIPs("196.201.214.0/24")}, Handle: echoHeaders})
	if s, _ := postHook(k, "in", "196.201.214.10:443", "", nil); s != 200 {
		t.Fatalf("allowed address: %d", s)
	}
	if s, _ := postHook(k, "in", "203.0.113.5:443", "", map[string]string{"X-Forwarded-For": "196.201.214.10"}); s != 401 {
		t.Fatalf("X-Forwarded-For must not count: %d", s)
	}
}

func TestGuardOrderAndPrivilege(t *testing.T) {
	ran := 0
	pass := sdk.Custom(nil, func(context.Context, sdk.GuardRequest) error { ran++; return nil })
	k := hookKernel(t, nil,
		sdk.Op{Name: "user", Access: sdk.User, Guards: []sdk.Guard{pass}, Handle: echoHeaders},
		sdk.Op{Name: "public", Access: sdk.Public, Guards: []sdk.Guard{pass}, Handle: echoHeaders})

	// A passing guard does not sign anyone in: Access is checked first.
	if s, b := postHook(k, "user", "", "", nil); s != 401 || !strings.Contains(b, "unauthorized") || ran != 0 {
		t.Fatalf("anonymous on a User op: %d %s, guard ran %d times", s, b, ran)
	}
	// The body limit is checked before the guard, so a guard never reads an oversized body.
	if s, _ := postHook(k, "public", "", strings.Repeat("x", 65), nil); s != 413 || ran != 0 {
		t.Fatalf("oversized: %d, guard ran %d times", s, ran)
	}
	// After a pass the caller is unchanged.
	if s, b := postHook(k, "public", "", "", nil); s != 200 || !strings.Contains(b, `"kind":0`) || ran != 1 {
		t.Fatalf("public: %d %s", s, b)
	}
	if s, b := postHook(k, "user", "", "", map[string]string{"X-Test-User": "u1"}); s != 200 || !strings.Contains(b, `"kind":1`) || !strings.Contains(b, `"subject":"u1"`) {
		t.Fatalf("user: %d %s", s, b)
	}
}

func TestGuardsSkipCallsFromFeaturesAndRefuseDirectDispatch(t *testing.T) {
	refuse := sdk.Custom(nil, func(context.Context, sdk.GuardRequest) error { return errors.New("no") })
	k := hookKernel(t, map[string]string{"HOOK_KEY": hookKey},
		sdk.Op{Name: "in", Access: sdk.Public, Guards: []sdk.Guard{refuse}, Handle: echoHeaders},
		sdk.Op{Name: "keyed", Access: sdk.Public, Guards: []sdk.Guard{sdk.StaticKey("X-Hook-Key", "HOOK_KEY")}, Handle: echoHeaders})
	ctx := context.Background()
	if res := k.Dispatch(ctx, sdk.Request{Feature: "hook", Op: "in", Caller: sdk.Caller{Kind: sdk.FromFeature, Feature: "orders"}}); res.Status != 200 {
		t.Fatalf("a call from a feature skips guards: %d", res.Status)
	}
	// Dispatch without the HTTP layer carries no headers: the key guard refuses.
	res := k.Dispatch(ctx, sdk.Request{Feature: "hook", Op: "keyed", Headers: sdk.Headers{"X-Hook-Key": hookKey}})
	if res.Status != 401 {
		t.Fatalf("direct dispatch must not satisfy a guard through Request.Headers: %d", res.Status)
	}
}

func TestGuardPanicIs500(t *testing.T) {
	boom := sdk.Custom(nil, func(context.Context, sdk.GuardRequest) error { panic("boom") })
	k := hookKernel(t, nil, sdk.Op{Name: "in", Access: sdk.Public, Guards: []sdk.Guard{boom}, Handle: echoHeaders})
	if s, b := postHook(k, "in", "", "", nil); s != 500 || strings.Contains(b, "boom") {
		t.Fatalf("%d %s", s, b)
	}
}

func TestGuardMistakesStopStartup(t *testing.T) {
	cases := map[string]sdk.Op{
		"missing secret":    {Name: "a", Access: sdk.Public, Guards: []sdk.Guard{sdk.StaticKey("X-K", "UNSET_SECRET")}, Handle: ok},
		"credential header": {Name: "a", Access: sdk.Public, Headers: []string{"Authorization"}, Handle: ok},
		"guard on internal": {Name: "a", Access: sdk.Internal, Guards: []sdk.Guard{sdk.AllowIPs("10.0.0.0/8")}, Handle: ok},
		"bad guard":         {Name: "a", Access: sdk.Public, Guards: []sdk.Guard{sdk.AllowIPs("x")}, Handle: ok},
	}
	for name, op := range cases {
		k := New(WithLogger(quiet))
		k.getenv = func(string) (string, bool) { return "", false }
		if err := k.Use(fakeFeature{"f", func(h sdk.Host) error { h.Handle(op); return nil }}); err == nil {
			t.Errorf("%s: startup did not fail", name)
		}
	}
}

func TestCatalogListsHeadersAndGuards(t *testing.T) {
	k := hookKernel(t, map[string]string{"HOOK_KEY": hookKey}, sdk.Op{Name: "in", Access: sdk.Public, Headers: []string{"x-event"},
		Guards: []sdk.Guard{sdk.AllowIPs("10.0.0.0/8"), sdk.StaticKey("X-Hook-Key", "HOOK_KEY")}, Handle: ok})
	r := httptest.NewRequest("GET", "/admin/catalog", nil)
	r.Header.Set("Authorization", "Bearer tok")
	w := httptest.NewRecorder()
	k.Handler().ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), `"headers":["X-Event"],"guards":["allow_ips","static_key"]`) || strings.Contains(w.Body.String(), "HOOK_KEY") {
		t.Fatalf("catalog: %s", w.Body)
	}
}

// Finding 1: a call from one feature to another must not carry the outer
// HTTP request's headers or address.
func TestCallsBetweenFeaturesCarryNoRequestHeaders(t *testing.T) {
	var inner sdk.Headers
	var innerRemote string
	k := New(WithLogger(quiet))
	_ = k.Use(fakeFeature{"hook", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "outer", Access: sdk.Public, Headers: []string{"X-Event"},
			Handle: func(ctx context.Context, _ sdk.Request) sdk.Response {
				res, _ := h.Call(ctx, "hook", "inner", "", nil)
				return res
			}})
		h.Handle(sdk.Op{Name: "inner", Access: sdk.Public, Headers: []string{"X-Event"},
			Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
				inner, innerRemote = forwardedRequest(ctx)
				if r.Headers != nil {
					return sdk.Response{Status: 500}
				}
				return sdk.Response{Status: 204}
			}})
		return nil
	}})
	if s, b := postHook(k, "outer", "10.0.0.1:1", "", map[string]string{"X-Event": "paid"}); s != 204 {
		t.Fatalf("outer: %d %s (500 means Request.Headers reached the inner call)", s, b)
	}
	if inner != nil || innerRemote != "" {
		t.Fatalf("the inner call saw forwarded headers %v from %q", inner, innerRemote)
	}
}

// Finding 2: a StaticKey's value reaches no custom guard and is never forwarded.
func TestStaticKeyStaysInTheKernel(t *testing.T) {
	var customSaw sdk.Headers
	var forwarded sdk.Headers
	k := hookKernel(t, map[string]string{"HOOK_KEY": hookKey}, sdk.Op{Name: "in", Access: sdk.Public, Headers: []string{"X-Event"},
		Guards: []sdk.Guard{
			sdk.StaticKey("X-Hook-Key", "HOOK_KEY"),
			sdk.Custom([]string{"X-Token"}, func(_ context.Context, g sdk.GuardRequest) error { customSaw = g.Headers; return nil }),
		},
		Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
			forwarded, _ = forwardedRequest(ctx)
			return sdk.Response{Status: 204}
		}})
	s, b := postHook(k, "in", "", "", map[string]string{"X-Hook-Key": hookKey, "X-Event": "paid", "X-Token": "t"})
	if s != 204 {
		t.Fatalf("%d %s", s, b)
	}
	if customSaw.Get("X-Hook-Key") != "" || customSaw.Get("X-Event") != "paid" || customSaw.Get("X-Token") != "t" {
		t.Fatalf("custom guard saw %v; it must see its own and the op's headers, never the key", customSaw)
	}
	if forwarded.Get("X-Hook-Key") != "" || forwarded.Get("X-Token") != "t" {
		t.Fatalf("forwarded %v; the key must never be forwarded", forwarded)
	}
}

// Finding 3: headers that sign-in uses cannot be read by an operation.
func TestProtectedHeadersCannotBeRead(t *testing.T) {
	cases := map[string]sdk.Op{
		"listed":        {Name: "a", Access: sdk.Public, Headers: []string{"x-api-key"}, Handle: ok},
		"read by guard": {Name: "a", Access: sdk.Public, Guards: []sdk.Guard{sdk.Custom([]string{"X-Authenticated-User"}, func(context.Context, sdk.GuardRequest) error { return nil })}, Handle: ok},
		"used as a key": {Name: "a", Access: sdk.Public, Guards: []sdk.Guard{sdk.StaticKey("X-Api-Key", "HOOK_KEY")}, Handle: ok},
	}
	for name, op := range cases {
		k := New(WithLogger(quiet), WithProtectedHeaders("X-Api-Key", "X-Authenticated-User"))
		k.getenv = func(string) (string, bool) { return hookKey, true }
		err := k.Use(fakeFeature{"f", func(h sdk.Host) error { h.Handle(op); return nil }})
		if err == nil || !strings.Contains(err.Error(), "sign-in credentials") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
