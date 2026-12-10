// cmd/kernel/auth_setup_test.go

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
)

// whoFeature has one User operation that answers with the caller.
type whoFeature struct{}

func (whoFeature) Name() string { return "who" }
func (whoFeature) Init(h sdk.Host) error {
	h.Handle(sdk.Op{Name: "ami", Access: sdk.User, Handle: func(_ context.Context, r sdk.Request) sdk.Response {
		b, _ := json.Marshal(map[string]any{"kind": r.Caller.Kind, "subject": r.Caller.Subject, "tenant": r.Caller.Tenant, "scopes": r.Caller.Scopes})
		return sdk.Response{Status: 200, Body: b}
	}})
	return nil
}

const setupSecret = "setup-secret-setup-secret-setup-"

func env(vals map[string]string) func(string) string {
	return func(k string) string { return vals[k] }
}

// stockKernel wires sign-in exactly as run does, from the given environment.
func stockKernel(t *testing.T, vars map[string]string) (http.Handler, error) {
	t.Helper()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	chain, err := setupAuth(ctx, quiet, env(vars))
	if err != nil {
		return nil, err
	}
	k := kernel.New(kernel.WithLogger(quiet), kernel.WithAdminTokens(kernel.AdminToken{Name: "admin", Token: "admin-token", Scopes: []string{"*"}}),
		kernel.WithAuthenticate(chain.Authenticate), kernel.WithMetrics(chain),
		kernel.WithProtectedHeaders(chain.CredentialHeaders()...))
	if err := k.Use(whoFeature{}); err != nil {
		t.Fatal(err)
	}
	return k.Handler(), nil
}

func writeConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	h := sha256.Sum256([]byte("partner-key-123"))
	files := map[string]string{
		"keys.yaml": "keys:\n- name: acme\n  sha256: " + hex.EncodeToString(h[:]) + "\n  subject: partner:acme\n  tenant: acme\n  scopes: [catalog:read]\n",
		"auth.yaml": `providers:
  - name: partners
    api_key:
      keys_file: keys.yaml
  - name: gateway
    trusted_header:
      header: X-Authenticated-User
      from_cidrs: [10.0.0.0/8]
  - name: idp
    jwt:
      algorithm: HS256
      secret_env: SETUP_TEST_SECRET
      issuer: me
`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "auth.yaml")
}

func TestAuthConfigEndToEnd(t *testing.T) {
	h, err := stockKernel(t, map[string]string{"KERNEL_AUTH_CONFIG": writeConfig(t), "SETUP_TEST_SECRET": setupSecret})
	if err != nil {
		t.Fatal(err)
	}
	call := func(remote string, headers map[string]string) (int, string) {
		r := httptest.NewRequest("POST", "/v1/who/ami", nil)
		r.RemoteAddr = remote
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	token := sign([]byte(setupSecret), map[string]string{"alg": "HS256"},
		map[string]any{"sub": "u7", "iss": "me", "exp": time.Now().Add(time.Hour).Unix(), "scope": "orders:read"})

	cases := []struct {
		name    string
		remote  string
		headers map[string]string
		status  int
		subject string
	}{
		{"nothing is anonymous", "192.0.2.1:1", nil, 401, ""},
		{"api key", "192.0.2.1:1", map[string]string{"X-Api-Key": "partner-key-123"}, 200, `"subject":"partner:acme"`},
		{"jwt", "192.0.2.1:1", map[string]string{"Authorization": "Bearer " + token}, 200, `"subject":"u7"`},
		{"gateway from its network", "10.1.1.1:1", map[string]string{"X-Authenticated-User": "alice"}, 200, `"subject":"alice"`},
		{"gateway header from outside is stripped", "192.0.2.1:1", map[string]string{"X-Authenticated-User": "alice"}, 401, ""},
		// partners comes first and claims the request; its rejection is final,
		// even though the gateway header and the JWT are both good.
		{"no fall-through", "10.1.1.1:1", map[string]string{"X-Api-Key": "wrong", "X-Authenticated-User": "alice", "Authorization": "Bearer " + token}, 401, ""},
	}
	for _, tc := range cases {
		status, body := call(tc.remote, tc.headers)
		if status != tc.status || !strings.Contains(body, tc.subject) {
			t.Errorf("%s: %d %s, want %d %s", tc.name, status, body, tc.status, tc.subject)
		}
	}

	r := httptest.NewRequest("GET", "/metrics", nil)
	r.Header.Set("Authorization", "Bearer admin-token")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	for _, want := range []string{
		`kernel_auth_requests_total{provider="partners",result="accepted"} 1`,
		`kernel_auth_requests_total{provider="partners",result="rejected"} 1`,
		`kernel_auth_requests_total{provider="idp",result="accepted"} 1`,
		`kernel_auth_requests_total{provider="",result="none"} 2`,
	} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("/metrics lacks %s", want)
		}
	}
}

func TestAuthSetupRefusesMistakes(t *testing.T) {
	cfg := writeConfig(t)
	cases := map[string]map[string]string{
		"config and old variables": {"KERNEL_AUTH_CONFIG": cfg, "KERNEL_USER_TOKEN": "x", "SETUP_TEST_SECRET": setupSecret},
		"missing config file":      {"KERNEL_AUTH_CONFIG": filepath.Join(t.TempDir(), "nope.yaml")},
		"secret not set":           {"KERNEL_AUTH_CONFIG": cfg},
		"short old secret":         {"KERNEL_JWT_SECRET": "too-short"},
	}
	for name, vars := range cases {
		if _, err := stockKernel(t, vars); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := stockKernel(t, nil); err != nil {
		t.Errorf("nothing set means anonymous, not an error: %v", err)
	}
}

// keyReader is a feature that tries to read the API key header.
type keyReader struct{}

func (keyReader) Name() string { return "reader" }
func (keyReader) Init(h sdk.Host) error {
	h.Handle(sdk.Op{Name: "peek", Access: sdk.Public, Headers: []string{"X-Api-Key"},
		Handle: func(context.Context, sdk.Request) sdk.Response { return sdk.Response{Status: 204} }})
	return nil
}

// Finding 3: with an api_key provider, no operation may read the key header.
func TestStockKernelProtectsCredentialHeaders(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	chain, err := setupAuth(context.Background(), quiet, env(map[string]string{"KERNEL_AUTH_CONFIG": writeConfig(t), "SETUP_TEST_SECRET": setupSecret}))
	if err != nil {
		t.Fatal(err)
	}
	k := kernel.New(kernel.WithLogger(quiet), kernel.WithProtectedHeaders(chain.CredentialHeaders()...))
	if err := k.Use(keyReader{}); err == nil || !strings.Contains(err.Error(), "X-Api-Key") {
		t.Fatalf("an op that reads X-Api-Key must stop startup: %v", err)
	}
}
