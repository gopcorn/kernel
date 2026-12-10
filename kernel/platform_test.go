// kernel/platform_test.go

package kernel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/memory"
)

type versionedFeature struct {
	fakeFeature
	v string
}

func (f versionedFeature) Version() string { return f.v }

func tenantKernel(t *testing.T, opts ...Option) (*Kernel, *httptest.Server) {
	t.Helper()
	k := New(append([]Option{WithLogger(quiet), WithAdminTokens(AdminToken{Name: "admin", Token: "adm", Scopes: []string{"*"}}),
		WithAuthenticate(func(r *http.Request) sdk.Caller {
			if u := r.Header.Get("X-User"); u != "" {
				return sdk.Caller{Kind: sdk.EndUser, Subject: u, Tenant: r.Header.Get("X-Tenant")}
			}
			return sdk.Caller{}
		})}, opts...)...)
	if err := k.Use(versionedFeature{fakeFeature{"reports", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "run", Access: sdk.Public, Handle: ok})
		return nil
	}}, "2.3.1"}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(k.Handler())
	t.Cleanup(srv.Close)
	return k, srv
}

func callAs(t *testing.T, srv *httptest.Server, user, tenant string) int {
	t.Helper()
	req, _ := http.NewRequest("POST", srv.URL+"/v1/reports/run", strings.NewReader("{}"))
	req.Header.Set("X-User", user)
	req.Header.Set("X-Tenant", tenant)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func admin(t *testing.T, srv *httptest.Server, method, path, body string) (int, string) {
	t.Helper()
	res, b := do(t, method, srv.URL+path, "adm", body)
	return res.StatusCode, b
}

func TestTenantSwitchOverridesTheGlobalOne(t *testing.T) {
	_, srv := tenantKernel(t)

	// off for one tenant while on for everyone else
	if c, b := admin(t, srv, "PUT", "/admin/features/reports/tenants/acme", `{"enabled":false}`); c != 200 {
		t.Fatalf("%d %s", c, b)
	}
	if got := callAs(t, srv, "u1", "acme"); got != 503 {
		t.Fatalf("acme should be off: %d", got)
	}
	if got := callAs(t, srv, "u1", "globex"); got != 200 {
		t.Fatalf("other tenants stay on: %d", got)
	}
	if got := callAs(t, srv, "u1", ""); got != 200 {
		t.Fatalf("a caller with no tenant follows the global switch: %d", got)
	}

	// globally off (a beta) but on for one tenant
	admin(t, srv, "PUT", "/admin/features/reports", `{"enabled":false}`)
	admin(t, srv, "PUT", "/admin/features/reports/tenants/globex", `{"enabled":true}`)
	if got := callAs(t, srv, "u1", "globex"); got != 200 {
		t.Fatalf("a tenant's own on-switch must beat the global off: %d", got)
	}
	if got := callAs(t, srv, "u1", "initech"); got != 503 {
		t.Fatalf("everyone else follows the global off: %d", got)
	}

	// removing the override puts the tenant back on the global setting
	admin(t, srv, "PUT", "/admin/features/reports/tenants/globex", `{"enabled":null}`)
	if got := callAs(t, srv, "u1", "globex"); got != 503 {
		t.Fatalf("after removing the override the tenant follows the global off: %d", got)
	}
}

func TestTenantSwitchAdminValidation(t *testing.T) {
	_, srv := tenantKernel(t)
	for name, tc := range map[string]struct {
		path, body string
		want       int
	}{
		"unknown feature": {"/admin/features/nope/tenants/acme", `{"enabled":true}`, 404},
		"bad tenant name": {"/admin/features/reports/tenants/a%20b", `{"enabled":true}`, 400},
		"missing enabled": {"/admin/features/reports/tenants/acme", `{}`, 400},
		"not json":        {"/admin/features/reports/tenants/acme", `nope`, 400},
		"string not bool": {"/admin/features/reports/tenants/acme", `{"enabled":"yes"}`, 400},
	} {
		if c, b := admin(t, srv, "PUT", tc.path, tc.body); c != tc.want {
			t.Errorf("%s: %d %s, want %d", name, c, b, tc.want)
		}
	}
}

func TestRolloutGivesTheSameUsersTheSameAnswer(t *testing.T) {
	_, srv := tenantKernel(t)
	if c, b := admin(t, srv, "PUT", "/admin/features/reports", `{"percent":30}`); c != 200 || !strings.Contains(b, `"percent":30`) {
		t.Fatalf("%d %s", c, b)
	}
	first := map[string]int{}
	on := 0
	for i := 0; i < 1000; i++ {
		u := "user" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + string(rune('a'+(i/26)%26)) + string(rune('a'+(i/676)%26))
		first[u] = callAs(t, srv, u, "")
		if first[u] == 200 {
			on++
		}
	}
	if len(first) < 900 {
		t.Fatalf("test setup made only %d distinct users", len(first))
	}
	onUsers := 0
	for _, c := range first {
		if c == 200 {
			onUsers++
		}
	}
	share := float64(onUsers) / float64(len(first))
	if share < 0.22 || share > 0.38 {
		t.Fatalf("a 30%% rollout reached %.0f%% of users", share*100)
	}
	for u, c := range first { // a second pass must give each user the same answer
		if got := callAs(t, srv, u, ""); got != c {
			t.Fatalf("user %s flipped from %d to %d", u, c, got)
		}
	}
	// 0% means nobody, 100% removes the limit
	admin(t, srv, "PUT", "/admin/features/reports", `{"percent":0}`)
	if got := callAs(t, srv, "alice", ""); got != 503 {
		t.Fatalf("0%%: %d", got)
	}
	admin(t, srv, "PUT", "/admin/features/reports", `{"percent":100}`)
	for i := 0; i < 20; i++ {
		if got := callAs(t, srv, "u"+string(rune('a'+i)), ""); got != 200 {
			t.Fatalf("100%%: %d", got)
		}
	}
	if _, b := admin(t, srv, "GET", "/admin/features", ""); strings.Contains(b, "percent") {
		t.Fatalf("a removed rollout must not be listed: %s", b)
	}
}

func TestRolloutDoesNotApplyToCallsBetweenFeatures(t *testing.T) {
	k := New(WithLogger(quiet))
	k.add("back", sdk.Op{Name: "work", Access: sdk.Internal, Handle: ok})
	if err := k.setRollout(context.Background(), "back", 0); err != nil {
		t.Fatal(err)
	}
	r := k.Dispatch(context.Background(), sdk.Request{Feature: "back", Op: "work", Caller: sdk.Caller{Kind: sdk.FromFeature, Feature: "front"}})
	if r.Status != 200 {
		t.Fatalf("an internal call must not be dropped by a rollout: %d", r.Status)
	}
}

func TestRolloutPercentValidation(t *testing.T) {
	_, srv := tenantKernel(t)
	for _, body := range []string{`{"percent":-1}`, `{"percent":101}`, `{"percent":"ten"}`, `{}`} {
		if c, _ := admin(t, srv, "PUT", "/admin/features/reports", body); c != 400 {
			t.Errorf("%s: %d, want 400", body, c)
		}
	}
}

func TestVersionAndCircuitAreListed(t *testing.T) {
	_, srv := tenantKernel(t, WithCircuitBreaker(CircuitBreaker{}))
	_, b := admin(t, srv, "GET", "/admin/features", "")
	var list []featureInfo
	if err := json.Unmarshal([]byte(b), &list); err != nil || len(list) != 1 {
		t.Fatalf("%v %s", err, b)
	}
	if list[0].Version != "2.3.1" || list[0].Circuit != "closed" {
		t.Fatalf("%+v", list[0])
	}
	_, b = admin(t, srv, "GET", "/admin/catalog", "")
	if !strings.Contains(b, `"version":"2.3.1"`) {
		t.Fatalf("the catalog must show the version: %s", b)
	}
}

func TestSettingsSurviveARestart(t *testing.T) {
	for name, mk := range map[string]func(t *testing.T) func() FlagStore{
		"file": func(t *testing.T) func() FlagStore {
			p := filepath.Join(t.TempDir(), "flags.json")
			return func() FlagStore { return NewFileFlags(p) }
		},
		"store": func(t *testing.T) func() FlagStore {
			s := memory.NewStore()
			return func() FlagStore { return NewStoreFlags(s) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			newStore := mk(t)
			_, srv := tenantKernel(t, WithFlagStore(newStore()))
			admin(t, srv, "PUT", "/admin/features/reports", `{"percent":0}`)
			admin(t, srv, "PUT", "/admin/features/reports/tenants/acme", `{"enabled":true}`)

			k2, srv2 := tenantKernel(t, WithFlagStore(newStore())) // a new process, same storage
			if err := k2.LoadFlags(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := callAs(t, srv2, "u", "acme"); got != 200 {
				t.Fatalf("the tenant switch was lost across a restart: %d", got)
			}
			if got := callAs(t, srv2, "u", "globex"); got != 503 {
				t.Fatalf("the 0%% rollout was lost across a restart: %d", got)
			}
		})
	}
}

// A flag store that cannot keep settings must say so, not silently drop them.
func TestFlagStoreWithoutSettingsAnswers501(t *testing.T) {
	type bare struct{ FlagStore }
	_, srv := tenantKernel(t, WithFlagStore(bare{NewMemoryFlags()}))
	if c, b := admin(t, srv, "PUT", "/admin/features/reports/tenants/acme", `{"enabled":true}`); c != 501 {
		t.Fatalf("%d %s", c, b)
	}
	if c, _ := admin(t, srv, "PUT", "/admin/features/reports", `{"percent":10}`); c != 501 {
		t.Fatalf("rollout: %d", c)
	}
	if c, _ := admin(t, srv, "PUT", "/admin/features/reports", `{"enabled":false}`); c != 200 {
		t.Fatalf("plain flags must keep working: %d", c)
	}
}

func TestTenantQuota(t *testing.T) {
	clk := newClock()
	k := New(WithLogger(quiet),
		WithAuthenticate(func(r *http.Request) sdk.Caller {
			return sdk.Caller{Kind: sdk.EndUser, Subject: r.Header.Get("X-User"), Tenant: r.Header.Get("X-Tenant")}
		}),
		WithRateLimits(RateLimits{
			PerTenant: RateRule{PerSecond: 1, Burst: 4},
			Tenants:   map[string]RateRule{"vip": {PerSecond: 100, Burst: 100}},
		}))
	k.now = clk.now
	k.add("reports", sdk.Op{Name: "run", Access: sdk.Public, Handle: ok})
	h := k.Handler()
	call := func(user, tenant string) int {
		r := httptest.NewRequest("POST", "/v1/reports/run", strings.NewReader("{}"))
		r.Header.Set("X-User", user)
		r.Header.Set("X-Tenant", tenant)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	// four different users of one tenant share one quota of 4
	allowed := 0
	for i := 0; i < 10; i++ {
		if call("user"+string(rune('a'+i)), "acme") == 200 {
			allowed++
		}
	}
	if allowed != 4 {
		t.Fatalf("a tenant's users share its quota: %d of 10 allowed, want 4", allowed)
	}
	if call("someone", "globex") != 200 {
		t.Fatal("another tenant has its own quota")
	}
	for i := 0; i < 50; i++ {
		if call("u"+string(rune('a'+i%26)), "vip") != 200 {
			t.Fatal("a tenant with its own, larger quota must get it")
		}
	}
}
