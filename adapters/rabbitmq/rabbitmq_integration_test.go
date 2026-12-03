// adapters/rabbitmq/rabbitmq_integration_test.go

//go:build integration

package rabbitmq

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/gopcorn/kernel/adapters/broker"
	"github.com/gopcorn/kernel/adapters/broker/brokertest"
	"github.com/gopcorn/kernel/adapters/postgres"
	"github.com/gopcorn/kernel/conformance/adaptertest"
	"github.com/gopcorn/kernel/sdk"
)

func open(t *testing.T) *Broker {
	t.Helper()
	url := os.Getenv("TEST_RABBITMQ_URL") // amqp://guest:guest@127.0.0.1:5672/
	if url == "" {
		t.Skip("set TEST_RABBITMQ_URL to run the RabbitMQ tests")
	}
	b, err := Open(url, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

// RabbitMQ must pass the same bus contract as every other bus.
func TestBusContract(t *testing.T) {
	b := open(t)
	adaptertest.Bus(t, func(t *testing.T) (sdk.Bus, func()) {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		return broker.NewBus(ctx, nil, b, broker.Options{
			Group:   fmt.Sprintf("test%d", time.Now().UnixNano()),
			Backoff: 10 * time.Millisecond,
			Log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		}), func() {}
	})
}

// A message published before any consumer exists is kept and delivered later.
func TestMessageWaitsForAConsumer(t *testing.T) {
	b := open(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	topic := fmt.Sprintf("it.wait.%d", time.Now().UnixNano())
	group := fmt.Sprintf("g%d", time.Now().UnixNano())

	// declare the queue (as a first consumer start would), then stop consuming
	if err := b.declare(group+"."+topic, topic); err != nil {
		t.Fatal(err)
	}
	if err := b.Publish(ctx, broker.Message{Topic: topic, Payload: []byte("early")}); err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 1)
	if err := b.Subscribe(ctx, topic, group, func(_ context.Context, m broker.Message) error {
		got <- string(m.Payload)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case v := <-got:
		if v != "early" {
			t.Fatalf("got %q", v)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the stored message was never delivered")
	}
}

func TestRejectsWildcardTopics(t *testing.T) {
	b := open(t)
	if err := b.Publish(context.Background(), broker.Message{Topic: "a.*"}); err == nil {
		t.Fatal("a wildcard topic would be routed to other queues and must be refused")
	}
}

func TestOutboxSurvivesBrokerOutage(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL as well to run the outbox outage test")
	}
	pool, err := postgres.Open(context.Background(), url, 5)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	brokertest.OutboxSurvivesBrokerOutage(t, postgres.New(pool), open(t))
}
