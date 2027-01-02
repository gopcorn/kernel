// adapters/broker/brokertest/outage.go

// Package brokertest holds the end-to-end checks for the outbox -> broker path.
package brokertest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/gopcorn/kernel/adapters/broker"
	"github.com/gopcorn/kernel/adapters/postgres"
	"github.com/gopcorn/kernel/sdk"
)

// switchable lets a test make the broker refuse publishes.
type switchable struct {
	broker.Broker
	mu   sync.Mutex
	down bool
}

func (s *switchable) set(down bool) { s.mu.Lock(); s.down = down; s.mu.Unlock() }
func (s *switchable) Publish(ctx context.Context, m broker.Message) error {
	s.mu.Lock()
	down := s.down
	s.mu.Unlock()
	if down {
		return errors.New("broker is down")
	}
	return s.Broker.Publish(ctx, m)
}

// OutboxSurvivesBrokerOutage publishes events through the Postgres outbox
// while the broker is unavailable, brings it back, and checks that every event
// still reaches its handler. Handlers may see an event more than once (the
// guarantee is at least once), never zero times.
//
// If TEST_BROKER_CONTAINER names a Docker container, the outage is real: the
// container is stopped and started. Otherwise publishes are refused in-process.
func OutboxSurvivesBrokerOutage(t *testing.T, pg *postgres.Storage, real broker.Broker) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))

	if err := pg.SetupOutbox(ctx); err != nil {
		t.Fatal(err)
	}
	outbox := postgres.NewOutbox(pg, quiet)
	sw := &switchable{Broker: real}
	bus := broker.NewBus(ctx, outbox, sw, broker.Options{
		Group: fmt.Sprintf("outage%d", time.Now().UnixNano()), Backoff: 10 * time.Millisecond, Log: quiet,
	})
	outbox.SetSink(bus.Relay)

	topic := fmt.Sprintf("outage.%d", time.Now().UnixNano())
	var mu sync.Mutex
	seen := map[string]int{}
	bus.Subscribe(topic, func(_ context.Context, e sdk.Event) error {
		mu.Lock()
		seen[string(e.Payload)]++
		mu.Unlock()
		return nil
	})
	go outbox.Run(ctx, 100*time.Millisecond)

	container := os.Getenv("TEST_BROKER_CONTAINER")
	outage := func(down bool) {
		if container == "" {
			sw.set(down)
			return
		}
		verb := "start"
		if down {
			verb = "stop"
		}
		if out, err := exec.Command("docker", verb, container).CombinedOutput(); err != nil { // #nosec G204 -- a test helper; the test names the container
			t.Fatalf("docker %s %s: %v\n%s", verb, container, err, out)
		}
	}

	const n = 30
	publish := func(from, to int) {
		for i := from; i < to; i++ {
			if err := bus.Publish(ctx, sdk.Event{Topic: topic, Payload: []byte(fmt.Sprintf("e%02d", i))}); err != nil {
				t.Fatalf("publish %d: %v (the outbox must accept events even when the broker is down)", i, err)
			}
		}
	}
	waitSeen := func(upto int, within time.Duration) bool {
		deadline := time.Now().Add(within)
		for time.Now().Before(deadline) {
			mu.Lock()
			ok := true
			for i := 0; i < upto; i++ {
				if seen[fmt.Sprintf("e%02d", i)] == 0 {
					ok = false
					break
				}
			}
			mu.Unlock()
			if ok {
				return true
			}
			time.Sleep(50 * time.Millisecond)
		}
		return false
	}

	publish(0, 10)
	if !waitSeen(10, 30*time.Second) {
		t.Fatal("events published while the broker was healthy were not delivered")
	}
	outage(true)
	publish(10, 20) // the broker is down: these wait in the outbox
	time.Sleep(500 * time.Millisecond)
	outage(false)
	publish(20, n)
	if !waitSeen(n, 90*time.Second) {
		mu.Lock()
		defer mu.Unlock()
		missing := []string{}
		for i := 0; i < n; i++ {
			if seen[fmt.Sprintf("e%02d", i)] == 0 {
				missing = append(missing, fmt.Sprintf("e%02d", i))
			}
		}
		t.Fatalf("events lost after a broker outage: %v", missing)
	}
}
