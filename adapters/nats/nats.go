// adapters/nats/nats.go

// Package nats is a broker.Broker on NATS JetStream.
//
// Events live in one persistent stream ("KERNEL_EVENTS", subjects
// "kernel.events.>"). Each (group, topic) is a durable pull consumer with
// explicit acknowledgements, so kernels in one group share the work and a
// message is redelivered until a handler accepts it. Publishes wait for the
// JetStream acknowledgement.
package nats

import (
	"context"
	"crypto/sha1" // #nosec G505 -- shortens a name, see durable
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/gopcorn/kernel/adapters/broker"
	natsgo "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

const (
	streamName    = "KERNEL_EVENTS"
	subjectPrefix = "kernel.events."
)

// Broker implements broker.Broker.
type Broker struct {
	nc  *natsgo.Conn
	js  jetstream.JetStream
	log *slog.Logger
}

var _ broker.Broker = (*Broker)(nil)

// Open connects (reconnecting on its own if the server restarts) and makes
// sure the stream exists.
func Open(ctx context.Context, url string, log *slog.Logger) (*Broker, error) {
	if log == nil {
		log = slog.Default()
	}
	nc, err := natsgo.Connect(url, natsgo.MaxReconnects(-1), natsgo.ReconnectWait(time.Second), natsgo.Name("gopcorn-kernel"))
	if err != nil {
		return nil, fmt.Errorf("nats: %w", err)
	}
	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return nil, err
	}
	if _, err := js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:     streamName,
		Subjects: []string{subjectPrefix + ">"},
		Storage:  jetstream.FileStorage,
		MaxAge:   7 * 24 * time.Hour,
	}); err != nil {
		nc.Close()
		return nil, fmt.Errorf("nats: stream: %w", err)
	}
	return &Broker{nc: nc, js: js, log: log}, nil
}

func subject(topic string) (string, error) {
	if topic == "" || strings.ContainsAny(topic, " \t\r\n*>") || strings.HasPrefix(topic, ".") || strings.HasSuffix(topic, ".") || strings.Contains(topic, "..") {
		return "", fmt.Errorf("nats: topic %q must be dot-separated words with no spaces, * or >", topic)
	}
	return subjectPrefix + topic, nil
}

// durable makes a consumer name from group and topic. Names may not contain
// dots, so the topic is shortened to a hash: different topics never collide.
func durable(group, topic string) string {
	sum := sha1.Sum([]byte(topic)) // #nosec G401 -- not security; another hash renames the consumers, and they read the stream again
	clean := strings.Map(func(r rune) rune {
		if r == '.' || r == '*' || r == '>' || r == ' ' || r == '/' || r == '\\' {
			return '_'
		}
		return r
	}, group)
	return clean + "-" + hex.EncodeToString(sum[:6])
}

// Publish returns once JetStream has stored the message.
func (b *Broker) Publish(ctx context.Context, m broker.Message) error {
	subj, err := subject(m.Topic)
	if err != nil {
		return err
	}
	_, err = b.js.Publish(ctx, subj, m.Payload)
	return err
}

// Subscribe attaches the group's durable consumer to the topic and handles
// messages in the background. A handler error asks for redelivery after a pause.
func (b *Broker) Subscribe(ctx context.Context, topic, group string, h broker.Handler) error {
	subj, err := subject(topic)
	if err != nil {
		return err
	}
	cons, err := b.js.CreateOrUpdateConsumer(ctx, streamName, jetstream.ConsumerConfig{
		Durable:       durable(group, topic),
		FilterSubject: subj,
		AckPolicy:     jetstream.AckExplicitPolicy,
		DeliverPolicy: jetstream.DeliverAllPolicy, // a new group reads from the start: nothing published before it joined is lost
		AckWait:       30 * time.Second,
	})
	if err != nil {
		return fmt.Errorf("nats: consumer: %w", err)
	}
	cc, err := cons.Consume(func(msg jetstream.Msg) {
		if err := h(ctx, broker.Message{Topic: topic, Payload: msg.Data()}); err != nil {
			b.log.Warn("handler failed; message will be redelivered", "topic", topic, "err", err)
			_ = msg.NakWithDelay(time.Second)
			return
		}
		if err := msg.Ack(); err != nil && !errors.Is(err, context.Canceled) {
			b.log.Warn("ack failed", "topic", topic, "err", err)
		}
	})
	if err != nil {
		return fmt.Errorf("nats: consume: %w", err)
	}
	go func() {
		<-ctx.Done()
		cc.Stop()
	}()
	return nil
}

func (b *Broker) Close() error {
	if err := b.nc.Drain(); err != nil {
		b.log.Warn("nats: drain on close", "err", err)
	}
	return nil
}
