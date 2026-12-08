// cmd/kernelctl/authcheck_test.go

package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeAuthFiles(t *testing.T, cfg string) string {
	t.Helper()
	dir := t.TempDir()
	keys := "keys:\n- name: a\n  sha256: 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08\n  subject: partner:a\n"
	for name, body := range map[string]string{"auth.yaml": cfg, "keys.yaml": keys} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "auth.yaml")
}

const goodAuth = `providers:
  - name: idp
    jwt: {algorithm: HS256, secret_env: KERNELCTL_TEST_SECRET, issuer: me}
  - name: partners
    api_key: {keys_file: keys.yaml}
  - name: gateway
    trusted_header: {header: X-User, from_cidrs: [10.0.0.0/8]}
`

func TestAuthCheck(t *testing.T) {
	path := writeAuthFiles(t, goodAuth)

	// The secret is not set here: a full check fails, --no-env passes.
	if err := run([]string{"auth", "check", path}, io.Discard); err == nil || !strings.Contains(err.Error(), "KERNELCTL_TEST_SECRET") {
		t.Fatalf("missing secret: err = %v", err)
	}
	var out bytes.Buffer
	if err := run([]string{"auth", "check", "--no-env", path}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"is valid: 3 provider(s)", "idp", "HS256, issuer me", "partners", "api_key", "X-Api-Key", "10.0.0.0/8", "not checked"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}

	t.Setenv("KERNELCTL_TEST_SECRET", strings.Repeat("s", 32))
	out.Reset()
	if err := run([]string{"auth", "check", path}, &out); err != nil || strings.Contains(out.String(), "not checked") {
		t.Fatalf("full check: %v\n%s", err, out.String())
	}
}

func TestAuthCheckReportsMistakes(t *testing.T) {
	bad := writeAuthFiles(t, "providers:\n  - name: idp\n    jwt: {algorithm: HS256, secret_env: S, jwks_url: 'https://x/j'}\n")
	if err := run([]string{"auth", "check", "--no-env", bad}, io.Discard); err == nil || !strings.Contains(err.Error(), "idp") {
		t.Fatalf("err = %v", err)
	}
	for _, args := range [][]string{{"auth"}, {"auth", "nope"}, {"auth", "check"}, {"auth", "check", "a", "b"}, {"auth", "check", "--bogus", "a"}} {
		if err := run(args, io.Discard); err == nil {
			t.Errorf("%v should fail", args)
		}
	}
}
