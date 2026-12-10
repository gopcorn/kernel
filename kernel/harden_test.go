// kernel/harden_test.go

package kernel

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gopcorn/kernel/sdk"
)

func TestMetricsCountCallsAndIgnoreMadeUpNames(t *testing.T) {
	k := New(WithLogger(quiet), WithAdminTokens(AdminToken{Name: "admin", Token: "t", Scopes: []string{"*"}}))
	k.add("f", sdk.Op{Name: "a", Access: sdk.Public, Handle: ok})
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		k.Dispatch(ctx, sdk.Request{Feature: "f", Op: "a"})
	}
	k.Dispatch(ctx, sdk.Request{Feature: "f", Op: "made-up-1"})
	k.Dispatch(ctx, sdk.Request{Feature: "made-up-2", Op: "a"})

	m := k.metrics.snapshot()
	if m["f.a"].Calls != 3 || m["f.a"].ByStatus[200] != 3 {
		t.Fatalf("f.a = %+v", m["f.a"])
	}
	if len(m) != 2 || m["_unmatched"].Calls != 2 || m["_unmatched"].ByStatus[404] != 2 {
		t.Fatalf("made-up names must share one key, got %+v", m)
	}

	// And the admin endpoint shows them.
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL+"/admin/metrics", nil)
	req.Header.Set("Authorization", "Bearer t")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var got map[string]opStats
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil || got["f.a"].Calls != 3 {
		t.Fatalf("admin metrics: %v %+v", err, got)
	}
}

func TestRequestIDIsEchoedAndLogged(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	k := New(WithLogger(log))
	k.add("f", sdk.Op{Name: "boom", Access: sdk.Public,
		Handle: func(context.Context, sdk.Request) sdk.Response { panic("x") }})
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()

	req, _ := http.NewRequest("POST", srv.URL+"/v1/f/boom", nil)
	req.Header.Set("X-Request-ID", "abc123")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.Header.Get("X-Request-ID") != "abc123" {
		t.Fatalf("header = %q", res.Header.Get("X-Request-ID"))
	}
	if !strings.Contains(logs.String(), "request_id=abc123") {
		t.Fatalf("the panic log line has no request ID:\n%s", logs.String())
	}

	// With no header the kernel makes one up.
	res, _ = http.Post(srv.URL+"/v1/f/boom", "", nil)
	res.Body.Close()
	if len(res.Header.Get("X-Request-ID")) != 16 {
		t.Fatalf("generated ID = %q", res.Header.Get("X-Request-ID"))
	}
}

func TestMaxInFlightRefusesTheExtraRequest(t *testing.T) {
	k := New(WithLogger(quiet), WithMaxInFlight(1))
	started, release := make(chan struct{}), make(chan struct{})
	k.add("f", sdk.Op{Name: "hold", Access: sdk.Public,
		Handle: func(context.Context, sdk.Request) sdk.Response {
			close(started)
			<-release
			return sdk.Response{}
		}})
	srv := httptest.NewServer(k.Handler())
	defer srv.Close()

	done := make(chan int)
	go func() {
		res, err := http.Post(srv.URL+"/v1/f/hold", "", nil)
		if err != nil {
			done <- -1
			return
		}
		res.Body.Close()
		done <- res.StatusCode
	}()
	<-started // the first request now holds the only slot

	res, err := http.Post(srv.URL+"/v1/f/hold", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 503 || res.Header.Get("Retry-After") != "1" {
		t.Fatalf("second request: %d, Retry-After %q", res.StatusCode, res.Header.Get("Retry-After"))
	}
	close(release)
	if got := <-done; got != 200 {
		t.Fatalf("first request finished with %d, want 200", got)
	}
}

// FuzzDispatch throws random input at Dispatch. Whatever it is, Dispatch must
// not panic and must answer with a real HTTP status.
func FuzzDispatch(f *testing.F) {
	f.Add("f", "a", []byte(`{"x":1}`), uint8(1))
	f.Add("", "", []byte(nil), uint8(0))
	f.Add("f", "secret", []byte("\x00\xff"), uint8(3))
	k := New(WithLogger(quiet), WithMaxBody(64))
	k.add("f",
		sdk.Op{Name: "a", Access: sdk.Public, Handle: ok},
		sdk.Op{Name: "secret", Access: sdk.Internal, Handle: ok},
		sdk.Op{Name: "boom", Access: sdk.Admin, Handle: func(context.Context, sdk.Request) sdk.Response { panic("x") }},
	)
	f.Fuzz(func(t *testing.T, feature, op string, body []byte, kind uint8) {
		res := k.Dispatch(context.Background(), sdk.Request{
			Feature: feature, Op: op, Body: body,
			Caller: sdk.Caller{Kind: sdk.CallerKind(kind % 5)},
		})
		if res.Status < 100 || res.Status > 599 {
			t.Fatalf("status %d is not an HTTP status", res.Status)
		}
	})
}

func BenchmarkDispatch(b *testing.B) {
	k := New(WithLogger(quiet))
	k.add("f", sdk.Op{Name: "a", Access: sdk.Public, Handle: ok})
	r := sdk.Request{Feature: "f", Op: "a", Body: []byte(`{"x":1}`)}
	ctx := context.Background()
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			k.Dispatch(ctx, r)
		}
	})
}
