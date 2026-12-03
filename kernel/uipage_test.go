// kernel/uipage_test.go

package kernel

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAdminUIIsServedWithStrictHeaders(t *testing.T) {
	k := New(WithLogger(quiet), WithAdminToken("t"))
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
		s := string(b)
		for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function", "http://", "https://", "<script>", " onclick=", "style="} {
			if strings.Contains(s, bad) {
				t.Errorf("%s contains %q", file, bad)
			}
		}
	}
}
