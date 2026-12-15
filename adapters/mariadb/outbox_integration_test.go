// adapters/mariadb/outbox_integration_test.go

//go:build integration

package mariadb

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

type collector struct {
	mu   sync.Mutex
	got  []string
	fail int // the first n deliveries fail
}

func (c *collector) handle(_ context.Context, e sdk.Event) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail > 0 {
		c.fail--
		return errors.New("handler failed")
	}
	c.got = append(c.got, string(e.Payload))
	return nil
}

func (c *collector) count() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.got) }

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// An event published in a request exists only if the request commits, and is
// delivered once. A failing handler gets the event again until it succeeds.
func TestOutboxIsAtomicWithTheRequestAndRetries(t *testing.T) {
	s := testStorage(t)
	ctx := context.Background()
	if err := s.SetupOutbox(ctx); err != nil {
		t.Fatal(err)
	}
	topic := "t" + sdkSuffix()
	o := NewOutbox(s, quiet())
	c := &collector{fail: 2}
	o.Subscribe(topic, c.handle)

	// A request that fails: its event must not exist.
	res := s.InTransaction(ctx, func(ctx context.Context) sdk.Response {
		if err := o.Publish(ctx, sdk.Event{Topic: topic, Payload: []byte("rolled-back")}); err != nil {
			t.Fatal(err)
		}
		return sdk.Fail(500, "internal", "boom")
	})
	if res.Status != 500 {
		t.Fatalf("status %d", res.Status)
	}
	// A request that succeeds: its event is stored.
	res = s.InTransaction(ctx, func(ctx context.Context) sdk.Response {
		if err := o.Publish(ctx, sdk.Event{Topic: topic, Payload: []byte("committed")}); err != nil {
			t.Fatal(err)
		}
		return sdk.Response{Status: 200}
	})
	if res.Status != 200 {
		t.Fatalf("status %d", res.Status)
	}
	waiting, err := o.Waiting(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	for _, w := range waiting {
		if w.Topic == topic {
			n = w.Waiting
		}
	}
	if n != 1 {
		t.Fatalf("waiting for %s: %d; want 1 (the rolled-back event must not be there)", topic, n)
	}

	run, cancel := context.WithCancel(ctx)
	defer cancel()
	go o.Run(run, 50*time.Millisecond)
	waitFor(t, "the event to be delivered after two failures", func() bool { return c.count() == 1 })
	time.Sleep(300 * time.Millisecond) // it must not arrive a second time
	if c.count() != 1 || c.got[0] != "committed" {
		t.Fatalf("delivered %v", c.got)
	}
	waiting, _ = o.Waiting(ctx)
	for _, w := range waiting {
		if w.Topic == topic {
			t.Fatalf("the event is still waiting after delivery: %+v", w)
		}
	}
}

// Two relays on one table take different rows: nothing is delivered twice.
func TestTwoRelaysDoNotDeliverTheSameEventTwice(t *testing.T) {
	s := testStorage(t)
	ctx := context.Background()
	if err := s.SetupOutbox(ctx); err != nil {
		t.Fatal(err)
	}
	topic := "t" + sdkSuffix()
	c := &collector{}
	a, b := NewOutbox(s, quiet()), NewOutbox(s, quiet())
	a.Subscribe(topic, c.handle)
	b.Subscribe(topic, c.handle)
	const total = 50
	for i := 0; i < total; i++ {
		if err := a.Publish(ctx, sdk.Event{Topic: topic, Payload: []byte{byte(i)}}); err != nil {
			t.Fatal(err)
		}
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	go a.Run(run, 20*time.Millisecond)
	go b.Run(run, 20*time.Millisecond)
	waitFor(t, "all events", func() bool { return c.count() >= total })
	time.Sleep(300 * time.Millisecond)
	if c.count() != total {
		t.Fatalf("delivered %d events; want exactly %d", c.count(), total)
	}
}
