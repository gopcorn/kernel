// cmd/kernel/alerts_test.go

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/kernel"
)

func TestAlertOptionReadsTheFile(t *testing.T) {
	dir := t.TempDir()
	write := func(s string) string {
		p := filepath.Join(dir, "alerts.json")
		os.WriteFile(p, []byte(s), 0o600)
		return p
	}
	t.Setenv("KERNEL_ALERT_WEBHOOK", "")
	t.Setenv("KERNEL_ALERTS_FILE", "")
	if opt, err := alertOption(quietLog()); opt != nil || err != nil {
		t.Fatalf("nothing set: %v, %v", opt, err)
	}
	t.Setenv("KERNEL_ALERTS_FILE", write(`[{"name":"errors","metric":"error_rate","above":5}]`))
	if opt, err := alertOption(quietLog()); opt == nil || err != nil {
		t.Fatalf("good file: %v", err)
	}
	for name, body := range map[string]string{"not json": `{`, "bad metric": `[{"name":"x","metric":"cpu"}]`} {
		t.Setenv("KERNEL_ALERTS_FILE", write(body))
		if _, err := alertOption(quietLog()); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	t.Setenv("KERNEL_ALERTS_FILE", write(`[]`))
	t.Setenv("KERNEL_ALERT_WEBHOOK", "ftp://x")
	if _, err := alertOption(quietLog()); err == nil {
		t.Error("an ftp webhook was accepted")
	}
	t.Setenv("KERNEL_ALERTS_FILE", "")
	t.Setenv("KERNEL_ALERT_WEBHOOK", "https://example.test/hook")
	if _, err := alertOption(quietLog()); err == nil {
		t.Error("a webhook with no rules file was accepted")
	}
}

func TestWebhookPostsJSONAndDoesNotFollowRedirects(t *testing.T) {
	got := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- r.Method + " " + r.Header.Get("Content-Type") + " " + string(b)
	}))
	defer srv.Close()
	webhook(quietLog(), srv.URL)(kernel.AlertEvent{Rule: kernel.AlertRule{Name: "r", Metric: "error_rate"}, State: "firing", Value: 7})
	select {
	case s := <-got:
		if !strings.HasPrefix(s, `POST application/json {"rule":`) {
			t.Errorf("request = %q", s)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no request arrived")
	}

	hit := make(chan struct{}, 1)
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit <- struct{}{} }))
	defer target.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, http.StatusFound) }))
	defer redir.Close()
	webhook(quietLog(), redir.URL)(kernel.AlertEvent{State: "firing"})
	select {
	case <-hit:
		t.Error("the webhook followed a redirect")
	case <-time.After(500 * time.Millisecond):
	}
}
