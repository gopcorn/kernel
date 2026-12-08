// adapters/kafka/kafka_integration_test.go

//go:build integration

package kafka

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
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
	addrs := os.Getenv("TEST_KAFKA_BROKERS") // host:9092[,host2:9092]
	if addrs == "" {
		t.Skip("set TEST_KAFKA_BROKERS to run the Kafka tests")
	}
	b, err := Open(context.Background(), strings.Split(addrs, ","), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

// Kafka (or Redpanda) must pass the same bus contract as every other bus.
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

// A message published before the group exists is still read: the group starts
// from the beginning of the topic.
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
	case <-time.After(30 * time.Second):
		t.Fatal("the earlier message was never delivered")
	}
}

// A publish right after a topic is created must succeed. The brokers learn of
// a new topic shortly after the controller accepts it; on a slow machine the
// first write used to fail with "Unknown Topic Or Partition".
func TestPublishToNewTopicsRightAway(t *testing.T) {
	b := open(t)
	ctx := context.Background()
	for i := range 50 {
		topic := fmt.Sprintf("it.new.%d.%d", time.Now().UnixNano(), i)
		if err := b.Publish(ctx, broker.Message{Topic: topic, Payload: []byte("x")}); err != nil {
			t.Fatalf("publish %d to a new topic: %v", i, err)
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
