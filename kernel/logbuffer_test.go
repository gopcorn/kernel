package kernel

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
)

type logsBody struct {
	Dropped int `json:"dropped"`
	Size    int `json:"size"`
	Cursor  int `json:"cursor"`
	Lines   []struct {
		Seq       int               `json:"seq"`
		Time      string            `json:"time"`
		Level     string            `json:"level"`
		Msg       string            `json:"msg"`
		RequestID string            `json:"request_id"`
		TraceID   string            `json:"trace_id"`
		Attrs     map[string]string `json:"attrs"`
	} `json:"lines"`
}

func logsKernel(t *testing.T, opts ...Option) (*Kernel, string) {
	t.Helper()
	opts = append([]Option{WithLogger(quiet), WithAdminTokens(
		AdminToken{Name: "admin", Token: "s3cret", Scopes: []string{"*"}},
		AdminToken{Name: "reader", Token: "readerreaderreader", Scopes: []string{"read"}},
		AdminToken{Name: "logs", Token: "logslogslogslogs", Scopes: []string{"log:read"}})}, opts...)
	k := New(opts...)
	srv := httptest.NewServer(k.Handler())
	t.Cleanup(srv.Close)
	return k, srv.URL
}

func getLogs(t *testing.T, url, query string) logsBody {
	t.Helper()
	res, body := do(t, "GET", url+"/admin/logs"+query, "s3cret", "")
	if res.StatusCode != 200 {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	var b logsBody
	if err := json.Unmarshal([]byte(body), &b); err != nil {
		t.Fatal(err, body)
	}
	return b
}

func TestLogBufferOverwriteOrderAndDropped(t *testing.T) {
	k, url := logsKernel(t, WithLogBuffer(5)) // line 1 is "log buffer on"
	for i := 2; i <= 8; i++ {
		k.log.Info(fmt.Sprintf("line %d", i))
	}
	b := getLogs(t, url, "")
	if b.Size != 5 || b.Dropped != 3 || b.Cursor != 8 || len(b.Lines) != 5 {
		t.Fatalf("%+v", b)
	}
	for i, l := range b.Lines { // newest first
		if l.Seq != 8-i || l.Msg != fmt.Sprintf("line %d", 8-i) || l.Level != "INFO" || l.Time == "" {
			t.Fatalf("line %d: %+v", i, l)
		}
	}
}

func TestLogBufferFilters(t *testing.T) {
	k, url := logsKernel(t, WithLogBuffer(100))
	k.log.Debug("dbg") // below the logger level: not buffered
	k.log.Warn("careful", "who", "Alice")
	k.log.Error("boom", slog.Group("db", slog.String("host", "h1")))
	k.log.With("svc", "x").WithGroup("g").Info("grouped", "n", 7)
	if b := getLogs(t, url, ""); len(b.Lines) != 4 || b.Lines[0].Attrs["svc"] != "x" || b.Lines[0].Attrs["g.n"] != "7" {
		t.Fatalf("%+v", b)
	}
	if b := getLogs(t, url, "?level=warn"); len(b.Lines) != 2 || b.Lines[0].Msg != "boom" || b.Lines[0].Attrs["db.host"] != "h1" {
		t.Fatalf("level: %+v", b)
	}
	if b := getLogs(t, url, "?q=ALICE"); len(b.Lines) != 1 || b.Lines[0].Msg != "careful" {
		t.Fatalf("q attr: %+v", b)
	}
	if b := getLogs(t, url, "?q=BOOM"); len(b.Lines) != 1 {
		t.Fatalf("q msg: %+v", b)
	}
	if b := getLogs(t, url, "?limit=2"); len(b.Lines) != 2 || b.Lines[0].Msg != "grouped" {
		t.Fatalf("limit: %+v", b)
	}
	if b := getLogs(t, url, "?after=2"); len(b.Lines) != 2 || b.Lines[1].Seq != 3 {
		t.Fatalf("after: %+v", b)
	}
	if b := getLogs(t, url, "?after=99"); len(b.Lines) != 0 || b.Cursor != 4 {
		t.Fatalf("after past end: %+v", b)
	}
	for _, q := range []string{"?level=loud", "?limit=0", "?limit=x", "?after=-1"} {
		if res, _ := do(t, "GET", url+"/admin/logs"+q, "s3cret", ""); res.StatusCode != 400 {
			t.Fatalf("%s: %d", q, res.StatusCode)
		}
	}
}

func TestLogBufferLimitIsCapped(t *testing.T) {
	k, url := logsKernel(t, WithLogBuffer(1000))
	for i := 0; i < 600; i++ {
		k.log.Info("x")
	}
	if b := getLogs(t, url, "?limit=9999"); len(b.Lines) != 500 {
		t.Fatalf("got %d", len(b.Lines))
	}
	if b := getLogs(t, url, ""); len(b.Lines) != 200 {
		t.Fatalf("default %d", len(b.Lines))
	}
}

func TestLogBufferOffIs404(t *testing.T) {
	for _, opts := range [][]Option{nil, {WithLogBuffer(0)}} {
		_, url := logsKernel(t, opts...)
		res, body := do(t, "GET", url+"/admin/logs", "s3cret", "")
		if res.StatusCode != 404 || !strings.Contains(body, "the log buffer is off") || !strings.Contains(body, `"error"`) {
			t.Fatalf("%d %s", res.StatusCode, body)
		}
	}
}

func TestLogBufferScope(t *testing.T) {
	_, url := logsKernel(t, WithLogBuffer(10))
	if res, _ := do(t, "GET", url+"/admin/logs", "readerreaderreader", ""); res.StatusCode != 403 {
		t.Fatalf("read scope: %d", res.StatusCode)
	}
	if res, _ := do(t, "GET", url+"/admin/logs", "", ""); res.StatusCode != 401 {
		t.Fatalf("no token: %d", res.StatusCode)
	}
	if res, _ := do(t, "GET", url+"/admin/logs", "logslogslogslogs", ""); res.StatusCode != 200 {
		t.Fatalf("log:read: %d", res.StatusCode)
	}
	if res, _ := do(t, "GET", url+"/admin/logs", "s3cret", ""); res.StatusCode != 200 {
		t.Fatalf("*: %d", res.StatusCode)
	}
}

func TestLogBufferKeepsRequestAndTraceIDs(t *testing.T) {
	k, url := logsKernel(t, WithLogBuffer(10), WithTracer(idTracer{}))
	ctx := withRequestID(context.Background(), "req-1")
	k.log.InfoContext(ctx, "with ids")
	l := getLogs(t, url, "?q=with+ids").Lines
	if len(l) != 1 || l[0].RequestID != "req-1" || l[0].TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("%+v", l)
	}
}

func TestLogBufferMasksWhatTheLoggerMasks(t *testing.T) {
	mask := func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == "password" {
			return slog.String(a.Key, "***")
		}
		return a
	}
	k, url := logsKernel(t, WithLogBuffer(10), WithLogMask(mask))
	k.log.Info("login", "password", "hunter2", "user", "bob")
	k.log.With("password", "hunter3").Info("with")
	_, body := do(t, "GET", url+"/admin/logs", "s3cret", "")
	if strings.Contains(body, "hunter") {
		t.Fatalf("secret leaked: %s", body)
	}
	if b := getLogs(t, url, "?q=hunter"); len(b.Lines) != 0 {
		t.Fatal("search must not see the secret")
	}
	if b := getLogs(t, url, "?q=login"); b.Lines[0].Attrs["password"] != "***" || b.Lines[0].Attrs["user"] != "bob" {
		t.Fatalf("%+v", b)
	}
}

func TestSharedLogBufferKeepsLinesFromBeforeTheKernel(t *testing.T) {
	buf := NewLogBuffer(10)
	base := slog.New(buf.Handler(quiet.Handler(), nil))
	base.Warn("before the kernel", "n", 1)
	k, url := logsKernel(t, WithLogger(base), WithLogBuffers(buf))
	k.log.InfoContext(withRequestID(context.Background(), "req-9"), "after")
	b := getLogs(t, url, "")
	if len(b.Lines) != 2 || b.Lines[1].Msg != "before the kernel" || b.Lines[0].Msg != "after" || b.Cursor != 2 || b.Lines[0].Seq != 2 {
		t.Fatalf("one sequence, no duplicates: %+v", b)
	}
	if l := b.Lines[0]; l.RequestID != "req-9" || l.Attrs["request_id"] != "" {
		t.Fatalf("%+v", l)
	}
	if NewLogBuffer(0) != nil {
		t.Fatal("size 0 must give nil")
	}
}
