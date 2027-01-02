// kernel/admin_test.go

package kernel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gopcorn/kernel/sdk"
)

type moveRequest struct {
	User   string `json:"user"`
	Amount int64  `json:"amount"`
	secret string //nolint:unused // not exported: must not appear in the catalog
}

func adminKernel(t *testing.T) (*Kernel, *httptest.Server) {
	t.Helper()
	k := New(WithLogger(quiet), WithAdminTokens(AdminToken{Name: "admin", Token: "s3cret", Scopes: []string{"*"}}))
	k.add("wallet", sdk.Op{Name: "credit", Access: sdk.Internal, Request: moveRequest{}, Handle: ok})
	k.add("echo", sdk.Op{Name: "say", Access: sdk.Public, Handle: ok})
	srv := httptest.NewServer(k.Handler())
	t.Cleanup(srv.Close)
	return k, srv
}

func do(t *testing.T, method, url, token, body string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := res.Body.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return res, sb.String()
}

func TestAdminNeedsTheToken(t *testing.T) {
	_, srv := adminKernel(t)
	for _, tok := range []string{"", "wrong"} {
		res, _ := do(t, "GET", srv.URL+"/admin/features", tok, "")
		if res.StatusCode != 401 {
			t.Errorf("token %q: status = %d, want 401", tok, res.StatusCode)
		}
	}
	res, _ := do(t, "GET", srv.URL+"/admin/features", "s3cret", "")
	if res.StatusCode != 200 {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
}

func TestNoAdminTokenRefusesEveryone(t *testing.T) {
	k := New(WithLogger(quiet)) // no token configured
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	res, _ := do(t, "GET", srv.URL+"/admin/features", "", "")
	if res.StatusCode != 401 {
		t.Fatalf("status = %d, want 401", res.StatusCode)
	}
}

func TestSwitchingAFeatureTakesEffectOnTheNextCall(t *testing.T) {
	k, srv := adminKernel(t)
	call := func() int {
		return k.Dispatch(context.Background(), sdk.Request{Feature: "echo", Op: "say"}).Status
	}
	if call() != 200 {
		t.Fatal("echo should start switched on")
	}
	res, _ := do(t, "PUT", srv.URL+"/admin/features/echo", "s3cret", `{"enabled": false}`)
	if res.StatusCode != 200 {
		t.Fatalf("PUT status = %d", res.StatusCode)
	}
	if got := call(); got != 503 {
		t.Fatalf("after switching off: status = %d, want 503", got)
	}
	do(t, "PUT", srv.URL+"/admin/features/echo", "s3cret", `{"enabled": true}`)
	if got := call(); got != 200 {
		t.Fatalf("after switching on: status = %d, want 200", got)
	}
}

func TestSwitchRejectsBadInput(t *testing.T) {
	_, srv := adminKernel(t)
	if res, _ := do(t, "PUT", srv.URL+"/admin/features/nope", "s3cret", `{"enabled": true}`); res.StatusCode != 404 {
		t.Errorf("unknown feature: status = %d, want 404", res.StatusCode)
	}
	if res, _ := do(t, "PUT", srv.URL+"/admin/features/echo", "s3cret", `{}`); res.StatusCode != 400 {
		t.Errorf("missing field: status = %d, want 400", res.StatusCode)
	}
}

func TestFlagsAreLoadedAtStart(t *testing.T) {
	flags := NewMemoryFlags()
	_ = flags.Save(context.Background(), "echo", false)
	k := New(WithLogger(quiet), WithFlagStore(flags))
	k.add("echo", sdk.Op{Name: "say", Access: sdk.Public, Handle: ok})
	if err := k.LoadFlags(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := k.Dispatch(context.Background(), sdk.Request{Feature: "echo", Op: "say"}).Status; got != 503 {
		t.Fatalf("status = %d, want 503", got)
	}
}

func TestCatalogListsOperationsAndFields(t *testing.T) {
	_, srv := adminKernel(t)
	res, body := do(t, "GET", srv.URL+"/admin/catalog", "s3cret", "")
	if res.StatusCode != 200 {
		t.Fatalf("status = %d", res.StatusCode)
	}
	var cat []featureCatalog
	if err := json.Unmarshal([]byte(body), &cat); err != nil {
		t.Fatal(err)
	}
	if len(cat) != 2 || cat[0].Name != "echo" || cat[1].Name != "wallet" {
		t.Fatalf("catalog = %+v", cat)
	}
	credit := cat[1].Ops[0]
	if credit.Name != "credit" || credit.Access != "internal" || len(credit.Request) != 2 {
		t.Fatalf("credit = %+v", credit)
	}
	if credit.Request[0].Name != "user" || credit.Request[1].Type != "int64" {
		t.Fatalf("fields = %+v", credit.Request)
	}
}
