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
	"slices"
	"strings"
)

const buildUsage = "usage: kernelctl build --config <file> [-o|--out <binary>] [--kernel-path <checkout>] [--seal] [--without <battery,...>]"

// leftOut are the batteries that can be left out of a binary: each has a build tag
// without_<name> in cmd/kernel. Postgres, MariaDB and Redis are not on the list: the
// kernel's own storage, events and cache paths use them.
var leftOut = []string{"kafka", "mongodb", "nats", "otel", "rabbitmq", "sqlite", "streams", "temporal"}

const kernelPkg = "github.com/gopcorn/kernel/cmd/kernel"

// runBuild builds the ready-made kernel with a config file compiled into it.
//
// The kernel embeds cmd/kernel/kernel.default.yaml. go build -overlay replaces
// that one file for this build only, so no source is edited and nothing needs a
// fork. The result is checked by running the new binary with -check-config.
func runBuild(args []string, out io.Writer) error {
	var cfgPath, outPath, kernelPath, without string
	var seal bool
	for i, a := range args {
		if a == "-o" {
			args[i] = "--out"
		}
	}
	pos, err := parseFlags(args, map[string]*string{"config": &cfgPath, "out": &outPath, "kernel-path": &kernelPath, "without": &without}, map[string]*bool{"seal": &seal})
	if err != nil {
		return err
	}
	if cfgPath == "" || len(pos) != 0 {
		return errors.New(buildUsage)
	}
	if outPath == "" {
		outPath = "kernel"
	}
	var tags []string
	for _, n := range strings.Split(without, ",") {
		if n = strings.TrimSpace(n); n == "" {
			continue
		}
		if !slices.Contains(leftOut, n) {
			return fmt.Errorf("--without %q: you can leave out %s", n, strings.Join(leftOut, ", "))
		}
		tags = append(tags, "without_"+n)
	}
	outAbs, err := filepath.Abs(outPath)
	if err != nil {
		return err
	}
	c, err := loadForCtl(cfgPath, false)
	if err != nil {
		return err
	}
	if slices.Contains(tags, "without_temporal") {
		for _, l := range c.Leaves() {
			if l.Path == "temporal.enabled" && l.Value == "true" {
				return errors.New("the config sets temporal.enabled: true, but --without temporal leaves the Temporal battery out")
			}
		}
	}
	data, err := os.ReadFile(cfgPath) // #nosec G304 -- the developer who runs kernelctl names this file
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

	buildArgs := []string{"build", "-overlay", overlayPath, "-o", outAbs}
	if len(tags) > 0 {
		buildArgs = append(buildArgs, "-tags", strings.Join(tags, ","))
	}
	cmd := exec.Command("go", append(buildArgs, pkg)...) // #nosec G204 -- the developer who runs kernelctl chooses what is built and run
	cmd.Dir = buildDir
	cmd.Stdout, cmd.Stderr = out, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go build: %w", err)
	}

	// The strictest check is the kernel's own, so run it on what was built.
	chk := exec.Command(outAbs, "-check-config") // #nosec G204 -- the developer who runs kernelctl chooses what is built and run
	chk.Env = append(os.Environ(), "KERNEL_CONFIG=")
	if b, err := chk.CombinedOutput(); err != nil {
		os.Remove(outAbs)
		return fmt.Errorf("the config is not valid for this kernel; the binary was removed:\n%s", strings.TrimSpace(string(b)))
	}
	ver, _ := exec.Command(outAbs, "-version").Output() // #nosec G204 -- the developer who runs kernelctl chooses what is built and run
	fmt.Fprintf(out, "built %s: %s", outPath, ver)
	if seal {
		fmt.Fprintln(out, "sealed: settings written in the file win over environment variables, and no external config file is read. Secrets and addresses still come from the environment. A setting the file does not mention can still come from the environment.")
	}
	_ = c
	return nil
}
