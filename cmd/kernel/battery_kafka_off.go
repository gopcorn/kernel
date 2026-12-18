// cmd/kernel/battery_kafka_off.go

//go:build without_kafka

package main

import (
	"context"
	"log/slog"

	"github.com/gopcorn/kernel/adapters/broker"
)

func openKafka(_ context.Context, _ []string, _ *slog.Logger) (broker.Broker, error) {
	return nil, errWithout("kafka", "KAFKA_BROKERS")
}
