// cmd/kernel/envfiles.go

package main

import (
	"fmt"
	"os"
	"strings"
)

// fileSettings are the settings that hold a secret. For each, NAME_FILE can name a file in place
// of NAME, so that a secret manager can mount the value and it never shows in the environment.
var fileSettings = []string{
	"DATABASE_URL", "MARIADB_DSN", "MONGODB_URI", "REDIS_URL", "VALKEY_URL",
	"RABBITMQ_URL", "NATS_URL", "STREAMS_URL",
	"KERNEL_ADMIN_TOKEN", "KERNEL_JWT_SECRET", "KERNEL_USER_TOKEN", "KERNEL_MARIADB_SECRET",
}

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
		b, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("%s_FILE: %w", name, err)
		}
		v := strings.TrimSpace(string(b))
		if v == "" {
			return fmt.Errorf("%s_FILE: %s is empty", name, path)
		}
		os.Setenv(name, v)
	}
	return nil
}
