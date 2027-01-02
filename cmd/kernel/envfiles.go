// cmd/kernel/envfiles.go

package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/gopcorn/kernel/kernel/config"
)

// fileSettings are the settings that hold a secret. For each, NAME_FILE can name a file in place
// of NAME, so that a secret manager can mount the value and it never shows in the environment.
var fileSettings = config.SecretSettings

// applyFileSettings sets NAME from the file that NAME_FILE names, when NAME is not
// set. A file that cannot be read stops the kernel. Secrets of guards are not
// here: the kernel reads them itself, and reloads them on SIGHUP.
func applyFileSettings() error {
	for _, name := range fileSettings {
		path := os.Getenv(name + "_FILE")
		if path == "" {
			continue
		}
		if _, set := os.LookupEnv(name); set {
			return fmt.Errorf("set only one of %s and %s_FILE", name, name)
		}
		b, err := os.ReadFile(path) // #nosec G304 -- the operator names this file
		if err != nil {
			return fmt.Errorf("%s_FILE: %w", name, err)
		}
		v := strings.TrimSpace(string(b))
		if v == "" {
			return fmt.Errorf("%s_FILE: %s is empty", name, path)
		}
		if err := os.Setenv(name, v); err != nil { // for example a NUL byte in the file
			return fmt.Errorf("%s_FILE: %s: %w", name, path, err)
		}
	}
	return nil
}
