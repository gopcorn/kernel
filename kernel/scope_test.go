// kernel/scope_test.go

package kernel

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gopcorn/kernel/sdk"
)

func TestBadRequiresStopsStartup(t *testing.T) {
	cases := []struct {
		name string
		op   sdk.Op
		want string
	}{
		{"invalid name", sdk.Op{Name: "x", Access: sdk.User, Requires: []string{"bad scope"}, Handle: ok}, "not a valid scope"},
		{"empty name", sdk.Op{Name: "x", Access: sdk.User, Requires: []string{""}, Handle: ok}, "not a valid scope"},
		{"on public", sdk.Op{Name: "x", Access: sdk.Public, Requires: []string{"a:b"}, Handle: ok}, "User or Admin"},
		{"on internal", sdk.Op{Name: "x", Access: sdk.Internal, Requires: []string{"a:b"}, Handle: ok}, "User or Admin"},
	}
	for _, tc := range cases {
		k := New(WithLogger(quiet))
		err := k.Use(fakeFeature{"f", func(h sdk.Host) error { h.Handle(tc.op); return nil }})
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "f") {
			t.Errorf("%s: err = %v, want it to name the feature and say %q", tc.name, err, tc.want)
		}
	}
}

// scoped loads one feature "pay" with an op "refund" that requires
// payments:refund, and returns the kernel and the slice the feature passed.
func scoped(t *testing.T, access sdk.Access) (*Kernel, []string) {
	t.Helper()
	req := []string{"payments:refund", "payments:refund"} // a repeat is fine
	k := New(WithLogger(quiet))
	if err := k.Use(fakeFeature{"pay", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "refund", Access: access, Requires: req, Handle: ok})
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	return k, req
}

func call(k *Kernel, c sdk.Caller) sdk.Response {
	return k.Dispatch(context.Background(), sdk.Request{Feature: "pay", Op: "refund", Caller: c})
}

func TestRequiredScopes(t *testing.T) {
	k, _ := scoped(t, sdk.User)
	cases := []struct {
		name   string
		caller sdk.Caller
		want   int
	}{
		{"anonymous is still 401", sdk.Caller{}, 401},
		{"user without the scope", sdk.Caller{Kind: sdk.EndUser, Subject: "u"}, 403},
		{"user with other scopes", sdk.Caller{Kind: sdk.EndUser, Subject: "u", Scopes: sdk.Scopes("payments:read")}, 403},
		{"user with the scope", sdk.Caller{Kind: sdk.EndUser, Subject: "u", Scopes: sdk.Scopes("orders:read", "payments:refund")}, 200},
		{"operator without the scope", sdk.Caller{Kind: sdk.Operator, Subject: "o"}, 403},
		{"operator with the scope", sdk.Caller{Kind: sdk.Operator, Subject: "o", Scopes: sdk.Scopes("payments:refund")}, 200},
		{"another feature", sdk.Caller{Kind: sdk.FromFeature, Feature: "orders"}, 200},
	}
	for _, tc := range cases {
		res := call(k, tc.caller)
		if res.Status != tc.want {
			t.Errorf("%s: status %d, want %d (%s)", tc.name, res.Status, tc.want, res.Body)
		}
		if tc.want == 403 && !strings.Contains(string(res.Body), "missing_scope") {
			t.Errorf("%s: body %s, want missing_scope", tc.name, res.Body)
		}
	}
}

func TestAdminAccessStillAppliesBeforeScopes(t *testing.T) {
	k, _ := scoped(t, sdk.Admin)
	// A user holding the scope is still not an operator: forbidden, not missing_scope.
	res := call(k, sdk.Caller{Kind: sdk.EndUser, Subject: "u", Scopes: sdk.Scopes("payments:refund")})
	if res.Status != 403 || !strings.Contains(string(res.Body), `"forbidden"`) {
		t.Fatalf("got %d %s, want 403 forbidden", res.Status, res.Body)
	}
	if res := call(k, sdk.Caller{Kind: sdk.Operator, Subject: "o", Scopes: sdk.Scopes("payments:refund")}); res.Status != 200 {
		t.Fatalf("operator with scope: %d %s", res.Status, res.Body)
	}
}

func TestFeatureCannotChangeRequiresAfterHandle(t *testing.T) {
	k, req := scoped(t, sdk.User)
	req[0], req[1] = "", "" // the feature empties its own slice after declaring the op
	if res := call(k, sdk.Caller{Kind: sdk.EndUser, Subject: "u"}); res.Status != 403 {
		t.Fatalf("status %d: the kernel must keep its own copy of Requires", res.Status)
	}
}

func TestCatalogListsRequires(t *testing.T) {
	k := New(WithLogger(quiet), WithAdminTokens(AdminToken{Name: "admin", Token: "tok", Scopes: []string{"*"}}))
	if err := k.Use(fakeFeature{"pay", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "refund", Access: sdk.User, Requires: []string{"payments:refund", "audit:write"}, Handle: ok})
		h.Handle(sdk.Op{Name: "balance", Access: sdk.User, Handle: ok})
		return nil
	}}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/admin/catalog", nil)
	r.Header.Set("Authorization", "Bearer tok")
	w := httptest.NewRecorder()
	k.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("catalog: %d %s", w.Code, w.Body)
	}
	var out []featureCatalog
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	ops := out[0].Ops // sorted: balance, refund
	if ops[0].Requires != nil || strings.Join(ops[1].Requires, " ") != "audit:write payments:refund" {
		t.Fatalf("requires = %v / %v", ops[0].Requires, ops[1].Requires)
	}
	if strings.Contains(w.Body.String(), `"balance","access":"user","requires"`) {
		t.Fatal("an op without Requires must not show an empty list")
	}
}

func BenchmarkDispatchWithRequires(b *testing.B) {
	k := New(WithLogger(quiet))
	_ = k.Use(fakeFeature{"pay", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "refund", Access: sdk.User, Requires: []string{"payments:refund"}, Handle: ok})
		return nil
	}})
	c := sdk.Caller{Kind: sdk.EndUser, Subject: "u", Scopes: sdk.Scopes("orders:read", "payments:refund")}
	ctx := context.Background()
	for b.Loop() {
		_ = k.Dispatch(ctx, sdk.Request{Feature: "pay", Op: "refund", Caller: c})
	}
}

type fakeSource string

func (f fakeSource) WritePrometheus(w io.Writer) { io.WriteString(w, string(f)) }

func TestMetricsSourcesAppearOnMetrics(t *testing.T) {
	k := New(WithLogger(quiet), WithAdminTokens(AdminToken{Name: "admin", Token: "tok", Scopes: []string{"*"}}), WithMetrics(fakeSource("extra_metric 7\n")))
	r := httptest.NewRequest("GET", "/metrics", nil)
	r.Header.Set("Authorization", "Bearer tok")
	w := httptest.NewRecorder()
	k.Handler().ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "extra_metric 7\n") || !strings.Contains(w.Body.String(), "kernel_in_flight") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// A call between features skips the required scopes, as designed, but it is
// counted and shown in /metrics so that a feature acting for a user without its
// own check can be found.
func TestFeatureCallToScopedOpIsCounted(t *testing.T) {
	k, _ := scoped(t, sdk.User)
	from := sdk.Caller{Kind: sdk.FromFeature, Feature: "orders"}
	for i := 0; i < 3; i++ {
		if res := call(k, from); res.Status != 200 {
			t.Fatalf("a call between features skips the scope: %d", res.Status)
		}
	}
	// An end user without the scope is still refused, and is not counted.
	if res := call(k, sdk.Caller{Kind: sdk.EndUser, Subject: "u1"}); res.Status != 403 {
		t.Fatalf("an end user without the scope: %d", res.Status)
	}
	rec := httptest.NewRecorder()
	k.prometheus(rec, nil)
	want := `kernel_feature_calls_to_scoped_ops_total{from="orders",feature="pay",op="refund"} 3`
	if !strings.Contains(rec.Body.String(), want) {
		t.Fatalf("missing %q in:\n%s", want, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `from="u1"`) {
		t.Fatal("an end user's call must not be counted")
	}
}
