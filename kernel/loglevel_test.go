package kernel

import (
	"bytes"
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLogLevelCanChangeWhileRunning(t *testing.T) {
	lv := new(slog.LevelVar)
	k := New(WithLogger(quiet), WithLogLevel(lv), WithAdminTokens(
		AdminToken{Name: "admin", Token: "s3cret", Scopes: []string{"*"}},
		AdminToken{Name: "reader", Token: "readerreaderreader", Scopes: []string{"read"}}))
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()

	res, body := do(t, "PUT", srv.URL+"/admin/log-level", "s3cret", `{"level":"debug"}`)
	if res.StatusCode != 200 || lv.Level() != slog.LevelDebug {
		t.Fatalf("%d %s level=%v", res.StatusCode, body, lv.Level())
	}
	if res, _ := do(t, "PUT", srv.URL+"/admin/log-level", "readerreaderreader", `{"level":"info"}`); res.StatusCode != 403 || lv.Level() != slog.LevelDebug {
		t.Fatalf("a reader must not change the level: %d", res.StatusCode)
	}
	if res, _ := do(t, "PUT", srv.URL+"/admin/log-level", "s3cret", `{"level":"loud"}`); res.StatusCode != 400 {
		t.Fatalf("bad level: %d", res.StatusCode)
	}
	if _, body := do(t, "GET", srv.URL+"/admin/log-level", "readerreaderreader", ""); !strings.Contains(body, `"debug"`) {
		t.Fatalf("get: %s", body)
	}
	found := false
	for _, e := range k.recent.newestFirst() {
		if e.Action == "log.level" && e.Actor == "admin" {
			found = true
		}
	}
	if !found {
		t.Fatal("the change must be audited")
	}
}

func TestLogLevelNotConfigured(t *testing.T) {
	k := New(WithLogger(quiet), WithAdminTokens(AdminToken{Name: "admin", Token: "s3cret", Scopes: []string{"*"}}))
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	if res, _ := do(t, "PUT", srv.URL+"/admin/log-level", "s3cret", `{"level":"debug"}`); res.StatusCode != 501 {
		t.Fatalf("got %d", res.StatusCode)
	}
}

type idTracer struct{ noopTracer }

func (idTracer) TraceID(context.Context) string { return "4bf92f3577b34da6a3ce929d0e0e4736" }

func TestLogLinesCarryTheTraceID(t *testing.T) {
	var buf bytes.Buffer
	k := New(WithLogger(slog.New(slog.NewJSONHandler(&buf, nil))), WithTracer(idTracer{}))
	k.log.InfoContext(context.Background(), "hi")
	if !strings.Contains(buf.String(), `"trace_id":"4bf92f3577b34da6a3ce929d0e0e4736"`) {
		t.Fatal(buf.String())
	}
}
