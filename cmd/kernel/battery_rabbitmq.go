// cmd/kernel/battery_rabbitmq.go

//go:build !without_rabbitmq

package main

import (
	"log/slog"

	"github.com/gopcorn/kernel/adapters/broker"
	"github.com/gopcorn/kernel/adapters/rabbitmq"
)

func openRabbitMQ(amqpURL string, log *slog.Logger) (broker.Broker, error) {
	return rabbitmq.Open(amqpURL, log)
}
