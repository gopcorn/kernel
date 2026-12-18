// cmd/kernel/battery_kafka.go

//go:build !without_kafka

package main

import (
	"context"
	"log/slog"

	"github.com/gopcorn/kernel/adapters/broker"
	"github.com/gopcorn/kernel/adapters/kafka"
)

func openKafka(ctx context.Context, addrs []string, log *slog.Logger) (broker.Broker, error) {
	return kafka.Open(ctx, addrs, log)
}
