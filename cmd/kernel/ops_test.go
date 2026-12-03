// cmd/kernel/ops_test.go

package main

import (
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
