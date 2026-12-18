//go:build integration

package postgres

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/gopcorn/kernel/sdk"
)

func TestMetricsOutboxBacklogAgainstPostgres(t *testing.T) {
	s := testStorage(t)
	ctx := context.Background()
	if err := s.SetupOutbox(ctx); err != nil {
		t.Fatal(err)
	}
	ob := NewOutbox(s, slog.Default())
	topic := uniqueName("metrics.")
	// No Run loop: the rows stay unsent.
	for i := 0; i < 3; i++ {
		if err := ob.Publish(ctx, sdk.Event{Topic: topic, Payload: []byte("x")}); err != nil {
			t.Fatal(err)
		}
	}
	var b bytes.Buffer
	NewMetrics(s.pool, ob).WritePrometheus(&b)
	out := b.String()
	if !strings.Contains(out, "kernel_outbox_ok 1") || !strings.Contains(out, `kernel_outbox_unsent_events{topic="`+topic+`"} 3`) ||
		!strings.Contains(out, `kernel_outbox_oldest_unsent_seconds{topic="`+topic+`"}`) {
		t.Fatalf("outbox lines:\n%s", out)
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM kernel.outbox WHERE topic = $1`, topic); err != nil {
		t.Fatal(err)
	}
}
