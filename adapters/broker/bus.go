// adapters/broker/bus.go

package broker

import (
	"context"
	"io"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/gopcorn/kernel/adapters/internal/promtext"
	"github.com/gopcorn/kernel/sdk"
)

// DeadLetterTopic is where an event goes after its handler has failed every
// attempt. Read it, fix the cause, then call Replay.
func DeadLetterTopic(topic string) string { return topic + ".dlq" }

// Options tune delivery. Zero values give the defaults shown.
type Options struct {
	// Group is the consumer group. Kernels that share a group share the work:
	// each event is handled by one of them. Default "kernel".
	Group string
	// MaxAttempts is how many times one handler tries one event before the
	// event is dead-lettered for that handler. Default 5.
	MaxAttempts int
	// Backoff is the wait after the first failure; it doubles each attempt up
	// to MaxBackoff. Defaults 200ms and 10s.
	Backoff, MaxBackoff time.Duration
	Log                 *slog.Logger
}

func (o *Options) fill() {
	if o.Group == "" {
		o.Group = "kernel"
	}
	if o.MaxAttempts <= 0 {
		o.MaxAttempts = 5
	}
	if o.Backoff <= 0 {
		o.Backoff = 200 * time.Millisecond
	}
	if o.MaxBackoff <= 0 {
		o.MaxBackoff = 10 * time.Second
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
}

// Bus is an sdk.Bus backed by a broker.
//
// Publish goes to inner when there is one (normally the Postgres outbox, so the
// event is stored in the request's own transaction) and straight to the
// broker otherwise. Whatever drains the outbox must call Relay for each row.
type Bus struct {
	inner sdk.Bus // the outbox, or nil
	b     Broker
	opt   Options
	ctx   context.Context // consumption stops when it is cancelled

	mu     sync.Mutex
	topics map[string][]sdk.EventHandler

	statMu sync.Mutex
	stats  map[string]*TopicCounts
}

// TopicCounts counts what happened to the events of one topic since the process started.
type TopicCounts struct {
	Retries     int64 // times a handler failed and was tried again
	DeadLetters int64 // events moved to the dead-letter topic
	Published   int64 // events this process published
	Handled     int64 // handler runs that succeeded
}

// Counts returns what the bus counted for each topic.
func (x *Bus) Counts() map[string]TopicCounts {
	x.statMu.Lock()
	defer x.statMu.Unlock()
	out := make(map[string]TopicCounts, len(x.stats))
	for t, c := range x.stats {
		out[t] = *c
	}
	return out
}

func (x *Bus) count(topic string, fn func(*TopicCounts)) {
	x.statMu.Lock()
	defer x.statMu.Unlock()
	if x.stats == nil {
		x.stats = map[string]*TopicCounts{}
	}
	c := x.stats[topic]
	if c == nil {
		c = &TopicCounts{}
		x.stats[topic] = c
	}
	fn(c)
}

// Topics lists the topics that have a handler.
func (x *Bus) Topics() []string {
	x.mu.Lock()
	defer x.mu.Unlock()
	out := make([]string, 0, len(x.topics))
	for t := range x.topics {
		out = append(out, t)
	}
	return out
}

// Replay moves the dead letters of a topic back, once. It uses the group of this bus.
func (x *Bus) Replay(ctx context.Context, topic string) (int, error) {
	return Replay(ctx, x.b, topic, x.opt.Group, 3*time.Second)
}

// NewBus returns a bus. ctx bounds every consumer it starts.
func NewBus(ctx context.Context, inner sdk.Bus, b Broker, opt Options) *Bus {
	opt.fill()
	return &Bus{inner: inner, b: b, opt: opt, ctx: ctx, topics: map[string][]sdk.EventHandler{}}
}

// Durable tells the kernel that events are kept for a feature that is switched
// off (they are retried, then dead-lettered, never silently dropped).
func (x *Bus) Durable() {}

func (x *Bus) Publish(ctx context.Context, e sdk.Event) error {
	var err error
	if x.inner != nil {
		err = x.inner.Publish(ctx, e)
	} else {
		err = x.b.Publish(ctx, Message{Topic: e.Topic, Payload: e.Payload})
	}
	if err == nil {
		x.count(e.Topic, func(c *TopicCounts) { c.Published++ })
	}
	return err
}

// Relay publishes one stored event to the broker. Give it to the outbox as its
// sink; the outbox marks the row sent only when Relay returns nil.
func (x *Bus) Relay(ctx context.Context, topic string, payload []byte) error {
	return x.b.Publish(ctx, Message{Topic: topic, Payload: payload})
}

// Subscribe adds a handler. The first handler for a topic starts one broker
// subscription for it; every handler then sees every event on the topic.
func (x *Bus) Subscribe(topic string, h sdk.EventHandler) {
	x.mu.Lock()
	first := len(x.topics[topic]) == 0
	x.topics[topic] = append(x.topics[topic], h)
	x.mu.Unlock()
	if !first {
		return
	}
	if err := x.b.Subscribe(x.ctx, topic, x.opt.Group, func(ctx context.Context, m Message) error {
		return x.dispatch(ctx, m)
	}); err != nil {
		x.opt.Log.Error("subscribe to broker", "topic", topic, "err", err)
	}
}

// dispatch runs every handler for a message. A handler that keeps failing is
// dead-lettered on its own and does not hold back the others. The message is
// acknowledged (nil) unless the dead-letter publish itself fails, in which
// case the broker redelivers it.
func (x *Bus) dispatch(ctx context.Context, m Message) error {
	x.mu.Lock()
	handlers := append([]sdk.EventHandler(nil), x.topics[m.Topic]...)
	x.mu.Unlock()

	var dlqErr error
	for _, h := range handlers {
		if err := x.attempt(ctx, h, m); err != nil {
			x.opt.Log.Error("event dead-lettered", "topic", m.Topic, "err", err)
			x.count(m.Topic, func(c *TopicCounts) { c.DeadLetters++ })
			if perr := x.b.Publish(ctx, Message{Topic: DeadLetterTopic(m.Topic), Payload: m.Payload}); perr != nil {
				dlqErr = perr
			}
		}
	}
	return dlqErr
}

// attempt runs one handler up to MaxAttempts times with growing pauses.
func (x *Bus) attempt(ctx context.Context, h sdk.EventHandler, m Message) (err error) {
	wait := x.opt.Backoff
	for i := 1; i <= x.opt.MaxAttempts; i++ {
		err = safely(ctx, h, sdk.Event{Topic: m.Topic, Payload: m.Payload})
		if err == nil {
			x.count(m.Topic, func(c *TopicCounts) { c.Handled++ })
			return nil
		}
		x.opt.Log.Warn("event handler failed", "topic", m.Topic, "attempt", i, "err", err)
		x.count(m.Topic, func(c *TopicCounts) { c.Retries++ })
		if i == x.opt.MaxAttempts {
			break
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return ctx.Err()
		}
		if wait *= 2; wait > x.opt.MaxBackoff {
			wait = x.opt.MaxBackoff
		}
	}
	return err
}

// safely turns a handler panic into an error, so one bad event cannot kill the consumer.
func safely(ctx context.Context, h sdk.EventHandler, e sdk.Event) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = &panicError{p}
		}
	}()
	return h(ctx, e)
}

type panicError struct{ v any }

func (p *panicError) Error() string { return "handler panicked" }

// Replay publishes every message waiting on topic's dead-letter topic back to
// topic, once, and returns how many it moved. Run it after fixing the cause.
func Replay(ctx context.Context, b Broker, topic, group string, idle time.Duration) (int, error) {
	n := 0
	done := make(chan struct{})
	var mu sync.Mutex
	var firstErr error
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	timer := time.NewTimer(idle)
	defer timer.Stop()
	err := b.Subscribe(ctx, DeadLetterTopic(topic), group+".replay", func(ctx context.Context, m Message) error {
		if err := b.Publish(ctx, Message{Topic: topic, Payload: m.Payload}); err != nil {
			mu.Lock()
			if firstErr == nil {
				firstErr = err
			}
			mu.Unlock()
			return err
		}
		mu.Lock()
		n++
		mu.Unlock()
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(idle)
		return nil
	})
	if err != nil {
		return 0, err
	}
	go func() {
		select {
		case <-timer.C:
		case <-ctx.Done():
		}
		close(done)
	}()
	<-done
	mu.Lock()
	defer mu.Unlock()
	return n, firstErr
}

// WritePrometheus makes the bus a kernel.MetricsSource: events published,
// handled, retried and dead-lettered, for each topic, since the process started.
func (x *Bus) WritePrometheus(w io.Writer) {
	counts := x.Counts()
	topics := make([]string, 0, len(counts))
	for t := range counts {
		topics = append(topics, t)
	}
	sort.Strings(topics)
	for _, m := range []struct {
		name, help string
		get        func(TopicCounts) int64
	}{
		{"kernel_events_published_total", "Events published by this kernel, by topic.", func(c TopicCounts) int64 { return c.Published }},
		{"kernel_events_handled_total", "Event handler runs that succeeded, by topic.", func(c TopicCounts) int64 { return c.Handled }},
		{"kernel_event_retries_total", "Times an event handler failed and was tried again, by topic.", func(c TopicCounts) int64 { return c.Retries }},
		{"kernel_event_dead_letters_total", "Events moved to the dead-letter topic, by topic.", func(c TopicCounts) int64 { return c.DeadLetters }},
	} {
		promtext.Family(w, m.name, "counter", m.help)
		for _, t := range topics {
			promtext.Sample(w, m.name, float64(m.get(counts[t])), "topic", t)
		}
	}
}
