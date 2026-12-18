package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeYAML(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "k.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConfigCheckAndPrint(t *testing.T) {
	p := writeYAML(t, "settings:\n  KERNEL_ADDR: ':1'\nfeatures:\n  pay:\n    timeout: 3s\n    api_key_env: K\n")
	var out bytes.Buffer
	if err := run([]string{"config", "check", p}, &out); err != nil || !strings.Contains(out.String(), "is valid") {
		t.Fatalf("%v %s", err, out.String())
	}
	out.Reset()
	if err := run([]string{"config", "print", p}, &out); err != nil || !strings.Contains(out.String(), "features.pay.timeout = 3s") {
		t.Fatalf("%v %s", err, out.String())
	}
}

func TestConfigCheckRefusesSecretsAndUnknownSections(t *testing.T) {
	for name, body := range map[string]string{
		"literal secret": "settings:\n  DATABASE_URL: postgres://u:p@h/d\n",
		"api key":        "features:\n  pay:\n    api_key: abc\n",
		"unknown":        "logg: {}\n",
		"not a mapping":  "- a\n",
	} {
		if err := run([]string{"config", "check", writeYAML(t, body)}, &bytes.Buffer{}); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestConfigPrintHidesSecrets(t *testing.T) {
	p := writeYAML(t, "settings:\n  DATABASE_URL_FILE: /run/x\nfeatures:\n  pay:\n    token_file: /run/t\n")
	var out bytes.Buffer
	if err := run([]string{"config", "print", p}, &out); err != nil {
		t.Fatal(err)
	}
	// the file names are references, not secrets, so they are shown
	if !strings.Contains(out.String(), "/run/x") {
		t.Fatal(out.String())
	}
}

func TestConfigDiff(t *testing.T) {
	a := writeYAML(t, "features:\n  p:\n    x: 1\n    y: 2\n")
	b := writeYAML(t, "features:\n  p:\n    x: 5\n    z: 3\n")
	var out bytes.Buffer
	if err := run([]string{"config", "diff", a, b}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"~ features.p.x: 1 -> 5", "- features.p.y = 2", "+ features.p.z = 3"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in\n%s", want, out.String())
		}
	}
}

func TestBuildCompilesTheConfigIn(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the kernel")
	}
	root, _ := filepath.Abs("../..")
	p := writeYAML(t, "settings:\n  KERNEL_RATE_LIMIT: '7:7'\nfeatures:\n  pay:\n    timeout: 3s\n")
	bin := filepath.Join(t.TempDir(), "kernel")
	var out bytes.Buffer
	if err := run([]string{"build", "--config", p, "-o", bin, "--kernel-path", root}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	got, err := exec.Command(bin, "-print-config").CombinedOutput()
	if err != nil || !strings.Contains(string(got), "settings.KERNEL_RATE_LIMIT = 7:7") {
		t.Fatalf("%v\n%s", err, got)
	}
	// a file named at run time layers on top of the compiled-in one
	over := writeYAML(t, "settings:\n  KERNEL_RATE_LIMIT: '9:9'\n")
	cmd := exec.Command(bin, "-config", over, "-print-config")
	got, _ = cmd.CombinedOutput()
	if !strings.Contains(string(got), "settings.KERNEL_RATE_LIMIT = 9:9") {
		t.Fatalf("external file should win:\n%s", got)
	}
}

func TestBuildRefusesAnInvalidConfig(t *testing.T) {
	root, _ := filepath.Abs("../..")
	p := writeYAML(t, "settings:\n  DATABASE_URL: postgres://u:p@h/d\n")
	if err := run([]string{"build", "--config", p, "-o", filepath.Join(t.TempDir(), "k"), "--kernel-path", root}, &bytes.Buffer{}); err == nil {
		t.Fatal("a literal secret must stop the build")
	}
}

func TestBuildWithoutLeavesBatteriesOut(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the kernel")
	}
	root, _ := filepath.Abs("../..")
	p := writeYAML(t, "features:\n  pay:\n    timeout: 3s\n")
	bin := filepath.Join(t.TempDir(), "kernel")
	var out bytes.Buffer
	if err := run([]string{"build", "--config", p, "-o", bin, "--kernel-path", root, "--without", "mongodb,kafka"}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "without: kafka, mongodb") {
		t.Fatalf("-version must name what was left out:\n%s", out.String())
	}
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), "MONGODB_URI=mongodb://127.0.0.1:1", "KERNEL_ADMIN_TOKEN=")
	got, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(got), "built without mongodb") {
		t.Fatalf("a setting of a battery that is not in the binary must say so: %v\n%s", err, got)
	}
}

func TestBuildWithoutRefusesWhatItCannotDo(t *testing.T) {
	root, _ := filepath.Abs("../..")
	bin := filepath.Join(t.TempDir(), "k")
	if err := run([]string{"build", "--config", writeYAML(t, "features: {}\n"), "-o", bin, "--kernel-path", root, "--without", "postgres"}, &bytes.Buffer{}); err == nil {
		t.Fatal("postgres cannot be left out")
	}
	if err := run([]string{"build", "--config", writeYAML(t, "temporal:\n  enabled: true\n"), "-o", bin, "--kernel-path", root, "--without", "temporal"}, &bytes.Buffer{}); err == nil {
		t.Fatal("a config that needs Temporal cannot be built without it")
	}
}
