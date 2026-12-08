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
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, b, 0o644); err != nil {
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
	data := projectData{Module: opt.Module, GoVersion: goVersion(), Feature: "hello", Title: "Hello"}
	if opt.KernelPath != "" {
		abs, err := filepath.Abs(opt.KernelPath)
		if err != nil {
			return err
		}
		for _, m := range []string{"sdk", "kernel"} {
			if _, err := os.Stat(filepath.Join(abs, m, "go.mod")); err != nil {
				return fmt.Errorf("%s does not look like a kernel checkout (no %s/go.mod)", abs, m)
			}
		}
		data.KernelPath = filepath.ToSlash(abs)
	}
	if err := writeFiles(opt.Dir, projectFiles, data); err != nil {
		return err
	}
	fmt.Fprintf(out, "created %s\n", opt.Dir)

	if opt.KernelPath == "" && !opt.NoGet {
		for _, args := range [][]string{
			{"get", "github.com/gopcorn/kernel/sdk@latest", "github.com/gopcorn/kernel/kernel@latest"},
			{"mod", "tidy"},
		} {
			cmd := exec.Command("go", args...)
			cmd.Dir = opt.Dir
			if outb, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("go %s failed in %s (the files are in place; fix the cause and run it yourself):\n%s", strings.Join(args, " "), opt.Dir, outb)
			}
		}
	}
	fmt.Fprintf(out, "\nNext:\n  cd %s\n", opt.Dir)
	if opt.NoGet && opt.KernelPath == "" {
		fmt.Fprintln(out, "  go get github.com/gopcorn/kernel/sdk@latest github.com/gopcorn/kernel/kernel@latest && go mod tidy")
	}
	fmt.Fprintln(out, "  KERNEL_ADMIN_TOKEN=change-me-please-0123 go run ./cmd/server")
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
	gomod, err := os.ReadFile(filepath.Join(root, "go.mod"))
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
	mainPath := filepath.Join(root, "cmd", "server", "main.go")
	mainSrc, err := os.ReadFile(mainPath)
	if err != nil {
		return errors.New("cmd/server/main.go not found; create the project with `kernelctl new project`")
	}
	if !bytes.Contains(mainSrc, []byte(importMarker)) || !bytes.Contains(mainSrc, []byte(featureMarker)) {
		return errors.New("cmd/server/main.go has lost its kernelctl markers; add the feature to it by hand")
	}
	imp := fmt.Sprintf("\t\"%s/features/%s\"", module, name)
	if bytes.Contains(mainSrc, []byte(imp)) {
		return fmt.Errorf("feature %s is already wired into cmd/server/main.go", name)
	}

	data := projectData{Module: module, Feature: name, Title: strings.ToUpper(name[:1]) + name[1:]}
	files := map[string]string{
		"features/" + name + "/" + name + ".go":      featureGo,
		"features/" + name + "/" + name + "_test.go": featureTestGo,
	}
	if err := writeFiles(root, files, data); err != nil {
		return err
	}
	src := string(mainSrc)
	src = strings.Replace(src, "\t"+importMarker, imp+"\n\t"+importMarker, 1)
	src = strings.Replace(src, "\t"+featureMarker, fmt.Sprintf("\tmust(k.Use(%s.Feature{}))\n\t%s", name, featureMarker), 1)
	formatted, err := format.Source([]byte(src)) // gofmt also sorts the imports
	if err != nil {
		return fmt.Errorf("format cmd/server/main.go: %w", err)
	}
	if err := os.WriteFile(mainPath, formatted, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "created features/%s and wired it into cmd/server/main.go\n", name)
	fmt.Fprintf(out, "  go test ./features/%s\n", name)
	return nil
}
