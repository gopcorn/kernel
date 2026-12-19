// kernel/stream_test.go

package kernel

import (
	"bufio"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func streamKernel(t *testing.T, tokens ...AdminToken) *Kernel {
	t.Helper()
	k := New(WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), WithAdminTokens(tokens...), WithInstanceID("k1"), WithBuildInfo("v9.9.9", "abc"))
	if err := k.Use(splitFeature{}); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	return k
}

// readEvent reads one "event: x / data: y" pair, skipping comments.
func readEvent(t *testing.T, br *bufio.Reader) (string, string) {
	t.Helper()
	var name, data string
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("stream ended: %v", err)
		}
		line = strings.TrimRight(line, "\n")
		switch {
		case strings.HasPrefix(line, "event: "):
			name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
		case line == "" && name != "":
			return name, data
		}
	}
}

func TestStreamSendsHelloSnapshotAndAudit(t *testing.T) {
	k := streamKernel(t, AdminToken{Name: "admin", Token: "a-long-admin-token-123", Scopes: []string{"*"}})
	srv := httptest.NewServer(k.AdminHandler())
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL+"/admin/stream", nil)
	req.Header.Set("Authorization", "Bearer a-long-admin-token-123")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("status %d, type %q", res.StatusCode, res.Header.Get("Content-Type"))
	}
	br := bufio.NewReader(res.Body)
	if n, d := readEvent(t, br); n != "hello" || !strings.Contains(d, `"instance_id":"k1"`) || !strings.Contains(d, `"version":"v9.9.9"`) {
		t.Fatalf("hello = %s %s", n, d)
	}
	n, d := readEvent(t, br)
	var snap streamSnapshot
	if n != "snapshot" || json.Unmarshal([]byte(d), &snap) != nil || len(snap.Features) != 1 || snap.Features[0].Name != "split" || !snap.Features[0].Enabled {
		t.Fatalf("snapshot = %s %s", n, d)
	}
	// An admin change arrives as an audit event.
	put, _ := http.NewRequest("PUT", srv.URL+"/admin/features/split", strings.NewReader(`{"enabled":false}`))
	put.Header.Set("Authorization", "Bearer a-long-admin-token-123")
	put.Header.Set("X-Admin-Actor", "alice")
	if r, err := http.DefaultClient.Do(put); err != nil || r.StatusCode != 200 {
		t.Fatalf("PUT: %v %v", r, err)
	}
	for {
		n, d := readEvent(t, br)
		if n != "audit" {
			continue
		}
		if !strings.Contains(d, `"on_behalf_of":"alice"`) || !strings.Contains(d, `"actor":"admin"`) || !strings.Contains(d, "flag.set") {
			t.Fatalf("audit = %s", d)
		}
		break
	}
}

func TestStreamNeedsTheReadScope(t *testing.T) {
	k := streamKernel(t, AdminToken{Name: "m", Token: "a-long-metrics-token-1", Scopes: []string{"metrics"}})
	r := httptest.NewRequest("GET", "/admin/stream", nil)
	r.Header.Set("Authorization", "Bearer a-long-metrics-token-1")
	w := httptest.NewRecorder()
	k.AdminHandler().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Errorf("got %d, want 403", w.Code)
	}
}

func TestStreamEndsWhenTheKernelDrains(t *testing.T) {
	k := streamKernel(t, AdminToken{Name: "admin", Token: "a-long-admin-token-123", Scopes: []string{"*"}})
	srv := httptest.NewServer(k.AdminHandler())
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL+"/admin/stream", nil)
	req.Header.Set("Authorization", "Bearer a-long-admin-token-123")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	k.Drain()
	done := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, res.Body); close(done) }()
	select {
	case <-done:
	case <-time.After(streamEvery + 3*time.Second):
		t.Fatal("the stream did not end after Drain")
	}
}

func TestActorHeaderNeedsItsScope(t *testing.T) {
	k := streamKernel(t,
		AdminToken{Name: "plain", Token: "a-long-plain-token-1234", Scopes: []string{"flags:write", "read"}},
		AdminToken{Name: "dash", Token: "a-long-dash-token-1234", Scopes: []string{"flags:write", "read", "actor:assert"}})
	do := func(token, actor string) {
		r := httptest.NewRequest("PUT", "/admin/features/split", strings.NewReader(`{"enabled":true}`))
		r.Header.Set("Authorization", "Bearer "+token)
		if actor != "" {
			r.Header.Set("X-Admin-Actor", actor)
		}
		w := httptest.NewRecorder()
		k.AdminHandler().ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", token, w.Code, w.Body)
		}
	}
	do("a-long-plain-token-1234", "mallory") // a token without the scope cannot name a person
	do("a-long-dash-token-1234", "alice")
	got := map[string]string{}
	for _, e := range k.recent.newestFirst() {
		if e.Action == "flag.set" {
			got[e.Actor] = e.OnBehalfOf
		}
	}
	if got["plain"] != "" || got["dash"] != "alice" {
		t.Errorf("on behalf of = %v", got)
	}
	r := httptest.NewRequest("PUT", "/admin/features/split", strings.NewReader(`{"enabled":true}`))
	r.Header.Set("Authorization", "Bearer a-long-dash-token-1234")
	r.Header.Set("X-Admin-Actor", "bad\x01name")
	w := httptest.NewRecorder()
	k.AdminHandler().ServeHTTP(w, r)
	if w.Code != 400 {
		t.Errorf("control character in the name: got %d, want 400", w.Code)
	}
}
