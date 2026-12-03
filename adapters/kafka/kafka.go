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

// Publish returns once all in-sync replicas have the message.
func (b *Broker) Publish(ctx context.Context, m broker.Message) error {
	if m.Topic == "" {
		return errors.New("kafka: empty topic")
	}
	if err := b.ensureTopic(ctx, m.Topic); err != nil {
		return fmt.Errorf("kafka: create topic %q: %w", m.Topic, err)
	}
	return b.w.WriteMessages(ctx, kafkago.Message{Topic: m.Topic, Value: m.Payload})
}

// ensureTopic creates the topic if it is missing, so a consumer that starts
// before the first publish does not fail on an unknown topic.
func (b *Broker) ensureTopic(ctx context.Context, topic string) error {
	if _, ok := b.known.Load(topic); ok {
		return nil
	}
	if err := b.createTopic(ctx, topic); err != nil && !errors.Is(err, kafkago.TopicAlreadyExists) {
		return err
	}
	b.known.Store(topic, true)
	return nil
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
