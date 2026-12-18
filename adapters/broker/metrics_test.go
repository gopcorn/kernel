package broker

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

func TestBusMetrics(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := NewBus(ctx, nil, NewMemory(), Options{MaxAttempts: 2, Backoff: time.Millisecond, MaxBackoff: time.Millisecond})
	done := make(chan struct{}, 4)
	b.Subscribe("ok", func(context.Context, sdk.Event) error { done <- struct{}{}; return nil })
	b.Subscribe("bad", func(context.Context, sdk.Event) error { done <- struct{}{}; return context.DeadlineExceeded })
	b.Publish(ctx, sdk.Event{Topic: "ok", Payload: []byte("1")})
	b.Publish(ctx, sdk.Event{Topic: "bad", Payload: []byte("1")})
	for i := 0; i < 3; i++ {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("handlers did not run")
		}
	}
	time.Sleep(50 * time.Millisecond)
	var out bytes.Buffer
	b.WritePrometheus(&out)
	for _, want := range []string{
		`kernel_events_published_total{topic="ok"} 1`, `kernel_events_handled_total{topic="ok"} 1`,
		`kernel_event_retries_total{topic="bad"} 2`, `kernel_event_dead_letters_total{topic="bad"} 1`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in\n%s", want, out.String())
		}
	}
}
