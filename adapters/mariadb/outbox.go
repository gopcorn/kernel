// adapters/mariadb/outbox.go

package mariadb

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// SetupOutbox creates the outbox table in the kernel_system database. Call it
// once at start-up. The relay needs FOR UPDATE SKIP LOCKED: MariaDB 10.6 or
// newer, or MySQL 8.0.1 or newer.
func (s *Storage) SetupOutbox(ctx context.Context) error {
	for _, q := range []string{
		"CREATE DATABASE IF NOT EXISTS kernel_system CHARACTER SET utf8mb4",
		`CREATE TABLE IF NOT EXISTS kernel_system.outbox (
			id         BIGINT AUTO_INCREMENT PRIMARY KEY,
			topic      VARCHAR(255) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
			payload    LONGBLOB NOT NULL,
			created_at TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
			sent_at    TIMESTAMP(6) NULL,
			KEY outbox_unsent (sent_at, id)
		) ENGINE=InnoDB`,
	} {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("outbox setup: %w", err)
		}
	}
	return nil
}

// Outbox is an sdk.Bus that cannot lose events. Publish writes a row in the
// request's own transaction, so the event exists only if the request commits;
// Run delivers the rows later. It is the MariaDB twin of the Postgres outbox.
type Outbox struct {
	s   *Storage
	log *slog.Logger

	mu   sync.RWMutex
	subs map[string][]sdk.EventHandler
	sink func(ctx context.Context, topic string, payload []byte) error
}

// NewOutbox makes an outbox on s. Call SetupOutbox first.
func NewOutbox(s *Storage, log *slog.Logger) *Outbox {
	return &Outbox{s: s, log: log, subs: map[string][]sdk.EventHandler{}}
}

// SetSink sends each stored event to a message broker instead of to this
// process's own subscribers. A row is marked sent only when the sink returns
// nil, so a broker outage delays events but never loses them. Call it before Run.
func (o *Outbox) SetSink(sink func(ctx context.Context, topic string, payload []byte) error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.sink = sink
}

// Durable tells the kernel this bus keeps events: an event for a switched-off
// feature is kept for later, not dropped.
func (o *Outbox) Durable() {}

func (o *Outbox) Subscribe(topic string, h sdk.EventHandler) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.subs[topic] = append(o.subs[topic], h)
}

// Publish records the event. Inside a request it uses the request's
// transaction, so the event exists only if the request commits.
func (o *Outbox) Publish(ctx context.Context, e sdk.Event) error {
	const q = "INSERT INTO kernel_system.outbox (topic, payload) VALUES (?, ?)"
	if st, ok := txFrom(ctx); ok {
		_, err := st.tx.ExecContext(ctx, q, e.Topic, e.Payload)
		return err
	}
	_, err := o.s.db.ExecContext(ctx, q, e.Topic, e.Payload)
	return err
}

type row struct {
	id      int64
	topic   string
	payload []byte
}

// Run delivers events until ctx is cancelled. Start it in a goroutine.
func (o *Outbox) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if err := o.deliverBatch(ctx); err != nil && ctx.Err() == nil {
			o.log.Error("outbox relay", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// deliverBatch locks up to 100 unsent rows, delivers them and marks them sent.
// SKIP LOCKED lets two kernels run a relay together: each takes different rows.
func (o *Outbox) deliverBatch(ctx context.Context) error {
	tx, err := o.s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() // no effect after Commit

	rows, err := tx.QueryContext(ctx, `SELECT id, topic, payload FROM kernel_system.outbox
		WHERE sent_at IS NULL ORDER BY id LIMIT 100 FOR UPDATE SKIP LOCKED`)
	if err != nil {
		return err
	}
	var batch []row
	for rows.Next() { // read them all before using tx again
		var r row
		if err := rows.Scan(&r.id, &r.topic, &r.payload); err != nil {
			rows.Close()
			return err
		}
		batch = append(batch, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	for _, r := range batch {
		if err := o.deliver(ctx, r); err != nil {
			// Leave it unsent: it is tried again next round.
			o.log.Warn("event not delivered", "id", r.id, "topic", r.topic, "err", err)
			continue
		}
		if _, err := tx.ExecContext(ctx, "UPDATE kernel_system.outbox SET sent_at = CURRENT_TIMESTAMP(6) WHERE id = ?", r.id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// deliver calls every subscriber. A single failure fails the whole row, so
// subscribers that already succeeded will see it again: handlers must be
// idempotent.
func (o *Outbox) deliver(ctx context.Context, r row) error {
	o.mu.RLock()
	handlers := append([]sdk.EventHandler(nil), o.subs[r.topic]...)
	sink := o.sink
	o.mu.RUnlock()
	if sink != nil {
		return sink(ctx, r.topic, r.payload)
	}
	for _, h := range handlers {
		if err := h(ctx, sdk.Event{Topic: r.topic, Payload: r.payload}); err != nil {
			return err
		}
	}
	return nil
}

// TopicWaiting is the number of events of one topic that have not been
// delivered yet.
type TopicWaiting struct {
	Topic   string
	Waiting int
	Oldest  time.Duration // the age of the oldest of them
}

// Waiting reads the events that wait in the outbox, for each topic.
func (o *Outbox) Waiting(ctx context.Context) ([]TopicWaiting, error) {
	rows, err := o.s.db.QueryContext(ctx, `SELECT topic, COUNT(*), COALESCE(TIMESTAMPDIFF(MICROSECOND, MIN(created_at), CURRENT_TIMESTAMP(6)), 0)
		FROM kernel_system.outbox WHERE sent_at IS NULL GROUP BY topic ORDER BY topic`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TopicWaiting
	for rows.Next() {
		var t TopicWaiting
		var micros int64
		if err := rows.Scan(&t.Topic, &t.Waiting, &micros); err != nil {
			return nil, err
		}
		t.Oldest = time.Duration(micros) * time.Microsecond
		out = append(out, t)
	}
	return out, rows.Err()
}
