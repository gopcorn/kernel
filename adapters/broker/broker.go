// adapters/broker/broker.go

// Package broker connects the kernel's event bus to a message broker such as
// RabbitMQ or Kafka.
//
// The pieces fit like this:
//
//	publish (in a request)         relay                       consume
//	feature -> outbox row  --->  Outbox.Run  --->  Broker.Publish  --->  broker  --->  Bus handlers
//	(same transaction)            (retries until the broker confirms)            (retry, then dead-letter)
//
// The outbox (see adapters/postgres) stays the source of truth: an event
// exists only if the request that published it committed, and it is not marked
// sent until the broker has confirmed it. Delivery to handlers is at least
// once, so handlers must be idempotent.
package broker

import "context"

// Message is one event on the wire.
type Message struct {
	Topic   string
	Payload []byte
}

// Handler processes one message. Returning nil acknowledges it; an error asks
// the broker to deliver it again.
type Handler func(ctx context.Context, m Message) error

// Broker is the port a message broker implements. It is deliberately small.
type Broker interface {
	// Publish returns only once the broker has durably accepted the message
	// (a publisher confirm, or an acknowledgement from all in-sync replicas).
	Publish(ctx context.Context, m Message) error
	// Subscribe starts consuming a topic as part of a consumer group: among
	// the consumers sharing a group, each message goes to one of them. It
	// returns at once and consumes until ctx is cancelled. A message is
	// acknowledged only after h returns nil.
	Subscribe(ctx context.Context, topic, group string, h Handler) error
	// Close releases the broker's connections.
	Close() error
}
