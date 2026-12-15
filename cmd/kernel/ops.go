// cmd/kernel/ops.go

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gopcorn/kernel/adapters/otel"
	"github.com/gopcorn/kernel/kernel"
)

// parseRule reads "50:100" (50 requests per second, burst 100). "50" alone
// means a burst equal to the rate.
func parseRule(s string) (kernel.RateRule, error) {
	rate, burst, hasBurst := strings.Cut(strings.TrimSpace(s), ":")
	per, err := strconv.ParseFloat(rate, 64)
	if err != nil || per <= 0 {
		return kernel.RateRule{}, fmt.Errorf("rate %q must be a positive number of requests per second", rate)
	}
	b := int(per)
	if b < 1 {
		b = 1
	}
	if hasBurst {
		if b, err = strconv.Atoi(burst); err != nil || b < 1 {
			return kernel.RateRule{}, fmt.Errorf("burst %q must be a whole number of 1 or more", burst)
		}
	}
	return kernel.RateRule{PerSecond: per, Burst: b}, nil
}

// parseRateLimits reads KERNEL_RATE_LIMIT ("50:100", for every operation) and
// KERNEL_RATE_LIMIT_OPS ("echo.say=5:10;wallet.pay=1:2", per operation).
func parseRateLimits(def, ops string) (*kernel.RateLimits, error) {
	if def == "off" { // no default rule, also in production mode, which sets one when it is empty
		def = ""
	}
	if def == "" && ops == "" {
		return nil, nil
	}
	rl := &kernel.RateLimits{Ops: map[string]kernel.RateRule{}}
	if def != "" {
		r, err := parseRule(def)
		if err != nil {
			return nil, fmt.Errorf("KERNEL_RATE_LIMIT: %w", err)
		}
		rl.Default = r
	}
	for _, part := range strings.Split(ops, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, rule, ok := strings.Cut(part, "=")
		if !ok || !strings.Contains(name, ".") {
			return nil, fmt.Errorf("KERNEL_RATE_LIMIT_OPS: %q must look like feature.op=50:100", part)
		}
		r, err := parseRule(rule)
		if err != nil {
			return nil, fmt.Errorf("KERNEL_RATE_LIMIT_OPS %s: %w", name, err)
		}
		rl.Ops[strings.TrimSpace(name)] = r
	}
	return rl, nil
}

// loadAdminTokens reads a JSON file of scoped admin tokens:
//
//	[{"name":"ops","token":"...","scopes":["read","metrics","flags:write"]}]
//
// Keeping tokens in a file lets a secrets mount supply them.
func loadAdminTokens(path string) ([]kernel.AdminToken, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Name   string   `json:"name"`
		Token  string   `json:"token"`
		Scopes []string `json:"scopes"`
		// Expires is a date ("2027-03-01", the end of that day, UTC) or a time (RFC 3339). Empty means never.
		Expires string `json:"expires"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	seen := map[string]bool{}
	out := make([]kernel.AdminToken, 0, len(raw))
	for i, t := range raw {
		switch {
		case t.Name == "" || t.Token == "":
			return nil, fmt.Errorf("%s: entry %d needs a name and a token", path, i)
		case len(t.Token) < 16:
			return nil, fmt.Errorf("%s: token %q is shorter than 16 characters", path, t.Name)
		case len(t.Scopes) == 0:
			return nil, fmt.Errorf("%s: token %q has no scopes", path, t.Name)
		case seen[t.Name]:
			return nil, fmt.Errorf("%s: two tokens are named %q", path, t.Name)
		}
		seen[t.Name] = true
		var exp time.Time
		if t.Expires != "" {
			var err error
			if exp, err = parseExpiry(t.Expires); err != nil {
				return nil, fmt.Errorf("%s: token %q: expires: %w", path, t.Name, err)
			}
		}
		out = append(out, kernel.AdminToken{Name: t.Name, Token: t.Token, Scopes: t.Scopes, Expires: exp})
	}
	return out, nil
}

// fileAudit writes audit events as JSON lines to an append-only file.
type fileAudit struct{ log *slog.Logger }

func newFileAudit(path string) (*fileAudit, func(), error) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, nil, err
	}
	return &fileAudit{log: slog.New(slog.NewJSONHandler(f, nil))}, func() { f.Close() }, nil
}

func (a *fileAudit) Record(ctx context.Context, e kernel.AuditEvent) {
	attrs := []slog.Attr{
		slog.Time("event_time", e.Time), slog.String("actor", e.Actor), slog.String("action", e.Action),
		slog.String("feature", e.Feature), slog.String("outcome", e.Outcome),
		slog.String("request_id", e.RequestID), slog.String("remote", e.Remote),
	}
	for k, v := range e.Detail {
		attrs = append(attrs, slog.String("detail_"+k, v))
	}
	a.log.LogAttrs(ctx, slog.LevelInfo, "audit", attrs...)
}

// operations reads every operational setting from the environment.
func operations(ctx context.Context, log *slog.Logger, adminToken string) (opts []kernel.Option, shutdown func(), err error) {
	var closers []func()
	shutdown = func() {
		for _, c := range closers {
			c()
		}
	}
	defer func() {
		if err != nil {
			shutdown()
		}
	}()

	// Limits that protect the kernel. Without these variables the kernel keeps its own defaults.
	if v := os.Getenv("KERNEL_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return nil, shutdown, fmt.Errorf("KERNEL_TIMEOUT %q must be a duration such as 5s", v)
		}
		opts = append(opts, kernel.WithTimeout(d))
	}
	if v := os.Getenv("KERNEL_MAX_IN_FLIGHT"); v != "" && v != "off" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return nil, shutdown, fmt.Errorf("KERNEL_MAX_IN_FLIGHT %q must be a whole number of 1 or more", v)
		}
		opts = append(opts, kernel.WithMaxInFlight(n))
	}
	if v := os.Getenv("KERNEL_MAX_BODY"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return nil, shutdown, fmt.Errorf("KERNEL_MAX_BODY %q must be a number of bytes", v)
		}
		opts = append(opts, kernel.WithMaxBody(n))
	}

	lock, err := parseAdminLockout(os.Getenv("KERNEL_ADMIN_LOCKOUT"))
	if err != nil {
		return nil, shutdown, err
	}
	opts = append(opts, kernel.WithAdminLockout(lock))

	// Admin credentials: the single token keeps working; a file adds scoped ones.
	if path := os.Getenv("KERNEL_ADMIN_TOKENS_FILE"); path != "" {
		tokens, err := loadAdminTokens(path)
		if err != nil {
			return nil, shutdown, err
		}
		opts = append(opts, kernel.WithAdminTokens(tokens...))
	}
	if path := os.Getenv("KERNEL_AUDIT_LOG"); path != "" {
		a, closeFn, err := newFileAudit(path)
		if err != nil {
			return nil, shutdown, fmt.Errorf("audit log: %w", err)
		}
		closers = append(closers, closeFn)
		opts = append(opts, kernel.WithAuditSink(a))
	}

	rl, err := parseRateLimits(os.Getenv("KERNEL_RATE_LIMIT"), os.Getenv("KERNEL_RATE_LIMIT_OPS"))
	if err != nil {
		return nil, shutdown, err
	}
	if rl != nil {
		opts = append(opts, kernel.WithRateLimits(*rl))
	}

	switch strings.ToLower(os.Getenv("KERNEL_CIRCUIT_BREAKER")) {
	case "off", "false", "0":
	default:
		cb := kernel.CircuitBreaker{}
		if v := os.Getenv("KERNEL_BREAKER_COOLDOWN"); v != "" {
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 {
				return nil, shutdown, errors.New("KERNEL_BREAKER_COOLDOWN must be a duration such as 30s")
			}
			cb.Cooldown = d
		}
		opts = append(opts, kernel.WithCircuitBreaker(cb))
	}

	if endpoint := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"); endpoint != "" {
		endpoint = strings.TrimPrefix(strings.TrimPrefix(endpoint, "http://"), "https://")
		insecure := os.Getenv("OTEL_EXPORTER_OTLP_INSECURE") == "true" || strings.HasPrefix(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"), "http://")
		tr, flush, err := otel.Setup(ctx, envOr("OTEL_SERVICE_NAME", "kernel"), endpoint, insecure)
		if err != nil {
			return nil, shutdown, fmt.Errorf("tracing: %w", err)
		}
		closers = append(closers, func() {
			c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := flush(c); err != nil {
				log.Warn("could not flush traces", "err", err)
			}
		})
		opts = append(opts, kernel.WithTracer(tr))
		log.Info("tracing on", "endpoint", endpoint)
	}
	return opts, shutdown, nil
}

// parseExpiry reads the end of an admin token: an RFC 3339 time, or a date, which
// means the end of that day in UTC.
func parseExpiry(v string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	d, err := time.Parse("2006-01-02", v)
	if err != nil {
		return time.Time{}, fmt.Errorf("%q is not a date (2027-03-01) or a time (2027-03-01T12:00:00Z)", v)
	}
	return d.Add(24*time.Hour - time.Second), nil
}

// parseAdminLockout reads KERNEL_ADMIN_LOCKOUT: "off", or "failures:window:block",
// for example "5:5m:15m". Empty is the default (5 failures in 5 minutes, a block of 15 minutes).
func parseAdminLockout(v string) (kernel.AdminLockout, error) {
	switch v {
	case "":
		return kernel.AdminLockout{}, nil
	case "off":
		return kernel.AdminLockout{Failures: -1}, nil
	}
	parts := strings.Split(v, ":")
	if len(parts) != 3 {
		return kernel.AdminLockout{}, fmt.Errorf("KERNEL_ADMIN_LOCKOUT %q must be off or failures:window:block, for example 5:5m:15m", v)
	}
	n, err := strconv.Atoi(parts[0])
	w, err2 := time.ParseDuration(parts[1])
	b, err3 := time.ParseDuration(parts[2])
	if err != nil || n < 1 || err2 != nil || w <= 0 || err3 != nil || b <= 0 {
		return kernel.AdminLockout{}, fmt.Errorf("KERNEL_ADMIN_LOCKOUT %q must be off or failures:window:block, for example 5:5m:15m", v)
	}
	return kernel.AdminLockout{Failures: n, Window: w, Block: b}, nil
}
