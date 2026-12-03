// adapters/otel/otel_test.go

package otel

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// A call from one feature to another must show up as one trace, with the
// second span a child of the first, and an incoming traceparent continued.
func TestTraceCrossesFeatureCalls(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	t.Cleanup(func() { tp.Shutdown(context.Background()) })

	k := kernel.New(kernel.WithTracer(New(tp, nil)))
	err := k.Use(feat{"front", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "go", Access: sdk.Public, Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
			res, _ := h.Call(ctx, "back", "work", "", nil)
			return res
		}})
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Use(feat{"back", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "work", Access: sdk.Internal, Handle: func(context.Context, sdk.Request) sdk.Response {
			return sdk.Fail(500, "internal", "boom")
		}})
		return nil
	}}); err != nil {
		t.Fatal(err)
	}

	const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	r := httptest.NewRequest("POST", "/v1/front/go", strings.NewReader("{}"))
	r.Header.Set("traceparent", "00-"+traceID+"-00f067aa0ba902b7-01")
	w := httptest.NewRecorder()
	k.Handler().ServeHTTP(w, r)

	spans := exp.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("got %d spans, want 2", len(spans))
	}
	byName := map[string]tracetest.SpanStub{}
	for _, s := range spans {
		byName[s.Name] = s
	}
	front, back := byName["front.go"], byName["back.work"]
	if front.SpanContext.TraceID().String() != traceID || back.SpanContext.TraceID().String() != traceID {
		t.Fatalf("both spans must continue the caller's trace %s: front=%s back=%s",
			traceID, front.SpanContext.TraceID(), back.SpanContext.TraceID())
	}
	if back.Parent.SpanID() != front.SpanContext.SpanID() {
		t.Fatal("the call to another feature must be a child span of the first")
	}
	if front.Parent.SpanID().String() != "00f067aa0ba902b7" {
		t.Fatalf("the first span's parent must be the caller's span, got %s", front.Parent.SpanID())
	}
	if back.Status.Code.String() != "Error" {
		t.Fatalf("a 500 must mark the span as an error, got %v", back.Status.Code)
	}
}

type feat struct {
	name string
	init func(sdk.Host) error
}

func (f feat) Name() string          { return f.name }
func (f feat) Init(h sdk.Host) error { return f.init(h) }
