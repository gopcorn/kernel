// cmd/kernel/production.go

package main

import (
	"errors"
	"fmt"
	"strings"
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
