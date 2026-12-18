// cmd/kernel/battery_rabbitmq_off.go

//go:build without_rabbitmq

package main

import (
	"log/slog"

	"github.com/gopcorn/kernel/adapters/broker"
)

func openRabbitMQ(_ string, _ *slog.Logger) (broker.Broker, error) {
	return nil, errWithout("rabbitmq", "RABBITMQ_URL")
}
