// adapters/streams/streams.go

// Package streams is a broker.Broker on Redis or Valkey Streams.
//
// Each topic is a stream ("kernel:events:<topic>"). Each group is a consumer
// group on it, so kernels in one group share the work and a different group
// gets its own copy. A message stays in the group's pending list until a
// handler accepts it, and one that has been pending too long (a crashed
// consumer, a failed handler) is claimed and delivered again.
//
// Durability is the server's: Redis and Valkey acknowledge an XADD once it is
// in memory, and persist to disk according to their AOF settings. Turn on AOF
// (appendonly yes, appendfsync everysec or always) if events must survive a
// server crash. For stronger guarantees use Kafka, RabbitMQ or NATS.
package streams

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/gopcorn/kernel/adapters/broker"
	goredis "github.com/redis/go-redis/v9"
)

// Broker implements broker.Broker.
type Broker struct {
	rdb      *goredis.Client
	log      *slog.Logger
	consumer string        // unique per process: the name this process uses inside a group
	minIdle  time.Duration // how long a message may sit unacknowledged before it is claimed again
}

var _ broker.Broker = (*Broker)(nil)

// New wraps a client. Get one with redis.Open, which also accepts valkey:// URLs.
func New(rdb *goredis.Client, log *slog.Logger) *Broker {
	if log == nil {
		log = slog.Default()
	}
	host, _ := os.Hostname()
	var r [4]byte
	_, _ = rand.Read(r[:])
	return &Broker{rdb: rdb, log: log, consumer: host + "-" + hex.EncodeToString(r[:]), minIdle: 5 * time.Second}
}

func key(topic string) string { return "kernel:events:" + topic }

func checkTopic(topic string) error {
	if topic == "" || strings.ContainsAny(topic, " \t\r\n") {
		return fmt.Errorf("streams: topic %q must be non-empty with no spaces", topic)
	}
	return nil
}

// Publish appends the message to the topic's stream.
func (b *Broker) Publish(ctx context.Context, m broker.Message) error {
	if err := checkTopic(m.Topic); err != nil {
		return err
	}
	return b.rdb.XAdd(ctx, &goredis.XAddArgs{Stream: key(m.Topic), Values: map[string]any{"p": m.Payload}}).Err()
}

// Subscribe creates the consumer group (from the start of the stream, so
// nothing published before it existed is lost) and consumes in the background.
func (b *Broker) Subscribe(ctx context.Context, topic, group string, h broker.Handler) error {
	if err := checkTopic(topic); err != nil {
		return err
	}
	err := b.rdb.XGroupCreateMkStream(ctx, key(topic), group, "0").Err()
	if err != nil && !strings.Contains(err.Error(), "BUSYGROUP") {
		return fmt.Errorf("streams: create group: %w", err)
	}
	go b.loop(ctx, topic, group, h)
	return nil
}

func (b *Broker) loop(ctx context.Context, topic, group string, h broker.Handler) {
	stream := key(topic)
	for ctx.Err() == nil {
		// 1. take over messages that have been waiting too long (ours that failed, or a dead consumer's)
		claimed, _, err := b.rdb.XAutoClaim(ctx, &goredis.XAutoClaimArgs{
			Stream: stream, Group: group, Consumer: b.consumer, MinIdle: b.minIdle, Start: "0-0", Count: 10,
		}).Result()
		if err != nil && ctx.Err() == nil {
			b.log.Warn("streams claim failed", "topic", topic, "err", err)
		}
		b.handle(ctx, topic, group, h, claimed)

		// 2. read new messages
		res, err := b.rdb.XReadGroup(ctx, &goredis.XReadGroupArgs{
			Group: group, Consumer: b.consumer, Streams: []string{stream, ">"}, Count: 10, Block: time.Second,
		}).Result()
		switch {
		case errors.Is(err, goredis.Nil):
			continue // nothing arrived in the blocking window
		case err != nil:
			if ctx.Err() != nil {
				return
			}
			b.log.Warn("streams read failed", "topic", topic, "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}
		for _, s := range res {
			b.handle(ctx, topic, group, h, s.Messages)
		}
	}
}

func (b *Broker) handle(ctx context.Context, topic, group string, h broker.Handler, msgs []goredis.XMessage) {
	for _, m := range msgs {
		payload, _ := m.Values["p"].(string)
		if err := h(ctx, broker.Message{Topic: topic, Payload: []byte(payload)}); err != nil {
			// Not acknowledged: it stays pending and is claimed again after minIdle.
			b.log.Warn("handler failed; message stays pending", "topic", topic, "id", m.ID, "err", err)
			continue
		}
		if err := b.rdb.XAck(ctx, key(topic), group, m.ID).Err(); err != nil && ctx.Err() == nil {
			b.log.Warn("ack failed", "topic", topic, "id", m.ID, "err", err)
		}
	}
}

// Close does nothing: the caller owns the Redis client.
func (b *Broker) Close() error { return nil }
