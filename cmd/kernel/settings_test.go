package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gopcorn/kernel/kernel/config"
)

func load(t *testing.T, file string, environ ...string) *config.Config {
	t.Helper()
	path := ""
	if file != "" {
		path = filepath.Join(t.TempDir(), "k.yaml")
		if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c, err := loadConfig(path, environ)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDefaultConfigChangesNothing(t *testing.T) {
	c := load(t, "")
	kv, _ := c.Strings("settings")
	if len(kv) != 0 || len(c.Sections()) != 0 {
		t.Fatalf("the shipped default must be empty: %v %v", kv, c.Sections())
	}
}

func TestSettingsAreALayerUnderTheEnvironment(t *testing.T) {
	c := load(t, "settings:\n  KERNEL_ADDR: ':1'\n  KERNEL_ADMIN_ADDR: ':2'\n  DATABASE_URL_FILE: /x\n")
	env := map[string]string{"KERNEL_ADMIN_ADDR": ":9", "DATABASE_URL": "postgres://set"}
	set := map[string]string{}
	applied, err := applySettings(c, func(k string) (string, bool) { v, ok := env[k]; return v, ok },
		func(k, v string) error { set[k] = v; return nil }, false)
	if err != nil {
		t.Fatal(err)
	}
	// ADDR comes from the file; ADMIN_ADDR is in the environment; DATABASE_URL in the
	// environment hides DATABASE_URL_FILE from the file, so the kernel is not told to use both.
	if len(applied) != 1 || set["KERNEL_ADDR"] != ":1" {
		t.Fatalf("applied %v set %v", applied, set)
	}
}

func TestUnknownSectionStops(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.yaml")
	os.WriteFile(path, []byte("logg: {}\n"), 0o600)
	if _, err := loadConfig(path, nil); err == nil || !strings.Contains(err.Error(), "logg") {
		t.Fatalf("got %v", err)
	}
}

func TestLiteralSecretStops(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.yaml")
	os.WriteFile(path, []byte("settings:\n  DATABASE_URL: postgres://u:p@h/d\n"), 0o600)
	if _, err := loadConfig(path, nil); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("got %v", err)
	}
}

func TestBadSettingName(t *testing.T) {
	c := load(t, "settings:\n  lower: x\n")
	if _, err := applySettings(c, func(string) (string, bool) { return "", false }, func(k, v string) error { return nil }, false); err == nil {
		t.Fatal("want an error")
	}
}

func TestConfigPathFromArgs(t *testing.T) {
	t.Setenv("KERNEL_CONFIG", "/env.yaml")
	cases := map[string][]string{
		"/a.yaml":   {"-config", "/a.yaml"},
		"/b.yaml":   {"--config=/b.yaml", "-addr", ":1"},
		"/env.yaml": {"-addr", ":1"},
	}
	for want, args := range cases {
		if got := configPathFromArgs(args); got != want {
			t.Errorf("%v: got %q want %q", args, got, want)
		}
	}
}

func TestSealedFileWinsOverEnvironment(t *testing.T) {
	c := load(t, "settings:\n  KERNEL_RATE_LIMIT: '5:5'\n  KERNEL_ADDR: ':1'\n  DATABASE_URL_FILE: /x\n")
	env := map[string]string{"KERNEL_RATE_LIMIT": "999", "KERNEL_ADDR": ":9", "DATABASE_URL_FILE": "/env"}
	set := map[string]string{}
	_, err := applySettings(c, func(k string) (string, bool) { v, ok := env[k]; return v, ok },
		func(k, v string) error { set[k] = v; return nil }, true)
	if err != nil {
		t.Fatal(err)
	}
	if set["KERNEL_RATE_LIMIT"] != "5:5" {
		t.Fatalf("sealed: the file must win, set=%v", set)
	}
	if _, ok := set["KERNEL_ADDR"]; ok {
		t.Fatalf("addresses stay under the operator's control: %v", set)
	}
	if _, ok := set["DATABASE_URL_FILE"]; ok {
		t.Fatalf("secrets stay under the operator's control: %v", set)
	}
}

func TestRunnersSectionValidated(t *testing.T) {
	write := func(body string) string {
		path := filepath.Join(t.TempDir(), "k.yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	c, err := loadConfig(write("runners:\n  restart: always\n  backoff_min: 2s\n  per_feature:\n    orders: { restart: never }\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateConfig(c); err != nil {
		t.Fatal(err)
	}
	c, err = loadConfig(write("runners:\n  restart: sometimes\n"), nil)
	if err == nil {
		err = validateConfig(c)
	}
	if err == nil || !strings.Contains(err.Error(), "restart") {
		t.Fatalf("a bad restart policy must be refused, got %v", err)
	}
}

func TestTemporalSectionValidated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.yaml")
	for body, wantErr := range map[string]string{
		"temporal:\n  enabled: true\n  address: t:7233\n  tls: { enabled: true }\n": "",
		"temporal:\n  api_key_file: /k\n":                                           "tls.enabled",
		"temporal:\n  tls: { cert_file: c }\n":                                      "tls",
		"temporal:\n  nope: 1\n":                                                    "nope",
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := loadConfig(path, nil)
		if err == nil {
			err = validateConfig(c)
		}
		if (wantErr == "") != (err == nil) || (wantErr != "" && !strings.Contains(err.Error(), wantErr)) {
			t.Errorf("%q: got %v, want %q", body, err, wantErr)
		}
	}
}
