// cmd/kernelctl/scaffold_test.go

package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// repoRoot is the kernel checkout this test runs in.
func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..")
}

// goIn runs the go tool in dir without the repository's go.work, as a user's project would.
func goIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

func newProject(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "shop")
	var out bytes.Buffer
	if err := run([]string{"new", "project", "example.com/acme/shop", dir, "--kernel-path", repoRoot(t)}, &out); err != nil {
		t.Fatal(err)
	}
	return dir
}

// The generated project must build, pass its own tests and vet clean.
func TestNewProjectBuildsAndPassesItsTests(t *testing.T) {
	dir := newProject(t)
	for _, f := range []string{"go.mod", "README.md", ".gitignore", "cmd/server/main.go", "features/hello/hello.go", "features/hello/hello_test.go", "auth.example.yaml"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Fatalf("missing %s", f)
		}
	}
	goIn(t, dir, "vet", "./...")
	goIn(t, dir, "test", "-race", "./...")
	goIn(t, dir, "build", "./...")
	// The example sign-in config must be valid as generated.
	if err := run([]string{"auth", "check", "--no-env", filepath.Join(dir, "auth.example.yaml")}, io.Discard); err != nil {
		t.Fatalf("auth.example.yaml: %v", err)
	}
}

func TestNewFeatureIsWiredIntoMainAndBuilds(t *testing.T) {
	dir := newProject(t)
	var out bytes.Buffer
	cwd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(cwd)
	for _, name := range []string{"orders", "billing"} {
		if err := run([]string{"new", "feature", name}, &out); err != nil {
			t.Fatal(err)
		}
	}
	main, _ := os.ReadFile(filepath.Join(dir, "cmd/server/main.go"))
	for _, want := range []string{`"example.com/acme/shop/features/orders"`, `must(k.Use(orders.Feature{}))`, `must(k.Use(billing.Feature{}))`, "// kernelctl:features"} {
		if !strings.Contains(string(main), want) {
			t.Fatalf("main.go lacks %q:\n%s", want, main)
		}
	}
	goIn(t, dir, "vet", "./...")
	goIn(t, dir, "test", "-race", "./...")

	// Every generated file is gofmt-clean, also main.go after the imports
	// were added (gofmt sorts them).
	if out := goIn(t, dir, "fmt", "./..."); strings.TrimSpace(out) != "" {
		t.Fatalf("gofmt changed generated files:\n%s", out)
	}
	if strings.Index(string(main), "/features/billing\"") > strings.Index(string(main), "/features/hello\"") {
		t.Fatalf("imports are not sorted:\n%s", main)
	}

	// the same feature twice, and bad names, are refused without touching files
	if err := run([]string{"new", "feature", "orders"}, &out); err == nil {
		t.Fatal("adding a feature twice must fail")
	}
	for _, bad := range []string{"", "Orders", "a-b", "go", "../x", "1abc"} {
		if err := run([]string{"new", "feature", bad}, &out); err == nil {
			t.Errorf("feature name %q must be refused", bad)
		}
	}
}

func TestNewProjectRefusesBadInput(t *testing.T) {
	var out bytes.Buffer
	root := repoRoot(t)
	for name, args := range map[string][]string{
		"bad module":     {"new", "project", "not a module", filepath.Join(t.TempDir(), "x"), "--kernel-path", root},
		"not a checkout": {"new", "project", "example.com/x", filepath.Join(t.TempDir(), "x"), "--kernel-path", t.TempDir()},
		"unknown flag":   {"new", "project", "example.com/x", "--bogus"},
		"no module":      {"new", "project"},
	} {
		if err := run(args, &out); err == nil {
			t.Errorf("%s should fail", name)
		}
	}
	// a directory that already has files is left alone
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("mine"), 0o644)
	if err := run([]string{"new", "project", "example.com/x", dir, "--kernel-path", root}, &out); err == nil {
		t.Fatal("a non-empty directory must be refused")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "keep.txt")); string(b) != "mine" {
		t.Fatal("an existing file was changed")
	}
}

func TestNewFeatureOutsideAProjectFails(t *testing.T) {
	cwd, _ := os.Getwd()
	os.Chdir(t.TempDir())
	defer os.Chdir(cwd)
	if err := run([]string{"new", "feature", "orders"}, &bytes.Buffer{}); err == nil {
		t.Fatal("no go.mod: must fail")
	}
}
