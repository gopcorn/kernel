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
	if len(problems) > 0 {
		return true, errors.New("KERNEL_ENV=production refuses to start:\n  - " + strings.Join(problems, "\n  - "))
	}
	return true, nil
}
