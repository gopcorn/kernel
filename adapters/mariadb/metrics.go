// adapters/mariadb/metrics.go

package mariadb

import (
	"context"
	"database/sql"
	"io"
	"sync"
	"time"

	"github.com/gopcorn/kernel/adapters/internal/promtext"
)

// Metrics is a kernel.MetricsSource for the connection pool and, when the
// outbox is on, the events that wait in it. See postgres.Metrics.
type Metrics struct {
	db     *sql.DB
	outbox *Outbox // may be nil

	mu     sync.Mutex
	at     time.Time
	cached []TopicWaiting
	failed bool
}

// NewMetrics returns the source. outbox may be nil.
func NewMetrics(db *sql.DB, outbox *Outbox) *Metrics { return &Metrics{db: db, outbox: outbox} }

func (m *Metrics) WritePrometheus(w io.Writer) {
	st := m.db.Stats()
	promtext.Family(w, "kernel_db_pool_connections", "gauge", "Database pool connections by state.")
	promtext.Sample(w, "kernel_db_pool_connections", float64(st.InUse), "state", "acquired")
	promtext.Sample(w, "kernel_db_pool_connections", float64(st.Idle), "state", "idle")
	promtext.Sample(w, "kernel_db_pool_connections", float64(st.OpenConnections), "state", "total")
	promtext.Sample(w, "kernel_db_pool_connections", float64(st.MaxOpenConnections), "state", "max")
	promtext.Family(w, "kernel_db_pool_empty_acquires_total", "counter", "Acquires that had to wait because the pool was empty.")
	promtext.Sample(w, "kernel_db_pool_empty_acquires_total", float64(st.WaitCount))
	promtext.Family(w, "kernel_db_pool_acquire_wait_seconds_total", "counter", "Time spent waiting for a connection.")
	promtext.Sample(w, "kernel_db_pool_acquire_wait_seconds_total", st.WaitDuration.Seconds())
	if m.outbox == nil {
		return
	}
	waiting, ok := m.waiting()
	promtext.Family(w, "kernel_outbox_ok", "gauge", "1 when the outbox could be read on the last scrape.")
	if ok {
		promtext.Sample(w, "kernel_outbox_ok", 1)
	} else {
		promtext.Sample(w, "kernel_outbox_ok", 0)
	}
	promtext.Family(w, "kernel_outbox_unsent_events", "gauge", "Events written to the outbox and not yet delivered, by topic.")
	for _, t := range waiting {
		promtext.Sample(w, "kernel_outbox_unsent_events", float64(t.Waiting), "topic", t.Topic)
	}
	promtext.Family(w, "kernel_outbox_oldest_unsent_seconds", "gauge", "Age of the oldest undelivered event, by topic.")
	for _, t := range waiting {
		promtext.Sample(w, "kernel_outbox_oldest_unsent_seconds", t.Oldest.Seconds(), "topic", t.Topic)
	}
}

func (m *Metrics) waiting() ([]TopicWaiting, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if time.Since(m.at) < 5*time.Second {
		return m.cached, !m.failed
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	w, err := m.outbox.Waiting(ctx)
	m.at, m.failed = time.Now(), err != nil
	if err == nil {
		m.cached = w
	}
	return m.cached, err == nil
}
