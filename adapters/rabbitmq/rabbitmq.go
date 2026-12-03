// adapters/rabbitmq/rabbitmq.go

// Package rabbitmq is a broker.Broker on RabbitMQ.
//
// Every event goes to one durable topic exchange ("kernel.events") with the
// topic as routing key and is stored persistently. Each (group, topic) pair
// has its own durable queue, so kernels in one group share the work and a
// different group gets its own copy. Publishes wait for the broker's confirm;
// consumers acknowledge after the handler returns nil.
package rabbitmq

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/gopcorn/kernel/adapters/broker"
	amqp "github.com/rabbitmq/amqp091-go"
)

const exchange = "kernel.events"

// Broker implements broker.Broker.
type Broker struct {
	url string
	log *slog.Logger

	mu     sync.Mutex
	conn   *amqp.Connection
	pubCh  *amqp.Channel
	closed bool
}

var _ broker.Broker = (*Broker)(nil)

// Open connects and declares the exchange. The connection is re-made when it
// drops: the next Publish, and each consumer's loop, dial again.
func Open(url string, log *slog.Logger) (*Broker, error) {
	if log == nil {
		log = slog.Default()
	}
	b := &Broker{url: url, log: log}
	if _, err := b.connection(); err != nil {
		return nil, err
	}
	return b, nil
}

// connection returns a live connection, dialling if needed. b.mu must not be held.
func (b *Broker) connection() (*amqp.Connection, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, errors.New("rabbitmq: closed")
	}
	if b.conn != nil && !b.conn.IsClosed() {
		return b.conn, nil
	}
	conn, err := amqp.Dial(b.url)
	if err != nil {
		return nil, fmt.Errorf("rabbitmq: %w", err)
	}
	ch, err := conn.Channel()
	if err != nil {
		conn.Close()
		return nil, err
	}
	if err := ch.ExchangeDeclare(exchange, "topic", true, false, false, false, nil); err != nil {
		conn.Close()
		return nil, err
	}
	ch.Close()
	b.conn, b.pubCh = conn, nil
	return conn, nil
}

// publisher returns a channel in confirm mode.
func (b *Broker) publisher() (*amqp.Channel, error) {
	conn, err := b.connection()
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pubCh != nil && !b.pubCh.IsClosed() {
		return b.pubCh, nil
	}
	ch, err := conn.Channel()
	if err != nil {
		return nil, err
	}
	if err := ch.Confirm(false); err != nil {
		ch.Close()
		return nil, err
	}
	b.pubCh = ch
	return ch, nil
}

func checkTopic(topic string) error {
	if topic == "" || strings.ContainsAny(topic, "*#") {
		return fmt.Errorf("rabbitmq: topic %q must be non-empty and contain no * or #", topic)
	}
	return nil
}

// Publish returns once RabbitMQ has confirmed the message.
func (b *Broker) Publish(ctx context.Context, m broker.Message) error {
	if err := checkTopic(m.Topic); err != nil {
		return err
	}
	ch, err := b.publisher()
	if err != nil {
		return err
	}
	// Publishes on one channel are serialised so confirms stay in order.
	b.mu.Lock()
	defer b.mu.Unlock()
	dc, err := ch.PublishWithDeferredConfirmWithContext(ctx, exchange, m.Topic, false, false, amqp.Publishing{
		DeliveryMode: amqp.Persistent,
		ContentType:  "application/octet-stream",
		Body:         m.Payload,
	})
	if err != nil {
		return err
	}
	acked, err := dc.WaitContext(ctx)
	if err != nil {
		return err
	}
	if !acked {
		return errors.New("rabbitmq: the broker did not confirm the message")
	}
	return nil
}

// Subscribe declares the group's queue for the topic, then consumes it in the
// background, reconnecting if the connection drops.
func (b *Broker) Subscribe(ctx context.Context, topic, group string, h broker.Handler) error {
	if err := checkTopic(topic); err != nil {
		return err
	}
	queue := group + "." + topic
	// Declare now so events published from here on are kept, and so a bad
	// setup is reported to the caller instead of only to a log.
	if err := b.declare(queue, topic); err != nil {
		return err
	}
	go func() {
		for ctx.Err() == nil {
			if err := b.consume(ctx, queue, topic, h); err != nil && ctx.Err() == nil {
				b.log.Warn("rabbitmq consumer stopped; retrying", "queue", queue, "err", err)
			}
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
		}
	}()
	return nil
}

func (b *Broker) declare(queue, topic string) error {
	conn, err := b.connection()
	if err != nil {
		return err
	}
	ch, err := conn.Channel()
	if err != nil {
		return err
	}
	defer ch.Close()
	if _, err := ch.QueueDeclare(queue, true, false, false, false, nil); err != nil {
		return err
	}
	return ch.QueueBind(queue, topic, exchange, false, nil)
}

func (b *Broker) consume(ctx context.Context, queue, topic string, h broker.Handler) error {
	if err := b.declare(queue, topic); err != nil {
		return err
	}
	conn, err := b.connection()
	if err != nil {
		return err
	}
	ch, err := conn.Channel()
	if err != nil {
		return err
	}
	defer ch.Close()
	if err := ch.Qos(16, 0, false); err != nil {
		return err
	}
	deliveries, err := ch.Consume(queue, "", false, false, false, false, nil)
	if err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case d, ok := <-deliveries:
			if !ok {
				return errors.New("delivery channel closed")
			}
			if err := h(ctx, broker.Message{Topic: topic, Payload: d.Body}); err != nil {
				b.log.Warn("handler failed; message requeued", "queue", queue, "err", err)
				_ = d.Nack(false, true)
				select { // do not spin on a message that keeps failing
				case <-ctx.Done():
					return nil
				case <-time.After(time.Second):
				}
				continue
			}
			if err := d.Ack(false); err != nil {
				return err
			}
		}
	}
}

func (b *Broker) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	if b.conn != nil {
		return b.conn.Close()
	}
	return nil
}
