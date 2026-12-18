// adapters/otel/otel.go

// Package otel reports a kernel's operation calls as OpenTelemetry traces.
//
// It satisfies kernel.Tracer without importing the kernel package. Every
// operation call is a span named "<feature>.<op>". A call from one feature to
// another is a child span, so one trace shows the whole request. An incoming
// "traceparent" header continues the caller's trace.
package otel

import (
	"context"
	"fmt"
	"net/http"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"
)

// Tracer implements kernel.Tracer.
type Tracer struct {
	tp     trace.TracerProvider
	tracer trace.Tracer
	prop   propagation.TextMapPropagator
}

// Provider returns the provider that the tracer was built from. The Temporal
// adapter uses it to trace workflows into the same traces.
func (t *Tracer) Provider() trace.TracerProvider { return t.tp }

// New builds a tracer from a provider. A nil propagator means W3C trace context.
func New(tp trace.TracerProvider, prop propagation.TextMapPropagator) *Tracer {
	if prop == nil {
		prop = propagation.TraceContext{}
	}
	return &Tracer{tp: tp, tracer: tp.Tracer("github.com/gopcorn/kernel"), prop: prop}
}

func (t *Tracer) Extract(ctx context.Context, h http.Header) context.Context {
	return t.prop.Extract(ctx, propagation.HeaderCarrier(h))
}

// Inject writes the trace of ctx into h. The kernel uses it to pass a trace to
// a features process.
func (t *Tracer) Inject(ctx context.Context, h http.Header) {
	t.prop.Inject(ctx, propagation.HeaderCarrier(h))
}

// TraceID returns the id of the trace in ctx, or "" when there is none. The
// kernel adds it to log lines as trace_id.
func (t *Tracer) TraceID(ctx context.Context) string {
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		return sc.TraceID().String()
	}
	return ""
}

func (t *Tracer) Start(ctx context.Context, feature, op string) (context.Context, func(status int)) {
	ctx, span := t.tracer.Start(ctx, feature+"."+op, trace.WithSpanKind(trace.SpanKindServer),
		trace.WithAttributes(attribute.String("kernel.feature", feature), attribute.String("kernel.op", op)))
	return ctx, func(status int) {
		span.SetAttributes(attribute.Int("kernel.status", status))
		if status >= 500 {
			span.SetStatus(codes.Error, fmt.Sprintf("status %d", status))
		}
		span.End()
	}
}

// Setup sends traces to an OTLP/HTTP collector, for example "localhost:4318".
// Call the returned function on shutdown to flush the last spans.
func Setup(ctx context.Context, service, endpoint string, insecure bool) (*Tracer, func(context.Context) error, error) {
	opts := []otlptracehttp.Option{otlptracehttp.WithEndpoint(endpoint)}
	if insecure {
		opts = append(opts, otlptracehttp.WithInsecure())
	}
	exp, err := otlptracehttp.New(ctx, opts...)
	if err != nil {
		return nil, nil, err
	}
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exp),
		sdktrace.WithResource(resource.NewSchemaless(semconv.ServiceName(service))),
	)
	return New(tp, nil), tp.Shutdown, nil
}
