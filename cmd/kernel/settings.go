// cmd/kernel/settings.go

package main

import (
	_ "embed"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/gopcorn/kernel/adapters/logging"
	"github.com/gopcorn/kernel/adapters/prometheus"
	"github.com/gopcorn/kernel/adapters/temporalcfg"
	"github.com/gopcorn/kernel/kernel/config"
	"github.com/gopcorn/kernel/sdk/runner"
)

// defaultConfig is the file compiled into the binary. `kernelctl build --config`
// swaps it at build time, with go build -overlay.
//
//go:embed kernel.default.yaml
var defaultConfig []byte

// configPathFromArgs finds -config before the flags are defined, because the
// settings it holds supply the defaults of the other flags.
func configPathFromArgs(args []string) string {
	for i, a := range args {
		a = strings.TrimLeft(a, "-")
		if a == "" || len(args[i]) == len(a) {
			continue
		}
		if v, ok := strings.CutPrefix(a, "config="); ok {
			return v
		}
		if a == "config" && i+1 < len(args) {
			return args[i+1]
		}
	}
	return os.Getenv("KERNEL_CONFIG")
}

// loadConfig merges the embedded file, the external file, and FEATURE_* variables.
func loadConfig(path string, environ []string) (*config.Config, error) {
	emb := config.Embedded("kernel.default.yaml", defaultConfig)
	sources := []config.Source{emb}
	if sealedBuild() { // the file in the binary cannot be changed by an external file or by FEATURE_ variables
		path, environ = "", nil
	}
	if path != "" {
		s, err := config.File(path)
		if err != nil {
			return nil, fmt.Errorf("config: %w", err)
		}
		sources = append(sources, s)
	}
	sources = append(sources, config.FromEnv(environ))
	c, err := config.Load(sources...)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if err := c.CheckKernel(); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return c, nil
}

// sealedBuild reports whether the embedded file says "sealed: true" (kernelctl build --seal).
func sealedBuild() bool {
	c, err := config.Load(config.Embedded("kernel.default.yaml", defaultConfig))
	if err != nil {
		return false
	}
	var sealed bool
	return c.Section("sealed", &sealed) == nil && sealed
}

// sealExempt are the settings that a sealed binary still takes from the
// environment: secrets (and their NAME_FILE form) and the addresses it listens on.
func sealExempt(name string) bool {
	switch name {
	case "KERNEL_ADDR", "KERNEL_ADMIN_ADDR", "KERNEL_SOCKET", "KERNEL_SOCKET_TOKEN_FILE", "KERNEL_CONFIG":
		return true
	}
	base, _ := strings.CutSuffix(name, "_FILE")
	return slices.Contains(fileSettings, base) || strings.HasSuffix(name, "_FILE") || strings.Contains(name, "SECRET") || strings.Contains(name, "TOKEN")
}

// applySettings sets each entry of the settings section as an environment
// variable, unless the environment already has it. So the file is a layer under
// the environment, and every setting the kernel reads from the environment can
// also be set in the file. NAME and NAME_FILE count as the same setting: one
// set in the environment hides the other from the file.
func applySettings(c *config.Config, lookup func(string) (string, bool), set func(k, v string) error, sealed bool) ([]string, error) {
	kv, err := c.Strings("settings")
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(kv))
	for k := range kv {
		names = append(names, k)
	}
	slices.Sort(names)
	var applied []string
	for _, k := range names {
		if !validSettingName(k) {
			return nil, fmt.Errorf("settings: %q is not an environment variable name", k)
		}
		base, isFile := strings.CutSuffix(k, "_FILE")
		other := base
		if !isFile {
			other = k + "_FILE"
		}
		force := sealed && !sealExempt(k) // a sealed binary: the file wins over the environment
		if _, ok := lookup(k); ok && !force {
			continue
		}
		if _, ok := lookup(other); ok && slices.Contains(fileSettings, base) && !force {
			continue
		}
		if err := set(k, kv[k]); err != nil {
			return nil, err
		}
		applied = append(applied, k)
	}
	return applied, nil
}

func validSettingName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if !(r == '_' || r >= 'A' && r <= 'Z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// validateConfig is the startup check for the config, run by -check-config
// and by kernelctl build on the binary it builds.
func validateConfig(c *config.Config) error {
	if _, err := applySettings(c, func(string) (string, bool) { return "", false }, func(k, v string) error { return nil }, false); err != nil {
		return err
	}
	var lc logging.Config
	if err := c.Section("log", &lc); err != nil {
		return err
	}
	var mc prometheus.Config
	if err := c.Section("metrics", &mc); err != nil {
		return err
	}
	var tc temporalcfg.Config
	if err := c.Section("temporal", &tc); err != nil {
		return err
	}
	var rc runner.Config
	if err := c.Section("runners", &rc); err != nil {
		return err
	}
	return nil
}
