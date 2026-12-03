// adapters/broker/bus_test.go

package broker

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/gopcorn/kernel/conformance/adaptertest"
	"github.com/gopcorn/kernel/sdk"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func fast() Options {
	return Options{Group: "t", MaxAttempts: 3, Backoff: time.Millisecond, MaxBackoff: 5 * time.Millisecond, Log: quiet}
}

// The broker bus must pass the same contract as every other bus.
func TestBusContract(t *testing.T) {
	adaptertest.Bus(t, func(t *testing.T) (sdk.Bus, func()) {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		return NewBus(ctx, nil, NewMemory(), fast()), func() {}
	})
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestFailingHandlerIsRetriedThenDeadLettered(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := NewMemory()
	bus := NewBus(ctx, nil, b, fast())

	var mu sync.Mutex
	calls, goodCalls := 0, 0
	bus.Subscribe("orders", func(context.Context, sdk.Event) error {
		mu.Lock()
		calls++
		mu.Unlock()
		return errors.New("always fails")
	})
	bus.Subscribe("orders", func(context.Context, sdk.Event) error { // a healthy neighbour
		mu.Lock()
		goodCalls++
		mu.Unlock()
		return nil
	})

	var dead []Message
	if err := b.Subscribe(ctx, DeadLetterTopic("orders"), "dlq-reader", func(_ context.Context, m Message) error {
		mu.Lock()
		dead = append(dead, m)
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if err := bus.Publish(ctx, sdk.Event{Topic: "orders", Payload: []byte("o1")}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the event is dead-lettered", func() bool { mu.Lock(); defer mu.Unlock(); return len(dead) == 1 })
	mu.Lock()
	defer mu.Unlock()
	if calls != 3 {
		t.Fatalf("failing handler ran %d times, want MaxAttempts=3", calls)
	}
	if goodCalls != 1 {
		t.Fatalf("a failing neighbour must not repeat or block a healthy handler: ran %d times", goodCalls)
	}
	if string(dead[0].Payload) != "o1" {
		t.Fatalf("dead letter = %q", dead[0].Payload)
	}
}

func TestPanickingHandlerDoesNotKillTheConsumer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bus := NewBus(ctx, nil, NewMemory(), fast())
	var mu sync.Mutex
	var seen []string
	bus.Subscribe("t", func(_ context.Context, e sdk.Event) error {
		if string(e.Payload) == "boom" {
			panic("bad event")
		}
		mu.Lock()
		seen = append(seen, string(e.Payload))
		mu.Unlock()
		return nil
	})
	_ = bus.Publish(ctx, sdk.Event{Topic: "t", Payload: []byte("boom")})
	_ = bus.Publish(ctx, sdk.Event{Topic: "t", Payload: []byte("ok")})
	waitFor(t, "the next event is still handled", func() bool { mu.Lock(); defer mu.Unlock(); return len(seen) == 1 })
}

// A broker outage must delay events, not lose them: the relay reports the
// error, the outbox keeps the row, and the next round delivers it.
type flakyBroker struct {
	Broker
	mu   sync.Mutex
	down bool
}

func (f *flakyBroker) setDown(d bool) { f.mu.Lock(); f.down = d; f.mu.Unlock() }
func (f *flakyBroker) Publish(ctx context.Context, m Message) error {
	f.mu.Lock()
	down := f.down
	f.mu.Unlock()
	if down {
		return errors.New("broker unavailable")
	}
	return f.Broker.Publish(ctx, m)
}

func TestRelayReportsBrokerOutage(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fb := &flakyBroker{Broker: NewMemory()}
	bus := NewBus(ctx, nil, fb, fast())
	fb.setDown(true)
	if err := bus.Relay(ctx, "t", []byte("x")); err == nil {
		t.Fatal("Relay must return the broker's error so the outbox keeps the row")
	}
	fb.setDown(false)
	if err := bus.Relay(ctx, "t", []byte("x")); err != nil {
		t.Fatal(err)
	}
}

func TestReplayMovesDeadLettersBack(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := NewMemory()
	for _, p := range []string{"a", "b"} {
		if err := b.Publish(ctx, Message{Topic: DeadLetterTopic("jobs"), Payload: []byte(p)}); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	var got []string
	if err := b.Subscribe(ctx, "jobs", "g", func(_ context.Context, m Message) error {
		mu.Lock()
		got = append(got, string(m.Payload))
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	n, err := Replay(ctx, b, "jobs", "g", 100*time.Millisecond)
	if err != nil || n != 2 {
		t.Fatalf("replayed %d, %v", n, err)
	}
	waitFor(t, "both messages are back on the topic", func() bool { mu.Lock(); defer mu.Unlock(); return len(got) == 2 })
}
