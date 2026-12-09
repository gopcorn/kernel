// kernel/secrets_test.go

package kernel

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

type hooked struct{}

func (hooked) Name() string { return "hooked" }
func (hooked) Init(h sdk.Host) error {
	h.Handle(sdk.Op{Name: "event", Access: sdk.Public,
		Guards: []sdk.Guard{sdk.HMACSHA256("X-Sig", "HOOK_SECRET", sdk.HMACOptions{})},
		Handle: func(context.Context, sdk.Request) sdk.Response { return sdk.Response{Status: 200} }})
	return nil
}

func sign(secret, body string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(body))
	return hex.EncodeToString(m.Sum(nil))
}

// A secret in a file (HOOK_SECRET_FILE) is read at startup, and ReloadSecrets
// reads it again: the old value stops working and the new one starts.
func TestSecretFromAFileAndReload(t *testing.T) {
	file := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(file, []byte("first-secret-0123456789\n"), 0o600)
	t.Setenv("HOOK_SECRET_FILE", file)
	k := New(WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
	if err := k.Use(hooked{}); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	post := func(secret string) int {
		r := httptest.NewRequest("POST", "/v1/hooked/event", strings.NewReader(`{"a":1}`))
		r.Header.Set("X-Sig", sign(secret, `{"a":1}`))
		w := httptest.NewRecorder()
		k.Handler().ServeHTTP(w, r)
		return w.Code
	}
	if post("first-secret-0123456789") != 200 || post("second-secret-0123456789") != 401 {
		t.Fatal("the secret in the file must be the one that works")
	}
	os.WriteFile(file, []byte("second-secret-0123456789"), 0o600)
	if post("first-secret-0123456789") != 200 {
		t.Fatal("nothing changes before a reload")
	}
	if err := k.ReloadSecrets(); err != nil {
		t.Fatal(err)
	}
	if post("second-secret-0123456789") != 200 || post("first-secret-0123456789") != 401 {
		t.Fatal("after the reload, the new secret works and the old one does not")
	}
	// A file that is gone keeps the old secret, and the error is reported.
	os.Remove(file)
	if err := k.ReloadSecrets(); err == nil {
		t.Fatal("a missing file must be an error")
	}
	if post("second-secret-0123456789") != 200 {
		t.Fatal("the old secret must stay in use")
	}
	time.Sleep(0)
}

func TestLookupSecretPrefersTheVariable(t *testing.T) {
	file := filepath.Join(t.TempDir(), "s")
	os.WriteFile(file, []byte("from-file-0123456789"), 0o600)
	t.Setenv("X_SECRET_FILE", file)
	if v, ok := LookupSecret("X_SECRET"); !ok || v != "from-file-0123456789" {
		t.Fatalf("%q %v", v, ok)
	}
	t.Setenv("X_SECRET", "from-env-0123456789")
	if v, _ := LookupSecret("X_SECRET"); v != "from-env-0123456789" {
		t.Fatalf("the variable wins: %q", v)
	}
	if _, ok := LookupSecret("NOTHING_SET_HERE"); ok {
		t.Fatal("an unset secret is not found")
	}
}
