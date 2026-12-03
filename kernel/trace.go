// kernel/trace.go

package kernel

import (
	"context"
	"net/http"
)

// Tracer lets the kernel report a span for every operation call without
// depending on a tracing library. adapters/otel provides an OpenTelemetry one.
type Tracer interface {
	// Extract reads an incoming trace (the "traceparent" header) into ctx.
	Extract(ctx context.Context, h http.Header) context.Context
	// Start begins a span for one operation call. The returned context carries
	// the span, so a call to another feature becomes a child span. Call end
	// with the response status when the call is over.
	Start(ctx context.Context, feature, op string) (context.Context, func(status int))
}

// WithTracer turns tracing on. Without it nothing is recorded.
func WithTracer(t Tracer) Option { return func(k *Kernel) { k.tracer = t } }

type noopTracer struct{}

func (noopTracer) Extract(ctx context.Context, _ http.Header) context.Context { return ctx }
func (noopTracer) Start(ctx context.Context, _, _ string) (context.Context, func(int)) {
	return ctx, func(int) {}
}
