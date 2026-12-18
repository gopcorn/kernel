// cmd/kernel/battery_temporal_off.go

//go:build without_temporal

package main

import (
	"log/slog"

	"github.com/gopcorn/kernel/adapters/temporalcfg"
	"github.com/gopcorn/kernel/kernel"
)

func setupTemporal(temporalcfg.Config, *slog.Logger, *[]kernel.Option) error {
	return errWithout("temporal", "temporal.enabled")
}
