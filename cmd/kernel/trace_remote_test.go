// cmd/kernel/trace_remote_test.go

package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gopcorn/kernel/client"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
)

// fakeTracer makes a span id for each call and passes it as "traceparent".
type fakeTracer struct {
	mu      sync.Mutex
	parents map[string]string // "feature.op" -> the parent span id it saw
	n       int
}

type spanKey struct{}

func (t *fakeTracer) Extract(ctx context.Context, h http.Header) context.Context {
	if v := h.Get("Traceparent"); v != "" {
		return context.WithValue(ctx, spanKey{}, v)
	}
	return ctx
}

func (t *fakeTracer) Inject(ctx context.Context, h http.Header) {
	if v, ok := ctx.Value(spanKey{}).(string); ok {
		h.Set("Traceparent", v)
	}
}

func (t *fakeTracer) Start(ctx context.Context, feature, op string) (context.Context, func(int)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.n++
	parent, _ := ctx.Value(spanKey{}).(string)
	t.parents[feature+"."+op] = parent
	id := "span-" + string(rune('a'+t.n))
	return context.WithValue(ctx, spanKey{}, id), func(int) {}
}

type tracedFeature struct{ name, calls string }

func (f tracedFeature) Name() string { return f.name }
func (f tracedFeature) Init(h sdk.Host) error {
	h.Handle(sdk.Op{Name: "run", Access: sdk.Public, Handle: func(ctx context.Context, _ sdk.Request) sdk.Response {
		if f.calls != "" {
			res, _ := h.Call(ctx, f.calls, "run", "", nil)
			return res
		}
		return sdk.Response{Status: 200}
	}})
	return nil
}

// A call that a handler in the features process makes keeps the trace of that handler.
func TestTraceContinuesAcrossTheSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "kr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	kSock, fSock := filepath.Join(dir, "k.sock"), filepath.Join(dir, "f.sock")
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	tr := &fakeTracer{parents: map[string]string{}}
	k := kernel.New(kernel.WithLogger(quiet), kernel.WithTracer(tr))
	s := &socketServer{k: k, hellos: make(chan remoteFeature, 4)}
	gs, err := listenSocket(kSock, s, quiet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gs.GracefulStop)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go client.Run(ctx, client.Config{KernelSocket: kSock, OwnSocket: fSock, Log: quiet},
		tracedFeature{name: "outer", calls: "inner"}, tracedFeature{name: "inner"})
	if err := awaitFeatures(ctx, k, s, 0, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	k.Handler().ServeHTTP(w, httptest.NewRequest("POST", "/v1/outer/run", strings.NewReader("")))
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.parents["outer.run"] != "" {
		t.Fatalf("the first call has no parent, got %q", tr.parents["outer.run"])
	}
	if tr.parents["inner.run"] == "" {
		t.Fatalf("the call from the features process lost its trace: %v", tr.parents)
	}
}
