// cmd/kernel/ops_test.go

package main

import (
	"strings"
	"time"

	"github.com/gopcorn/kernel/kernel"
	"os"
	"path/filepath"
	"testing"
)

func TestParseRateLimits(t *testing.T) {
	rl, err := parseRateLimits("50:100", "echo.say=5:10; wallet.pay=1")
	if err != nil {
		t.Fatal(err)
	}
	if rl.Default.PerSecond != 50 || rl.Default.Burst != 100 {
		t.Fatalf("default %+v", rl.Default)
	}
	if r := rl.Ops["echo.say"]; r.PerSecond != 5 || r.Burst != 10 {
		t.Fatalf("echo.say %+v", r)
	}
	if r := rl.Ops["wallet.pay"]; r.PerSecond != 1 || r.Burst != 1 {
		t.Fatalf("a rule without a burst uses the rate: %+v", r)
	}
	if rl, err := parseRateLimits("", ""); rl != nil || err != nil {
		t.Fatal("no settings means no limiting")
	}
	for _, bad := range [][2]string{{"x", ""}, {"0", ""}, {"-1:5", ""}, {"5:0", ""}, {"", "noop=1:1"}, {"", "a.b"}, {"", "a.b=zero"}} {
		if _, err := parseRateLimits(bad[0], bad[1]); err == nil {
			t.Errorf("%q / %q should be refused", bad[0], bad[1])
		}
	}
}

func TestLoadAdminTokens(t *testing.T) {
	dir := t.TempDir()
	write := func(s string) string {
		p := filepath.Join(dir, "t.json")
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	got, err := loadAdminTokens(write(`[{"name":"ops","token":"0123456789abcdef","scopes":["read","flags:write"]}]`))
	if err != nil || len(got) != 1 || got[0].Name != "ops" || len(got[0].Scopes) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	for name, body := range map[string]string{
		"short token":  `[{"name":"a","token":"short","scopes":["read"]}]`,
		"no scopes":    `[{"name":"a","token":"0123456789abcdef","scopes":[]}]`,
		"no name":      `[{"token":"0123456789abcdef","scopes":["read"]}]`,
		"duplicate":    `[{"name":"a","token":"0123456789abcdef","scopes":["read"]},{"name":"a","token":"fedcba9876543210","scopes":["read"]}]`,
		"not an array": `{"name":"a"}`,
	} {
		if _, err := loadAdminTokens(write(body)); err == nil {
			t.Errorf("%s should be refused", name)
		}
	}
	if _, err := loadAdminTokens(filepath.Join(dir, "missing.json")); err == nil {
		t.Error("a missing file must be an error")
	}
}

func TestAdminLockoutSettingAndTokenExpiry(t *testing.T) {
	for in, want := range map[string]kernel.AdminLockout{"": {}, "off": {Failures: -1}, "3:1m:30m": {Failures: 3, Window: time.Minute, Block: 30 * time.Minute}} {
		got, err := parseAdminLockout(in)
		if err != nil || got != want {
			t.Errorf("%q: %+v %v", in, got, err)
		}
	}
	for _, bad := range []string{"on", "5", "0:1m:1m", "5:x:1m", "5:1m:-1s"} {
		if _, err := parseAdminLockout(bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	d, err := parseExpiry("2027-03-01")
	if err != nil || !d.Equal(time.Date(2027, 3, 1, 23, 59, 59, 0, time.UTC)) {
		t.Fatalf("a date is the end of that day: %v %v", d, err)
	}
	if r, err := parseExpiry("2027-03-01T12:00:00Z"); err != nil || r.Hour() != 12 {
		t.Fatalf("%v %v", r, err)
	}
	if _, err := parseExpiry("next week"); err == nil {
		t.Fatal("a bad date must be refused")
	}
	// A tokens file with a bad expiry stops startup.
	path := filepath.Join(t.TempDir(), "tokens.json")
	os.WriteFile(path, []byte(`[{"name":"a","token":"a-token-0123456789abc","scopes":["read"],"expires":"soon"}]`), 0o600)
	if _, err := loadAdminTokens(path); err == nil || !strings.Contains(err.Error(), "expires") {
		t.Fatalf("%v", err)
	}
	os.WriteFile(path, []byte(`[{"name":"a","token":"a-token-0123456789abc","scopes":["read"],"expires":"2027-03-01"}]`), 0o600)
	ts, err := loadAdminTokens(path)
	if err != nil || ts[0].Expires.IsZero() {
		t.Fatalf("%v %v", ts, err)
	}
}
