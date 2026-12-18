package postgres

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// A pool connects lazily, so these run without a database.
func lazyPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), "postgres://nobody@127.0.0.1:1/none?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestMetricsPoolLines(t *testing.T) {
	var b bytes.Buffer
	NewMetrics(lazyPool(t), nil).WritePrometheus(&b)
	for _, want := range []string{`kernel_db_pool_connections{state="max"}`, "# TYPE kernel_db_pool_acquires_total counter"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in\n%s", want, b.String())
		}
	}
	if strings.Contains(b.String(), "kernel_outbox") {
		t.Fatal("no outbox lines without an outbox")
	}
}

func TestMetricsOutboxUnreachableIsReported(t *testing.T) {
	pool := lazyPool(t)
	var b bytes.Buffer
	NewMetrics(pool, NewOutbox(New(pool), slog.Default())).WritePrometheus(&b)
	if !strings.Contains(b.String(), "kernel_outbox_ok 0") {
		t.Fatalf("a database that cannot be reached must show as kernel_outbox_ok 0:\n%s", b.String())
	}
}
