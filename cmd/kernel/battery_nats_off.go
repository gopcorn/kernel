// cmd/kernel/battery_nats_off.go

//go:build without_nats

package main

import (
	"context"
	"log/slog"

	"github.com/gopcorn/kernel/adapters/broker"
)

func openNATS(_ context.Context, _ string, _ *slog.Logger) (broker.Broker, error) {
	return nil, errWithout("nats", "NATS_URL")
}
