// kernel/uipage_test.go

package kernel

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAdminUIIsServedWithStrictHeaders(t *testing.T) {
	k := New(WithLogger(quiet), WithAdminTokens(AdminToken{Name: "admin", Token: "t", Scopes: []string{"*"}}))
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()

	for path, wantType := range map[string]string{
		"/admin/ui":           "text/html",
		"/admin/ui/app.js":    "text/javascript",
		"/admin/ui/style.css": "text/css",
	} {
		res, body := do(t, "GET", srv.URL+path, "", "") // no token: the page itself holds no secrets
		if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), wantType) || len(body) < 100 {
			t.Fatalf("%s: %d %q (%d bytes)", path, res.StatusCode, res.Header.Get("Content-Type"), len(body))
		}
		csp := res.Header.Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'none'", "script-src 'self'", "frame-ancestors 'none'"} {
			if !strings.Contains(csp, want) {
				t.Errorf("%s: CSP %q lacks %s", path, csp, want)
			}
		}
		if res.Header.Get("X-Frame-Options") != "DENY" || res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: missing hardening headers: %v", path, res.Header)
		}
	}
}

// The page must never turn server data into HTML, and must load nothing from outside.
func TestAdminUIHasNoInjectionSinks(t *testing.T) {
	for _, file := range []string{"index.html", "app.js", "style.css"} {
		b, err := uiFiles.ReadFile("ui/" + file)
		if err != nil {
			t.Fatal(err)
		}
		// The SVG namespace names a kind of element. It is an identifier, not an address that the page loads.
		s := strings.ReplaceAll(string(b), "http://www.w3.org/2000/svg", "")
		for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function", "http://", "https://", "<script>", " onclick=", "style="} {
			if strings.Contains(s, bad) {
				t.Errorf("%s contains %q", file, bad)
			}
		}
	}
}

// The page asks who it is signed in as. Any valid token may ask; the answer
// names the token and its scopes, never the token itself.
func TestWhoami(t *testing.T) {
	k := New(WithLogger(quiet), WithAdminTokens(
		AdminToken{Name: "ops", Token: "ops-token-0123456789", Scopes: []string{"read", "flags:write", "metrics"}},
		AdminToken{Name: "nothing", Token: "bare-token-0123456789", Scopes: nil}))
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()

	res, body := do(t, "GET", srv.URL+"/admin/whoami", "ops-token-0123456789", "")
	if res.StatusCode != 200 || strings.TrimSpace(body) != `{"name":"ops","scopes":["flags:write","metrics","read"]}` {
		t.Fatalf("ops: %d %s", res.StatusCode, body)
	}
	if strings.Contains(body, "ops-token") {
		t.Fatal("the token itself must never be returned")
	}
	if res, body := do(t, "GET", srv.URL+"/admin/whoami", "bare-token-0123456789", ""); res.StatusCode != 200 || !strings.Contains(body, `"name":"nothing"`) {
		t.Fatalf("a token with no scopes may still ask: %d %s", res.StatusCode, body)
	}
	for _, tok := range []string{"", "wrong"} {
		if res, _ := do(t, "GET", srv.URL+"/admin/whoami", tok, ""); res.StatusCode != 401 {
			t.Fatalf("token %q: %d", tok, res.StatusCode)
		}
	}
}
