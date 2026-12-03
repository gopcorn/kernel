// adapters/streams/streams_integration_test.go

//go:build integration

package streams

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
	"github.com/gopcorn/kernel/adapters/redis"
	"github.com/gopcorn/kernel/conformance/adaptertest"
	"github.com/gopcorn/kernel/sdk"
)

func open(t *testing.T) *Broker {
	t.Helper()
	url := os.Getenv("TEST_CACHE_URL") // a Redis or Valkey, for example valkey://127.0.0.1:6379
	if url == "" {
		t.Skip("set TEST_CACHE_URL to run the Streams tests")
	}
	rdb, err := redis.Open(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rdb.Close() })
	b := New(rdb, slog.New(slog.NewTextHandler(io.Discard, nil)))
	b.minIdle = 300 * time.Millisecond // so a retried message does not take 5 seconds in tests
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

// A message whose handler failed must come back, not stay stuck.
func TestFailedMessageIsDeliveredAgain(t *testing.T) {
	b := open(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	topic := fmt.Sprintf("it.retry.%d", time.Now().UnixNano())
	attempts := make(chan int, 10)
	n := 0
	if err := b.Subscribe(ctx, topic, "g", func(_ context.Context, m broker.Message) error {
		n++
		attempts <- n
		if n < 3 {
			return fmt.Errorf("not yet")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := b.Publish(ctx, broker.Message{Topic: topic, Payload: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(20 * time.Second)
	for {
		select {
		case a := <-attempts:
			if a == 3 {
				return
			}
		case <-deadline:
			t.Fatalf("handler ran %d times; the failed message was not redelivered", n)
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
