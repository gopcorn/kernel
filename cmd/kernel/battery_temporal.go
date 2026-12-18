// cmd/kernel/battery_temporal.go

//go:build !without_temporal

package main

import (
	"log/slog"

	"github.com/gopcorn/kernel/adapters/temporal"
	"github.com/gopcorn/kernel/adapters/temporalcfg"
	"github.com/gopcorn/kernel/kernel"
)

// setupTemporal makes the kernel run the workflows that features declare.
func setupTemporal(cfg temporalcfg.Config, log *slog.Logger, opts *[]kernel.Option) error {
	engine := temporal.New(cfg, log)
	if src, ok := tracing.(temporal.TracerSource); ok {
		engine.Trace(src)
	}
	*opts = append(*opts, kernel.WithWorkflows(engine), kernel.WithMetrics(engine))
	return nil
}
