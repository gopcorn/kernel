// cmd/kernelctl/scaffold.go

package main

import (
	"bytes"
	"errors"
	"fmt"
	"go/format"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"text/template"
)

type scaffoldOptions struct {
	Module     string
	Dir        string
	KernelPath string // a local checkout of the kernel repository, for development
	NoGet      bool
	Embedded   bool // the kernel runs inside cmd/server, as in earlier versions
}

var (
	moduleRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~-]*(/[A-Za-z0-9._~-]+)*$`)
	featureRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)
)

// goKeywords cannot be used as a package name.
var goKeywords = map[string]bool{
	"break": true, "case": true, "chan": true, "const": true, "continue": true, "default": true, "defer": true,
	"else": true, "fallthrough": true, "for": true, "func": true, "go": true, "goto": true, "if": true,
	"import": true, "interface": true, "map": true, "package": true, "range": true, "return": true,
	"select": true, "struct": true, "switch": true, "type": true, "var": true,
}

func checkFeatureName(name string) error {
	if !featureRE.MatchString(name) {
		return fmt.Errorf("feature name %q must be lowercase letters, digits and _, starting with a letter", name)
	}
	if goKeywords[name] {
		return fmt.Errorf("feature name %q is a Go keyword and cannot be a package name", name)
	}
	return nil
}

type projectData struct {
	Module     string
	GoVersion  string
	KernelPath string
	Feature    string
	Title      string
	Embedded   bool
}

func goVersion() string { return strings.TrimPrefix(runtime.Version(), "go") }

func render(name, text string, data any) ([]byte, error) {
	t, err := template.New(name).Delims("<<", ">>").Parse(text)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := t.Execute(&b, data); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// writeFiles renders every file and writes it, refusing to touch a file that exists.
func writeFiles(root string, files map[string]string, data any) error {
	for rel := range files {
		if _, err := os.Stat(filepath.Join(root, rel)); err == nil {
			return fmt.Errorf("%s already exists; kernelctl will not overwrite it", filepath.Join(root, rel))
		}
	}
	for rel, text := range files {
		b, err := render(rel, text, data)
		if err != nil {
			return err
		}
		if strings.HasSuffix(rel, ".go") {
			if b, err = format.Source(b); err != nil {
				return fmt.Errorf("format %s: %w", rel, err)
			}
		}
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { // #nosec G301 -- source files of a project are not private
			return err
		}
		if err := os.WriteFile(path, b, 0o644); err != nil { // #nosec G306 -- source files of a project are not private
			return err
		}
	}
	return nil
}

func scaffoldProject(opt scaffoldOptions, out io.Writer) error {
	if !moduleRE.MatchString(opt.Module) {
		return fmt.Errorf("module path %q is not valid (for example github.com/acme/shop)", opt.Module)
	}
	if entries, err := os.ReadDir(opt.Dir); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s is not empty", opt.Dir)
	}
	data := projectData{Module: opt.Module, GoVersion: goVersion(), Feature: "hello", Title: "Hello", Embedded: opt.Embedded}
	if opt.KernelPath != "" {
		abs, err := filepath.Abs(opt.KernelPath)
		if err != nil {
			return err
		}
		for _, m := range []string{"sdk", "kernel", "client", "proto"} {
			if _, err := os.Stat(filepath.Join(abs, m, "go.mod")); err != nil {
				return fmt.Errorf("%s does not look like a kernel checkout (no %s/go.mod)", abs, m)
			}
		}
		data.KernelPath = filepath.ToSlash(abs)
	}
	files := projectFiles
	if opt.Embedded {
		files = embeddedProjectFiles
	}
	if err := writeFiles(opt.Dir, files, data); err != nil {
		return err
	}
	fmt.Fprintf(out, "created %s\n", opt.Dir)

	if opt.KernelPath == "" && !opt.NoGet {
		get := []string{"get", "github.com/gopcorn/kernel/sdk@latest", "github.com/gopcorn/kernel/kernel@latest", "github.com/gopcorn/kernel/client@latest"}
		if opt.Embedded {
			get = []string{"get", "github.com/gopcorn/kernel/sdk@latest", "github.com/gopcorn/kernel/kernel@latest"}
		}
		for _, args := range [][]string{get, {"mod", "tidy"}} {
			cmd := exec.Command("go", args...) // #nosec G204 -- the developer who runs kernelctl chooses what is built and run
			cmd.Dir = opt.Dir
			if outb, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("go %s failed in %s (the files are in place; fix the cause and run it yourself):\n%s", strings.Join(args, " "), opt.Dir, outb)
			}
		}
	}
	fmt.Fprintf(out, "\nNext:\n  cd %s\n", opt.Dir)
	if opt.Embedded {
		if opt.NoGet && opt.KernelPath == "" {
			fmt.Fprintln(out, "  go get github.com/gopcorn/kernel/sdk@latest github.com/gopcorn/kernel/kernel@latest && go mod tidy")
		}
		fmt.Fprintln(out, "  APP_ADMIN_TOKEN=change-me-please-0123 go run ./cmd/server")
	} else {
		if opt.NoGet && opt.KernelPath == "" {
			fmt.Fprintln(out, "  go get github.com/gopcorn/kernel/sdk@latest github.com/gopcorn/kernel/kernel@latest github.com/gopcorn/kernel/client@latest && go mod tidy")
		}
		fmt.Fprintln(out, "  go install github.com/gopcorn/kernel/cmd/kernel@latest   # the ready-made kernel, once")
		fmt.Fprintln(out, "  kernelctl dev")
	}
	fmt.Fprintln(out, "  curl -XPOST localhost:8080/v1/hello/say -d '{\"name\":\"world\"}'")
	fmt.Fprintln(out, "  kernelctl new feature <name>     # add another feature")
	return nil
}

// Markers in the generated main.go where "new feature" adds its lines.
const (
	importMarker  = "// kernelctl:imports"
	featureMarker = "// kernelctl:features"
)

func scaffoldFeature(root, name string, out io.Writer) error {
	if err := checkFeatureName(name); err != nil {
		return err
	}
	gomod, err := os.ReadFile(filepath.Join(root, "go.mod")) // #nosec G304 -- the developer who runs kernelctl names this file
	if err != nil {
		return errors.New("run this in the project's root directory (no go.mod here)")
	}
	module := ""
	for _, line := range strings.Split(string(gomod), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			module = strings.TrimSpace(rest)
			break
		}
	}
	if module == "" {
		return errors.New("go.mod has no module line")
	}
	// A project has its features in cmd/features (default) or in cmd/server (embedded).
	rel, call := "cmd/features/main.go", "\t\t%s.Feature{},\n\t\t%s"
	mainPath := filepath.Join(root, filepath.FromSlash(rel))
	mainSrc, err := os.ReadFile(mainPath) // #nosec G304 -- the developer who runs kernelctl names this file
	if err != nil {
		rel, call = "cmd/server/main.go", "\tmust(k.Use(%s.Feature{}))\n\t%s"
		mainPath = filepath.Join(root, filepath.FromSlash(rel))
		if mainSrc, err = os.ReadFile(mainPath); err != nil { // #nosec G304 -- the developer who runs kernelctl names this file
			return errors.New("cmd/features/main.go not found; create the project with `kernelctl new project`")
		}
	}
	if !bytes.Contains(mainSrc, []byte(importMarker)) || !bytes.Contains(mainSrc, []byte(featureMarker)) {
		return fmt.Errorf("%s has lost its kernelctl markers; add the feature to it by hand", rel)
	}
	imp := fmt.Sprintf("\t\"%s/features/%s\"", module, name)
	if bytes.Contains(mainSrc, []byte(imp)) {
		return fmt.Errorf("feature %s is already wired into %s", name, rel)
	}

	data := projectData{Module: module, Feature: name, Title: strings.ToUpper(name[:1]) + name[1:]}
	files := map[string]string{
		"features/" + name + "/" + name + ".go":      featureGo,
		"features/" + name + "/" + name + "_test.go": featureTestGo,
	}
	if err := writeFiles(root, files, data); err != nil {
		return err
	}
	// Add the feature's section to the compiled-in config file.
	cfgFile := "cmd/features/features.yaml"
	if rel == "cmd/server/main.go" {
		cfgFile = "cmd/server/kernel.yaml"
	}
	if b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(cfgFile))); err == nil && !strings.Contains(string(b), "\n  "+name+":") { // #nosec G304 -- the developer who runs kernelctl names this file
		add := "  " + name + ":\n    # greeting: " + data.Title + "\n"
		if len(b) > 0 && b[len(b)-1] != '\n' {
			add = "\n" + add
		}
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(cfgFile)), append(b, add...), 0o644); err != nil { // #nosec G306 -- source files of a project are not private
			return err
		}
	}
	src := string(mainSrc)
	src = strings.Replace(src, "\t"+importMarker, imp+"\n\t"+importMarker, 1)
	marker := "\t" + featureMarker
	if strings.Contains(src, "\t\t"+featureMarker) {
		marker = "\t\t" + featureMarker
	}
	src = strings.Replace(src, marker, fmt.Sprintf(call, name, featureMarker), 1)
	formatted, err := format.Source([]byte(src)) // gofmt also sorts the imports
	if err != nil {
		return fmt.Errorf("format %s: %w", rel, err)
	}
	if err := os.WriteFile(mainPath, formatted, 0o644); err != nil { // #nosec G306 -- source files of a project are not private
		return err
	}
	fmt.Fprintf(out, "created features/%s and wired it into %s\n", name, rel)
	fmt.Fprintf(out, "  go test ./features/%s\n", name)
	return nil
}

// scaffoldWorkflow writes features/<feature>/<name>_workflow.go and its test.
// It does not edit the feature's Init: it tells the user the one line to add.
func scaffoldWorkflow(root, feature, name string, out io.Writer) error {
	if err := checkFeatureName(feature); err != nil {
		return err
	}
	if !featureRE.MatchString(name) {
		return fmt.Errorf("workflow name %q must be lowercase letters, digits and _, starting with a letter", name)
	}
	if _, err := os.Stat(filepath.Join(root, "features", feature)); err != nil {
		return fmt.Errorf("feature %s does not exist; create it with `kernelctl new feature %s`", feature, feature)
	}
	camel := func(s string) string {
		var b strings.Builder
		for _, p := range strings.Split(s, "_") {
			if p != "" {
				b.WriteString(strings.ToUpper(p[:1]) + p[1:])
			}
		}
		return b.String()
	}
	data := struct{ Feature, Workflow, WfTitle string }{feature, name, camel(name)}
	files := map[string]string{
		"features/" + feature + "/" + name + "_workflow.go":      workflowGo,
		"features/" + feature + "/" + name + "_workflow_test.go": workflowTestGo,
	}
	if err := writeFiles(root, files, data); err != nil {
		return err
	}
	fmt.Fprintf(out, "created features/%s/%s_workflow.go and its test\n\nAdd this line to Init in features/%s/%s.go:\n\n\tdeclare%s(h)\n\n"+
		"Workflows run on Temporal. Turn it on with `temporal: {enabled: true}` in the kernel config (see https://gopcorn.github.io/operate/workflows/).\n",
		feature, name, feature, feature, data.WfTitle)
	return nil
}
