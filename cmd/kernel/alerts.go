// cmd/kernel/alerts.go: alert rules from a file, and a webhook that hears them.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/gopcorn/kernel/kernel"
)

// alertOption reads KERNEL_ALERTS_FILE (a JSON list of rules) and
// KERNEL_ALERT_WEBHOOK (a URL that gets one POST for each change). It returns
// no option when no file is set. A bad file stops the start, so a typo does not
// leave the kernel with no alerts.
func alertOption(log *slog.Logger) (kernel.Option, error) {
	path := os.Getenv("KERNEL_ALERTS_FILE")
	if path == "" {
		if os.Getenv("KERNEL_ALERT_WEBHOOK") != "" {
			return nil, fmt.Errorf("KERNEL_ALERT_WEBHOOK is set but KERNEL_ALERTS_FILE is not: there is no rule to send")
		}
		return nil, nil
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- the operator names this file
	if err != nil {
		return nil, fmt.Errorf("KERNEL_ALERTS_FILE: %w", err)
	}
	var rules []kernel.AlertRule
	if err := json.Unmarshal(raw, &rules); err != nil {
		return nil, fmt.Errorf("KERNEL_ALERTS_FILE %s: %w", path, err)
	}
	if err := kernel.ValidateAlertRules(rules); err != nil {
		return nil, fmt.Errorf("KERNEL_ALERTS_FILE %s: %w", path, err)
	}
	var notify func(kernel.AlertEvent)
	if hook := os.Getenv("KERNEL_ALERT_WEBHOOK"); hook != "" {
		u, err := url.Parse(hook)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("KERNEL_ALERT_WEBHOOK must be an http or https URL")
		}
		notify = webhook(log, hook)
	}
	log.Info("alert rules loaded", "file", path, "rules", len(rules), "webhook", notify != nil)
	return kernel.WithAlerts(rules, notify), nil
}

// webhook sends each event on its own goroutine, so a slow receiver never
// stalls the sampler. One try, five seconds. The URL is never logged: it may
// hold a secret.
func webhook(log *slog.Logger, target string) func(kernel.AlertEvent) {
	client := &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return func(e kernel.AlertEvent) {
		body, _ := json.Marshal(e)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
			if err != nil {
				return
			}
			req.Header.Set("Content-Type", "application/json")
			res, err := client.Do(req)
			if err != nil {
				log.Warn("alert webhook failed", "rule", e.Rule.Name, "err", "request did not complete")
				return
			}
			res.Body.Close()
			if res.StatusCode >= 300 {
				log.Warn("alert webhook was refused", "rule", e.Rule.Name, "status", res.StatusCode)
			}
		}()
	}
}
