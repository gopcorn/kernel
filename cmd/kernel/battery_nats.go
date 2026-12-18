// cmd/kernel/battery_nats.go

//go:build !without_nats

package main

import (
	"context"
	"log/slog"

	"github.com/gopcorn/kernel/adapters/broker"
	"github.com/gopcorn/kernel/adapters/nats"
)

func openNATS(ctx context.Context, url string, log *slog.Logger) (broker.Broker, error) {
	return nats.Open(ctx, url, log)
}
