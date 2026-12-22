// cmd/kernelctl/scaffold_test.go

package main

import (
	"bytes"
	"encoding/json"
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

// newProject makes the default project (features in their own process).
func newProject(t *testing.T) string { return newProjectWith(t) }

func newProjectWith(t *testing.T, flags ...string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "shop")
	var out bytes.Buffer
	args := append([]string{"new", "project", "example.com/acme/shop", dir, "--kernel-path", repoRoot(t)}, flags...)
	if err := run(args, &out); err != nil {
		t.Fatal(err)
	}
	return dir
}

// The generated project must build, pass its own tests and vet clean.
func TestNewProjectBuildsAndPassesItsTests(t *testing.T) {
	dir := newProject(t)
	for _, f := range []string{"go.mod", "README.md", ".gitignore", "cmd/features/main.go", "features/hello/hello.go", "features/hello/hello_test.go", "auth.example.yaml", "kernel.env.example", "admin-tokens.example.json"} {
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

// The embedded layout keeps working: kernel in cmd/server.
func TestNewEmbeddedProjectBuildsAndTakesFeatures(t *testing.T) {
	dir := newProjectWith(t, "--embedded")
	if _, err := os.Stat(filepath.Join(dir, "cmd/server/main.go")); err != nil {
		t.Fatal("missing cmd/server/main.go")
	}
	cwd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(cwd)
	if err := run([]string{"new", "feature", "orders"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	main, _ := os.ReadFile(filepath.Join(dir, "cmd/server/main.go"))
	if !strings.Contains(string(main), "must(k.Use(orders.Feature{}))") {
		t.Fatalf("not wired:\n%s", main)
	}
	goIn(t, dir, "vet", "./...")
	goIn(t, dir, "test", "-race", "./...")
	if out := goIn(t, dir, "fmt", "./..."); strings.TrimSpace(out) != "" {
		t.Fatalf("gofmt changed generated files:\n%s", out)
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
	main, _ := os.ReadFile(filepath.Join(dir, "cmd/features/main.go"))
	for _, want := range []string{`"example.com/acme/shop/features/orders"`, "orders.Feature{},", "billing.Feature{},", "// kernelctl:features"} {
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

func TestNewWorkflowBuildsAndItsTestPasses(t *testing.T) {
	dir := newProject(t)
	var out bytes.Buffer
	cwd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(cwd)
	if err := run([]string{"new", "feature", "payment"}, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run([]string{"new", "workflow", "payment", "collect_money"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "declareCollectMoney(h)") {
		t.Fatalf("the user must be told the line to add:\n%s", out.String())
	}
	// Wire it into Init, as the message says, then build and test.
	path := filepath.Join(dir, "features/payment/payment.go")
	src, _ := os.ReadFile(path)
	i := strings.Index(string(src), "h.Handle(")
	if i < 0 {
		t.Fatalf("no h.Handle in the feature template:\n%s", src)
	}
	os.WriteFile(path, []byte(string(src[:i])+"declareCollectMoney(h)\n\t"+string(src[i:])), 0o644)
	goIn(t, dir, "vet", "./...")
	goIn(t, dir, "test", "-race", "./features/payment/")
	if out := goIn(t, dir, "fmt", "./..."); strings.TrimSpace(out) != "" {
		t.Fatalf("gofmt changed generated files:\n%s", out)
	}
	if err := run([]string{"new", "workflow", "payment", "collect_money"}, &out); err == nil {
		t.Fatal("a second scaffold must not overwrite")
	}
	for _, args := range [][]string{{"new", "workflow", "nope", "x"}, {"new", "workflow", "payment", "Bad"}, {"new", "workflow", "payment"}} {
		if err := run(args, &out); err == nil {
			t.Errorf("%v must fail", args)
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

func TestDevEnvReadsTheFileAndKeepsTheEnvironment(t *testing.T) {
	file := filepath.Join(t.TempDir(), "kernel.env")
	os.WriteFile(file, []byte("# c\nREDIS_URL=redis://x\nexport KAFKA_BROKERS=\"a:9092\"\nDATABASE_URL=from-file\n"), 0o644)
	env, err := devEnv([]string{"DATABASE_URL=from-env"}, file)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(env, "\n")
	for _, want := range []string{"DATABASE_URL=from-env", "REDIS_URL=redis://x", "KAFKA_BROKERS=a:9092"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, "from-file") {
		t.Error("the file must not override the environment")
	}
	os.WriteFile(file, []byte("bad line\n"), 0o644)
	if _, err := devEnv(nil, file); err == nil {
		t.Error("a line without = must be refused")
	}
}

func TestDevTokensWritesAFileOnlyWhenNoneIsSet(t *testing.T) {
	dir := t.TempDir()
	env, err := devTokens([]string{"A=b"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	want := "KERNEL_ADMIN_TOKENS_FILE=" + filepath.Join(dir, "admin-tokens.json")
	if env[len(env)-1] != want {
		t.Fatalf("got %v, want last %q", env, want)
	}
	data, err := os.ReadFile(filepath.Join(dir, "admin-tokens.json"))
	if err != nil || !strings.Contains(string(data), devAdminToken) {
		t.Fatalf("tokens file: %q, %v", data, err)
	}
	own := []string{"KERNEL_ADMIN_TOKENS_FILE=/etc/k/t.json"}
	if got, _ := devTokens(own, t.TempDir()); len(got) != 1 {
		t.Errorf("a file that is set must stay: %v", got)
	}
}

func TestDevEnvSetsKernelEnvDevelopmentWhenUnset(t *testing.T) {
	file := filepath.Join(t.TempDir(), "kernel.env")
	count := func(env []string) (n int, last string) {
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, "KERNEL_ENV="); ok {
				n, last = n+1, v
			}
		}
		return n, last
	}
	for _, c := range []struct {
		name, file string
		base       []string
		want       string
	}{
		{"unset", "", nil, "development"},
		{"file sets it", "KERNEL_ENV=staging\n", nil, "staging"},
		{"environment wins over the file", "KERNEL_ENV=staging\n", []string{"KERNEL_ENV=production"}, "production"},
		{"empty in the environment is kept", "", []string{"KERNEL_ENV="}, ""},
	} {
		os.WriteFile(file, []byte(c.file), 0o644)
		env, err := devEnv(c.base, file)
		if err != nil {
			t.Fatal(err)
		}
		if n, got := count(env); n != 1 || got != c.want {
			t.Errorf("%s: %d values, last %q, want %q", c.name, n, got, c.want)
		}
	}
}

func TestAdminHTTPClientReadsTLSSettings(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if hc, err := adminHTTPClient(env(nil)); err != nil || hc.Transport != nil {
		t.Fatalf("no settings: plain client expected, got %v %v", hc.Transport, err)
	}
	for name, m := range map[string]map[string]string{
		"missing CA file":  {"KERNEL_CACERT": "/nope.pem"},
		"cert without key": {"KERNEL_CLIENT_CERT": "a"},
		"key without cert": {"KERNEL_CLIENT_KEY": "a"},
		"CA with no certs": {"KERNEL_CACERT": os.DevNull},
	} {
		if _, err := adminHTTPClient(env(m)); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
}

func TestProjectFilesHaveAnAdminTokensExampleAndNoSingleToken(t *testing.T) {
	var list []struct {
		Name, Token string
		Scopes      []string
	}
	if err := json.Unmarshal([]byte(adminTokensExample), &list); err != nil || len(list) == 0 {
		t.Fatalf("admin-tokens.example.json is not a list of tokens: %v", err)
	}
	for _, f := range list {
		if f.Name == "" || len(f.Token) < 16 || len(f.Scopes) == 0 {
			t.Errorf("bad entry %+v", f)
		}
	}
	for name, body := range projectFiles {
		if strings.Contains(body, "KERNEL_ADMIN_TOKEN=") || strings.Contains(body, "KERNEL_ADMIN_TOKEN ") {
			t.Errorf("%s mentions KERNEL_ADMIN_TOKEN", name)
		}
	}
	if !strings.Contains(kernelEnvExample, "KERNEL_ADMIN_TOKENS_FILE") {
		t.Error("kernel.env.example has no KERNEL_ADMIN_TOKENS_FILE entry")
	}
}
