// cmd/kernel/battery_otel_off.go

//go:build without_otel

package main

import (
	"context"

	"github.com/gopcorn/kernel/kernel"
)

var tracing any

func setupTracing(context.Context, string, bool, *[]kernel.Option) (func(context.Context) error, error) {
	return nil, errWithout("otel", "OTEL_EXPORTER_OTLP_ENDPOINT")
}
