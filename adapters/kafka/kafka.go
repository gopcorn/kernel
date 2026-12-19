// adapters/kafka/kafka.go

// Package kafka is a broker.Broker on Apache Kafka. It also works with
// Redpanda, which speaks the same protocol.
//
// Publishes wait for every in-sync replica (acks=all). Each consumer group
// commits an offset only after the handler returns nil, so a crash or a
// failure means the message is delivered again, never skipped.
package kafka

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/gopcorn/kernel/adapters/broker"
	kafkago "github.com/segmentio/kafka-go"
)

// Broker implements broker.Broker.
type Broker struct {
	brokers []string
	w       *kafkago.Writer
	log     *slog.Logger
	known   sync.Map // topics we have already made sure exist

	rmu     sync.Mutex
	readers []*kafkago.Reader // one for each Subscribe, to report the lag
}

// Lag is how many messages the consumers of this broker are behind: the sum
// over every subscription of the messages that are on the topic and not yet read.
func (b *Broker) Lag() int64 {
	b.rmu.Lock()
	defer b.rmu.Unlock()
	var n int64
	for _, r := range b.readers {
		n += r.Stats().Lag
	}
	return n
}

var _ broker.Broker = (*Broker)(nil)

// Open prepares a client for the given bootstrap addresses ("host:9092"). It
// checks that one of them answers.
func Open(ctx context.Context, brokers []string, log *slog.Logger) (*Broker, error) {
	if len(brokers) == 0 {
		return nil, errors.New("kafka: no brokers given")
	}
	if log == nil {
		log = slog.Default()
	}
	d := &kafkago.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", brokers[0])
	if err != nil {
		return nil, fmt.Errorf("kafka: %w", err)
	}
	conn.Close()
	return &Broker{
		brokers: brokers,
		log:     log,
		w: &kafkago.Writer{
			Addr:                   kafkago.TCP(brokers...),
			RequiredAcks:           kafkago.RequireAll,
			AllowAutoTopicCreation: true,
			BatchTimeout:           5 * time.Millisecond,
			MaxAttempts:            10,
		},
	}, nil
}

const (
	// topicReadyTimeout bounds the wait for a new topic to get a leader.
	topicReadyTimeout = 15 * time.Second
	// publishAttempts is how many times Publish tries a write that failed
	// with an error Kafka marks as temporary, such as a topic that a broker
	// does not know about yet.
	publishAttempts = 5
)

// Publish returns once all in-sync replicas have the message.
//
// A write that fails with a temporary Kafka error is tried again, with a
// short pause. The writer retries produce errors itself, but not a failed
// partition lookup, which is what a broker returns for a topic it has not
// heard of yet. Delivery is at least once, so a repeat is allowed.
func (b *Broker) Publish(ctx context.Context, m broker.Message) error {
	if m.Topic == "" {
		return errors.New("kafka: empty topic")
	}
	if err := b.ensureTopic(ctx, m.Topic); err != nil {
		return fmt.Errorf("kafka: create topic %q: %w", m.Topic, err)
	}
	msg := kafkago.Message{Topic: m.Topic, Value: m.Payload}
	pause := 50 * time.Millisecond
	for attempt := 1; ; attempt++ {
		err := b.w.WriteMessages(ctx, msg)
		if err == nil || attempt == publishAttempts || !temporary(err) {
			return err
		}
		b.log.Debug("kafka write failed; will retry", "topic", m.Topic, "attempt", attempt, "err", err)
		select {
		case <-ctx.Done():
			return err
		case <-time.After(pause):
		}
		pause *= 2
	}
}

// temporary reports whether err is a Kafka error that may go away if the
// write is tried again. A batch error counts only if all its parts do.
func temporary(err error) bool {
	var batch kafkago.WriteErrors
	if errors.As(err, &batch) {
		n := 0
		for _, e := range batch {
			if e == nil {
				continue
			}
			if !temporary(e) {
				return false
			}
			n++
		}
		return n > 0
	}
	var ke kafkago.Error
	return errors.As(err, &ke) && ke.Temporary()
}

// ensureTopic creates the topic if it is missing, then waits until it has a
// leader, so that neither the first publish nor a consumer that starts before
// it fails on an unknown topic. A topic is remembered only once it is ready.
func (b *Broker) ensureTopic(ctx context.Context, topic string) error {
	if _, ok := b.known.Load(topic); ok {
		return nil
	}
	if err := b.createTopic(ctx, topic); err != nil && !errors.Is(err, kafkago.TopicAlreadyExists) {
		return err
	}
	// CreateTopics returns once the controller accepts the topic. The brokers
	// learn of it a little later, and until then they answer "unknown topic".
	if err := b.waitReady(ctx, topic); err != nil {
		return err
	}
	b.known.Store(topic, true)
	return nil
}

// waitReady polls the topic's metadata until every partition has a leader.
func (b *Broker) waitReady(ctx context.Context, topic string) error {
	deadline := time.Now().Add(topicReadyTimeout)
	pause := 20 * time.Millisecond
	for {
		if b.topicReady(ctx, topic) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("topic has no leader after %v", topicReadyTimeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
		if pause < 500*time.Millisecond {
			pause *= 2
		}
	}
}

// topicReady asks a broker, on a fresh connection, whether the topic exists
// and each of its partitions has a leader.
func (b *Broker) topicReady(ctx context.Context, topic string) bool {
	d := &kafkago.Dialer{Timeout: 5 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", b.brokers[0])
	if err != nil {
		return false
	}
	defer conn.Close()
	parts, err := conn.ReadPartitions(topic)
	if err != nil || len(parts) == 0 {
		return false
	}
	for _, p := range parts {
		if p.Error != nil || p.Leader.Host == "" {
			return false
		}
	}
	return true
}

func (b *Broker) createTopic(ctx context.Context, topic string) error {
	d := &kafkago.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", b.brokers[0])
	if err != nil {
		return err
	}
	defer conn.Close()
	controller, err := conn.Controller()
	if err != nil {
		return err
	}
	cc, err := d.DialContext(ctx, "tcp", net.JoinHostPort(controller.Host, strconv.Itoa(controller.Port)))
	if err != nil {
		return err
	}
	defer cc.Close()
	return cc.CreateTopics(kafkago.TopicConfig{Topic: topic, NumPartitions: 1, ReplicationFactor: 1})
}

// Subscribe joins the consumer group and handles messages in the background.
// A message whose handler fails is retried in place, after a pause, and its
// offset is committed only when the handler succeeds.
func (b *Broker) Subscribe(ctx context.Context, topic, group string, h broker.Handler) error {
	if err := b.ensureTopic(ctx, topic); err != nil {
		return fmt.Errorf("kafka: create topic %q: %w", topic, err)
	}
	r := kafkago.NewReader(kafkago.ReaderConfig{
		Brokers:     b.brokers,
		GroupID:     group,
		Topic:       topic,
		MinBytes:    1,
		MaxBytes:    10 << 20,
		MaxWait:     250 * time.Millisecond,
		StartOffset: kafkago.FirstOffset, // a new group reads from the start: nothing published before it joined is lost
	})
	b.rmu.Lock()
	b.readers = append(b.readers, r)
	b.rmu.Unlock()
	go func() {
		defer r.Close()
		for {
			m, err := r.FetchMessage(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				b.log.Warn("kafka fetch failed", "topic", topic, "err", err)
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
				continue
			}
			for {
				err := h(ctx, broker.Message{Topic: topic, Payload: m.Value})
				if err == nil {
					break
				}
				b.log.Warn("handler failed; will retry", "topic", topic, "offset", m.Offset, "err", err)
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
			if err := r.CommitMessages(ctx, m); err != nil && ctx.Err() == nil {
				b.log.Warn("kafka commit failed", "topic", topic, "err", err)
			}
		}
	}()
	return nil
}

func (b *Broker) Close() error { return b.w.Close() }
