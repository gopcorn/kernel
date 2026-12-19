// kernel/split_test.go

package kernel

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gopcorn/kernel/sdk"
)

type splitFeature struct{}

func (splitFeature) Name() string { return "split" }
func (splitFeature) Init(h sdk.Host) error {
	h.Handle(sdk.Op{Name: "run", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response {
		return sdk.Response{Status: 200, Body: []byte(`{}`)}
	}})
	return nil
}

// The public handler has no admin routes, the admin handler has no operations,
// and Handler still serves everything.
func TestPublicAndAdminHandlersAreSeparate(t *testing.T) {
	k := New(WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), WithAdminTokens(AdminToken{Name: "admin", Token: "a-long-admin-token-123", Scopes: []string{"*"}}))
	if err := k.Use(splitFeature{}); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	call := func(h http.Handler, method, path string) int {
		r := httptest.NewRequest(method, path, strings.NewReader(""))
		r.Header.Set("Authorization", "Bearer a-long-admin-token-123")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	pub, adm, all := k.PublicHandler(), k.AdminHandler(), k.Handler()
	for _, path := range []string{"/admin/features", "/admin/whoami", "/metrics", "/admin/metrics", "/admin/catalog"} {
		if c := call(pub, "GET", path); c != 404 {
			t.Errorf("public port: GET %s = %d, want 404", path, c)
		}
		if c := call(adm, "GET", path); c == 404 {
			t.Errorf("admin port: GET %s = 404", path)
		}
		if c := call(all, "GET", path); c == 404 {
			t.Errorf("combined handler: GET %s = 404", path)
		}
	}
	for _, h := range []http.Handler{pub, adm, all} { // the dashboard moved to its own service in v2.0.0
		if c := call(h, "GET", "/admin/ui"); c != 404 {
			t.Errorf("GET /admin/ui = %d, want 404", c)
		}
	}
	if c := call(pub, "POST", "/v1/split/run"); c != 200 {
		t.Errorf("public port: operation = %d, want 200", c)
	}
	if c := call(adm, "POST", "/v1/split/run"); c == 200 {
		t.Errorf("admin port must not serve operations, got %d", c)
	}
	for _, h := range []http.Handler{pub, adm, all} {
		if c := call(h, "GET", "/healthz"); c != 200 {
			t.Errorf("healthz = %d", c)
		}
	}
}
