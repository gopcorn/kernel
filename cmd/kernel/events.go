// cmd/kernel/events.go

package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/gopcorn/kernel/adapters/broker"
	"github.com/gopcorn/kernel/adapters/kafka"
	"github.com/gopcorn/kernel/adapters/nats"
	"github.com/gopcorn/kernel/adapters/postgres"
	"github.com/gopcorn/kernel/adapters/rabbitmq"
	"github.com/gopcorn/kernel/adapters/redis"
	"github.com/gopcorn/kernel/adapters/streams"
	"github.com/gopcorn/kernel/kernel"
	goredis "github.com/redis/go-redis/v9"
)

// setupEvents decides how events travel and starts the outbox relay.
//
//	no broker:  outbox rows are delivered to this process's own subscribers
//	            (or the in-memory bus when there is no Postgres)
//	RABBITMQ_URL, KAFKA_BROKERS, NATS_URL or STREAMS_URL: outbox rows are relayed to the broker, and
//	            subscribers consume from it (retry, then <topic>.dlq)
func setupEvents(ctx context.Context, log *slog.Logger, outbox *postgres.Outbox, opts *[]kernel.Option) (*broker.Bus, error) {
	amqpURL, kafkaAddrs := os.Getenv("RABBITMQ_URL"), os.Getenv("KAFKA_BROKERS")
	natsURL, streamsURL := os.Getenv("NATS_URL"), os.Getenv("STREAMS_URL")
	chosen := 0
	for _, v := range []string{amqpURL, kafkaAddrs, natsURL, streamsURL} {
		if v != "" {
			chosen++
		}
	}
	if chosen > 1 {
		return nil, fmt.Errorf("set only one broker: RABBITMQ_URL, KAFKA_BROKERS, NATS_URL or STREAMS_URL")
	}
	if err := checkEventDurability(os.Getenv, outbox != nil); err != nil {
		return nil, err
	}
	var b broker.Broker
	var err error
	switch {
	case amqpURL != "":
		b, err = rabbitmq.Open(amqpURL, log)
	case kafkaAddrs != "":
		b, err = kafka.Open(ctx, strings.Split(kafkaAddrs, ","), log)
	case natsURL != "":
		b, err = nats.Open(ctx, natsURL, log)
	case streamsURL != "":
		var rdb *goredis.Client
		if rdb, err = redis.Open(streamsURL); err == nil {
			b = streams.New(rdb, log)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("broker: %w", err)
	}
	if b == nil {
		if outbox != nil {
			go outbox.Run(ctx, time.Second) // stops when ctx is cancelled
		}
		return nil, nil
	}

	o := broker.Options{Group: envOr("KERNEL_EVENT_GROUP", "kernel"), Log: log}
	var bus *broker.Bus
	if outbox != nil {
		bus = broker.NewBus(ctx, outbox, b, o)
		outbox.SetSink(bus.Relay)
		go outbox.Run(ctx, time.Second)
	} else {
		bus = broker.NewBus(ctx, nil, b, o)
		log.Warn("a broker without Postgres has no outbox: an event can be lost if the process dies between a commit and its publish")
	}
	*opts = append(*opts, kernel.WithBus(bus))
	return bus, nil
}

// storageName says which storage the environment chose, for messages.
func storageName(getenv func(string) string) string {
	switch {
	case getenv("DATABASE_URL") != "":
		return "Postgres"
	case getenv("MARIADB_DSN") != "":
		return "MariaDB"
	case getenv("SQLITE_DIR") != "":
		return "SQLite"
	case getenv("MONGODB_URI") != "":
		return "MongoDB"
	}
	return "in-memory storage"
}

// checkEventDurability refuses a broker on storage that has no outbox, unless
// the operator says that lost events are acceptable. Without an outbox, an
// event is lost when the process stops between the commit and the publish.
// KERNEL_EVENTS is "durable" (the default) or "at-most-once".
func checkEventDurability(getenv func(string) string, hasOutbox bool) error {
	mode := getenv("KERNEL_EVENTS")
	switch mode {
	case "", "durable", "at-most-once":
	default:
		return fmt.Errorf("KERNEL_EVENTS %q must be durable or at-most-once", mode)
	}
	broker := ""
	for _, name := range []string{"RABBITMQ_URL", "KAFKA_BROKERS", "NATS_URL", "STREAMS_URL"} {
		if getenv(name) != "" {
			broker = name
		}
	}
	if broker == "" || hasOutbox || mode == "at-most-once" {
		return nil
	}
	return fmt.Errorf("%s has no outbox, so with %s an event can be lost when the process stops between a commit and its publish. "+
		"Use Postgres (DATABASE_URL), or set KERNEL_EVENTS=at-most-once to accept lost events", storageName(getenv), broker)
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}
