// cmd/kernel/battery_streams_off.go

//go:build without_streams

package main

import (
	"log/slog"

	"github.com/gopcorn/kernel/adapters/broker"
)

func openStreams(_ string, _ *slog.Logger) (broker.Broker, error) {
	return nil, errWithout("streams", "STREAMS_URL")
}
