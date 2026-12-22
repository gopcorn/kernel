// cmd/kernel/production.go

package main

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/gopcorn/kernel/adapters/logging"
	"github.com/gopcorn/kernel/adapters/prometheus"
	"github.com/gopcorn/kernel/adapters/temporalcfg"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/kernel/config"
	"github.com/gopcorn/kernel/sdk/runner"
)

// minAdminTokenLen is the shortest admin token the kernel accepts, in the
// environment or in a tokens file.
const minAdminTokenLen = 16

// checkAdminToken refuses a KERNEL_ADMIN_TOKEN that is set and too short. An
// empty token is not an error: the admin API then refuses everyone, or only
// answers to the tokens in KERNEL_ADMIN_TOKENS_FILE.
func checkAdminToken(token string) error {
	if token != "" && len(token) < minAdminTokenLen {
		return fmt.Errorf("KERNEL_ADMIN_TOKEN must have %d characters or more (it has %d); better, use KERNEL_ADMIN_TOKENS_FILE", minAdminTokenLen, len(token))
	}
	return nil
}

// facts are the settings that production mode looks at.
type facts struct {
	tls           bool   // KERNEL_TLS_CERT and KERNEL_TLS_KEY are set
	adminSeparate bool   // the admin API has its own address
	socket        string // the -socket path; empty means no features process
	// config holds what production mode found wrong in the config sections (log, metrics,
	// runners, temporal); see configProblems.
	config []string
}

// shutdownWindow is how long the kernel waits for requests and runners to finish
// when it stops. A runner's stop timeout cannot usefully be longer.
const shutdownWindow = 15 * time.Second

// configProblems looks at the sections of the config that production mode cares about.
// getenv is the environment, which wins over the file as it does at startup.
func configProblems(c *config.Config, getenv func(string) string) []string {
	var out []string
	var lc logging.Config
	if c.Section("log", &lc) == nil && lc.ApplyEnv(getenv) == nil {
		if m := lc.File.Mode; m != "" {
			if n, err := strconv.ParseUint(m, 8, 32); err == nil && n&0o007 != 0 {
				out = append(out, fmt.Sprintf("log.file.mode %s lets every user read the log, which holds request details: use 0640 or tighter", m))
			}
		}
	}
	var mc prometheus.Config
	if c.Section("metrics", &mc) == nil && mc.ApplyEnv(getenv) == nil && mc.On() && mc.Address != "" {
		host, _, err := net.SplitHostPort(mc.Address)
		if err == nil && (host == "" || host == "0.0.0.0" || host == "::" || host == "[::]") {
			out = append(out, fmt.Sprintf("metrics.address %q listens on every interface: bind it to a private address (for example 10.0.0.5:9100) or leave it empty to use the admin address", mc.Address))
		}
	}
	var rc runner.Config
	if c.Section("runners", &rc) == nil && rc.ApplyEnv(getenv) == nil {
		if rc.StopTimeout > shutdownWindow {
			out = append(out, fmt.Sprintf("runners.stop_timeout %s is longer than the %s shutdown window: the kernel would stop waiting first; set it to %s or less", rc.StopTimeout, shutdownWindow, shutdownWindow))
		}
		for name, o := range rc.PerFeature {
			if o.StopTimeout > shutdownWindow {
				out = append(out, fmt.Sprintf("runners.per_feature.%s.stop_timeout %s is longer than the %s shutdown window", name, o.StopTimeout, shutdownWindow))
			}
		}
	}
	var tc temporalcfg.Config
	if c.Section("temporal", &tc) == nil && tc.ApplyEnv(getenv) == nil && tc.Enabled && !tc.TLS.Enabled {
		out = append(out, "temporal.tls.enabled is false: workflow input and output cross that connection, so it must be encrypted")
	}
	return out
}

// checkEnvironment reads KERNEL_ENV. It is "" or "development" (nothing is
// checked) or "production". With production it refuses a setup that leaves the
// admin API or the socket open, and lists every problem at once so that an
// operator fixes them in one go. Any other value stops the kernel too, so a
// typo such as "prod" cannot switch the checks off.
func checkEnvironment(getenv func(string) string, f facts) (production bool, err error) {
	switch v := getenv("KERNEL_ENV"); v {
	case "", "development":
		return false, nil
	case "production":
	default:
		return false, fmt.Errorf("KERNEL_ENV %q must be production or development", v)
	}
	var problems []string
	if !f.tls {
		problems = append(problems, "the kernel would serve plain HTTP: set KERNEL_TLS_CERT and KERNEL_TLS_KEY")
	}
	if !f.adminSeparate {
		problems = append(problems, "the admin API would share the public listener: set KERNEL_ADMIN_ADDR to a private address")
	}
	if getenv("KERNEL_ADMIN_TOKEN") != "" {
		problems = append(problems, "KERNEL_ADMIN_TOKEN gives every scope and never expires: unset it and use KERNEL_ADMIN_TOKENS_FILE")
	}
	if !hasStorage(getenv) && getenv("KERNEL_STORAGE") != "memory" {
		problems = append(problems, "no storage is set, so the kernel keeps data in memory: it is lost when the process stops, and a second instance would have its own empty copy. Set DATABASE_URL, MARIADB_DSN, SQLITE_DIR or MONGODB_URI, or set KERNEL_STORAGE=memory to say that this is on purpose")
	}
	if f.socket != "" && getenv("KERNEL_SOCKET_TOKEN_FILE") == "" {
		problems = append(problems, "the socket has no secret, so any process of an allowed user may say hello: set KERNEL_SOCKET_TOKEN_FILE")
	}
	if getenv("KERNEL_MARIADB_SQL") == "shared" {
		problems = append(problems, "KERNEL_MARIADB_SQL=shared lets features read each other's tables: unset it or set it to isolated")
	}
	if getenv("MARIADB_DSN") != "" && getenv("KERNEL_MARIADB_OUTBOX") != "on" && getenv("KERNEL_EVENTS") != "at-most-once" {
		problems = append(problems, "MariaDB has no durable outbox unless KERNEL_MARIADB_OUTBOX=on, so an event can be lost when the process stops: set KERNEL_MARIADB_OUTBOX=on, or KERNEL_EVENTS=at-most-once to accept lost events")
	}
	if getenv("MARIADB_DSN") != "" && getenv("KERNEL_MARIADB_SQL") != "shared" && getenv("KERNEL_MARIADB_SECRET") == "" {
		problems = append(problems, "the database passwords of the features would be stored in plain text: set KERNEL_MARIADB_SECRET (32 characters or more) or KERNEL_MARIADB_SECRET_FILE")
	}
	problems = append(problems, f.config...)
	if len(problems) > 0 {
		return true, errors.New("KERNEL_ENV=production refuses to start:\n  - " + strings.Join(problems, "\n  - "))
	}
	return true, nil
}

// Defaults that production mode sets for limits that the operator left empty.
// A caller may send 100 requests a second to one operation, with a burst of
// 200, and the kernel runs at most 1000 requests at once. These are generous:
// they stop a runaway client or a flood, not normal traffic. Set the variable
// yourself to change it, or to "off" to have no limit.
const (
	defaultRateLimit   = "100:200"
	defaultMaxInFlight = "1000"
)

// applyProductionDefaults sets KERNEL_RATE_LIMIT and KERNEL_MAX_IN_FLIGHT when
// they are empty, and returns what it set, for the log.
func applyProductionDefaults(getenv func(string) string, setenv func(k, v string) error) []string {
	var set []string
	for _, d := range [][2]string{{"KERNEL_RATE_LIMIT", defaultRateLimit}, {"KERNEL_MAX_IN_FLIGHT", defaultMaxInFlight}} {
		if getenv(d[0]) == "" {
			if setenv(d[0], d[1]) == nil {
				set = append(set, d[0]+"="+d[1])
			}
		}
	}
	return set
}

// hasStorage reports whether one of the storage variables is set. Without one the
// kernel uses memory storage.
func hasStorage(getenv func(string) string) bool {
	for _, name := range []string{"DATABASE_URL", "MARIADB_DSN", "SQLITE_DIR", "MONGODB_URI"} {
		if getenv(name) != "" {
			return true
		}
	}
	return false
}

// defaultLogBuffer is the size of the in-memory log buffer in development.
const defaultLogBuffer = 2000

// logBufferSize reads KERNEL_LOG_BUFFER, the number of log lines that the
// kernel keeps for GET /admin/logs. It is 0 (off) in production, whatever the
// variable says. Elsewhere the default is 2000 and 0 turns it off.
func logBufferSize(getenv func(string) string, production bool) (int, error) {
	n := defaultLogBuffer
	if v := getenv("KERNEL_LOG_BUFFER"); v != "" {
		var err error
		if n, err = strconv.Atoi(v); err != nil || n < 0 {
			return 0, fmt.Errorf("KERNEL_LOG_BUFFER %q must be a whole number of 0 or more", v)
		}
	}
	if production {
		return 0, nil
	}
	return n, nil
}

// logFileSource tells a production kernel where GET /admin/logs finds the log
// file. The path comes from the config only. With output stderr or stdout the
// path is empty: the kernel then answers that it writes no log file.
func logFileSource(c logging.Config) kernel.LogFile {
	lf := kernel.LogFile{Format: c.Format, Keys: c.Keys, TimeFormat: c.TimeFormat}
	if c.Output == "file" || c.Output == "both" {
		lf.Path = c.File.Path
	}
	return lf
}
