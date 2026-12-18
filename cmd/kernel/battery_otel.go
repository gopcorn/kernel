// cmd/kernel/battery_otel.go

//go:build !without_otel

package main

import (
	"context"

	"github.com/gopcorn/kernel/adapters/otel"
	"github.com/gopcorn/kernel/kernel"
)

// tracing is the tracer that setupTracing made. The Temporal engine traces with
// the same provider.
var tracing any

// setupTracing sends traces to an OTLP/HTTP collector. It returns the function
// that flushes the last spans.
func setupTracing(ctx context.Context, endpoint string, insecure bool, opts *[]kernel.Option) (func(context.Context) error, error) {
	tr, flush, err := otel.Setup(ctx, envOr("OTEL_SERVICE_NAME", "kernel"), endpoint, insecure)
	if err != nil {
		return nil, err
	}
	*opts = append(*opts, kernel.WithTracer(tr))
	tracing = tr
	return flush, nil
}
