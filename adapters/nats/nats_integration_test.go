// adapters/nats/nats_integration_test.go

//go:build integration

package nats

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
	url := os.Getenv("TEST_NATS_URL") // nats://127.0.0.1:4222, a server started with -js
	if url == "" {
		t.Skip("set TEST_NATS_URL to run the NATS tests")
	}
	b, err := Open(context.Background(), url, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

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

func TestNewGroupReadsEarlierMessages(t *testing.T) {
	b := open(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	topic := fmt.Sprintf("it.early.%d", time.Now().UnixNano())
	if err := b.Publish(ctx, broker.Message{Topic: topic, Payload: []byte("early")}); err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 1)
	if err := b.Subscribe(ctx, topic, fmt.Sprintf("g%d", time.Now().UnixNano()), func(_ context.Context, m broker.Message) error {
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
		t.Fatal("the earlier message was never delivered")
	}
}

func TestRejectsWildcardTopics(t *testing.T) {
	b := open(t)
	for _, topic := range []string{"a.*", "a.>", "a b", "", ".a", "a..b"} {
		if err := b.Publish(context.Background(), broker.Message{Topic: topic}); err == nil {
			t.Errorf("topic %q must be refused", topic)
		}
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
