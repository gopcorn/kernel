// kernel/opswitch_test.go

package kernel

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/gopcorn/kernel/sdk"
)

func TestOperationSwitchOffAndOn(t *testing.T) {
	k, srv := adminKernel(t)
	call := func(op string) int {
		return k.Dispatch(context.Background(), sdk.Request{Feature: "echo", Op: op, Caller: sdk.Caller{Kind: sdk.FromFeature}}).Status
	}
	k.add("twin", sdk.Op{Name: "a", Access: sdk.Public, Handle: ok}, sdk.Op{Name: "b", Access: sdk.Public, Handle: ok})

	if res, _ := do(t, "PUT", srv.URL+"/admin/operations/echo/say", "s3cret", `{"enabled":false}`); res.StatusCode != 200 {
		t.Fatalf("switch off: status %d", res.StatusCode)
	}
	if got := call("say"); got != 503 {
		t.Errorf("off operation: status = %d, want 503", got)
	}
	do(t, "PUT", srv.URL+"/admin/operations/twin/a", "s3cret", `{"enabled":false}`)
	twin := func(op string) int {
		return k.Dispatch(context.Background(), sdk.Request{Feature: "twin", Op: op, Caller: sdk.Caller{Kind: sdk.FromFeature}}).Status
	}
	if twin("a") != 503 || twin("b") != 200 {
		t.Errorf("twin.a = %d, twin.b = %d; want 503 and 200 (only the named operation is off)", twin("a"), twin("b"))
	}
	res := k.Dispatch(context.Background(), sdk.Request{Feature: "echo", Op: "say", Caller: sdk.Caller{Kind: sdk.FromFeature}})
	if code := errorCode(res.Body); code != "operation_off" {
		t.Errorf("error code = %q, want operation_off", code)
	}

	_, body := do(t, "GET", srv.URL+"/admin/catalog", "s3cret", "")
	var cat []struct {
		Name string `json:"name"`
		Ops  []struct {
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
		} `json:"ops"`
	}
	if err := json.Unmarshal([]byte(body), &cat); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, f := range cat {
		for _, o := range f.Ops {
			seen[f.Name+"."+o.Name] = o.Enabled
		}
	}
	if seen["echo.say"] || seen["twin.a"] || !seen["twin.b"] {
		t.Errorf("catalog enabled flags = %v", seen)
	}

	do(t, "PUT", srv.URL+"/admin/operations/echo/say", "s3cret", `{"enabled":true}`)
	if got := call("say"); got != 200 {
		t.Errorf("after switching on: status = %d, want 200", got)
	}
}

func TestOperationSwitchChecksInput(t *testing.T) {
	_, srv := adminKernel(t)
	for _, c := range []struct {
		path, body string
		want       int
	}{
		{"/admin/operations/nope/say", `{"enabled":false}`, 404},
		{"/admin/operations/echo/nope", `{"enabled":false}`, 404},
		{"/admin/operations/echo/say", `{}`, 400},
	} {
		if res, _ := do(t, "PUT", srv.URL+c.path, "s3cret", c.body); res.StatusCode != c.want {
			t.Errorf("%s %s: status = %d, want %d", c.path, c.body, res.StatusCode, c.want)
		}
	}
	if res, _ := do(t, "PUT", srv.URL+"/admin/operations/echo/say", "", `{"enabled":false}`); res.StatusCode != 401 {
		t.Errorf("no token: status = %d, want 401", res.StatusCode)
	}
}

func TestOperationSwitchScopes(t *testing.T) {
	k := New(WithLogger(quiet), WithAdminTokens(
		AdminToken{Name: "viewer", Token: "viewer-token-0123456789", Scopes: []string{"read"}},
		AdminToken{Name: "echo-owner", Token: "echo-token-0123456789", Scopes: []string{"flags:write:echo"}},
	))
	k.add("echo", sdk.Op{Name: "say", Access: sdk.Public, Handle: ok})
	k.add("wallet", sdk.Op{Name: "pay", Access: sdk.Public, Handle: ok})
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	put := func(tok, feature string) int {
		res, _ := do(t, "PUT", srv.URL+"/admin/operations/"+feature+"/"+map[string]string{"echo": "say", "wallet": "pay"}[feature], tok, `{"enabled":false}`)
		return res.StatusCode
	}
	if c := put("viewer-token-0123456789", "echo"); c != 403 {
		t.Errorf("read-only token: status = %d, want 403", c)
	}
	if c := put("echo-token-0123456789", "wallet"); c != 403 {
		t.Errorf("token for another feature: status = %d, want 403", c)
	}
	if c := put("echo-token-0123456789", "echo"); c != 200 {
		t.Errorf("token for this feature: status = %d, want 200", c)
	}
}

func TestOperationSwitchSurvivesRestart(t *testing.T) {
	store := NewMemoryFlags()
	a := New(WithLogger(quiet), WithFlagStore(store))
	a.add("echo", sdk.Op{Name: "say", Access: sdk.Public, Handle: ok})
	if err := a.setOp(context.Background(), "echo", "say", false); err != nil {
		t.Fatal(err)
	}
	b := New(WithLogger(quiet), WithFlagStore(store))
	b.add("echo", sdk.Op{Name: "say", Access: sdk.Public, Handle: ok})
	if err := b.LoadFlags(context.Background()); err != nil {
		t.Fatal(err)
	}
	if b.opEnabled("echo", "say") {
		t.Error("the switch was not loaded after a restart")
	}
}
