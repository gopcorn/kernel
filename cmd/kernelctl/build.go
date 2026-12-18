// cmd/kernelctl/build.go

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const buildUsage = "usage: kernelctl build --config <file> [-o|--out <binary>] [--kernel-path <checkout>] [--seal]"

const kernelPkg = "github.com/gopcorn/kernel/cmd/kernel"

// runBuild builds the ready-made kernel with a config file compiled into it.
//
// The kernel embeds cmd/kernel/kernel.default.yaml. go build -overlay replaces
// that one file for this build only, so no source is edited and nothing needs a
// fork. The result is checked by running the new binary with -check-config.
func runBuild(args []string, out io.Writer) error {
	var cfgPath, outPath, kernelPath string
	var seal bool
	for i, a := range args {
		if a == "-o" {
			args[i] = "--out"
		}
	}
	pos, err := parseFlags(args, map[string]*string{"config": &cfgPath, "out": &outPath, "kernel-path": &kernelPath}, map[string]*bool{"seal": &seal})
	if err != nil {
		return err
	}
	if cfgPath == "" || len(pos) != 0 {
		return errors.New(buildUsage)
	}
	if outPath == "" {
		outPath = "kernel"
	}
	outAbs, err := filepath.Abs(outPath)
	if err != nil {
		return err
	}
	c, err := loadForCtl(cfgPath, false)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return err
	}
	if seal {
		data = append([]byte("# sealed: the values below win over environment variables; no external file is read\nsealed: true\n"), data...)
	}

	// Where is the kernel's source? In a checkout, or in the module cache.
	srcDir, buildDir, pkg := "", "", kernelPkg
	if kernelPath != "" {
		srcDir = filepath.Join(kernelPath, "cmd", "kernel")
		buildDir, pkg = srcDir, "."
	} else {
		b, err := exec.Command("go", "list", "-f", "{{.Dir}}", kernelPkg).Output()
		if err != nil {
			return fmt.Errorf("cannot find the kernel's source (%v). Run \"go get %s\" in your project, or pass --kernel-path <checkout>", err, kernelPkg)
		}
		srcDir = strings.TrimSpace(string(b))
	}
	if _, err := os.Stat(filepath.Join(srcDir, "kernel.default.yaml")); err != nil {
		return fmt.Errorf("%s has no kernel.default.yaml: this version of the kernel cannot have a config compiled in; update to a release that has it", srcDir)
	}

	tmp, err := os.MkdirTemp("", "kernelctl-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	cfgCopy := filepath.Join(tmp, "kernel.default.yaml")
	if err := os.WriteFile(cfgCopy, data, 0o600); err != nil {
		return err
	}
	srcAbs, _ := filepath.Abs(srcDir)
	overlay, _ := json.Marshal(map[string]map[string]string{"Replace": {filepath.Join(srcAbs, "kernel.default.yaml"): cfgCopy}})
	overlayPath := filepath.Join(tmp, "overlay.json")
	if err := os.WriteFile(overlayPath, overlay, 0o600); err != nil {
		return err
	}

	cmd := exec.Command("go", "build", "-overlay", overlayPath, "-o", outAbs, pkg)
	cmd.Dir = buildDir
	cmd.Stdout, cmd.Stderr = out, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go build: %w", err)
	}

	// The strictest check is the kernel's own, so run it on what was built.
	chk := exec.Command(outAbs, "-check-config")
	chk.Env = append(os.Environ(), "KERNEL_CONFIG=")
	if b, err := chk.CombinedOutput(); err != nil {
		os.Remove(outAbs)
		return fmt.Errorf("the config is not valid for this kernel; the binary was removed:\n%s", strings.TrimSpace(string(b)))
	}
	ver, _ := exec.Command(outAbs, "-version").Output()
	fmt.Fprintf(out, "built %s: %s", outPath, ver)
	if seal {
		fmt.Fprintln(out, "sealed: settings written in the file win over environment variables, and no external config file is read. Secrets and addresses still come from the environment. A setting the file does not mention can still come from the environment.")
	}
	_ = c
	return nil
}
