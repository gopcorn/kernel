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

// TraceInjector is an optional part of a Tracer. It writes the trace of ctx
// into headers, so that the kernel can pass it to a features process.
type TraceInjector interface {
	Inject(ctx context.Context, h http.Header)
}

// tracingOn says whether a tracer was set. The socket code asks it, so that a
// kernel without tracing does no trace work for each call.
func (k *Kernel) tracingOn() bool {
	_, off := k.tracer.(noopTracer)
	return !off
}

// injectTrace writes the current trace into h (the "traceparent" header). It
// does nothing when tracing is off or the tracer cannot inject.
func (k *Kernel) injectTrace(ctx context.Context, h http.Header) {
	if ti, ok := k.tracer.(TraceInjector); ok {
		ti.Inject(ctx, h)
	}
}

// extractTrace reads a trace from h into ctx. Use it for a call that came over
// the socket, so its spans join the trace of the caller.
func (k *Kernel) extractTrace(ctx context.Context, h http.Header) context.Context {
	return k.tracer.Extract(ctx, h)
}

type noopTracer struct{}

func (noopTracer) Extract(ctx context.Context, _ http.Header) context.Context { return ctx }
func (noopTracer) Start(ctx context.Context, _, _ string) (context.Context, func(int)) {
	return ctx, func(int) {}
}

// TraceIDer is an optional part of a Tracer. It returns the id of the trace in
// ctx, which the kernel adds to log lines as trace_id.
type TraceIDer interface {
	TraceID(ctx context.Context) string
}

func (k *Kernel) traceID(ctx context.Context) string {
	if t, ok := k.tracer.(TraceIDer); ok {
		return t.TraceID(ctx)
	}
	return ""
}
