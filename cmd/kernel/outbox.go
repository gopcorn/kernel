// cmd/kernel/outbox.go

package main

import (
	"context"
	"time"

	"github.com/gopcorn/kernel/adapters/mariadb"
	"github.com/gopcorn/kernel/adapters/postgres"
	"github.com/gopcorn/kernel/sdk"
)

// eventOutbox is the durable outbox of the storage: Postgres or MariaDB. A
// nil value means the storage has none.
type eventOutbox interface {
	sdk.Bus
	SetSink(func(ctx context.Context, topic string, payload []byte) error)
	Run(ctx context.Context, every time.Duration)
	Waiting(ctx context.Context) ([]waitingTopic, error)
}

// waitingTopic is what has not been delivered yet for one topic.
type waitingTopic struct {
	Topic   string
	Waiting int
	Oldest  time.Duration
}

type pgOutbox struct{ *postgres.Outbox }

func (o pgOutbox) Waiting(ctx context.Context) ([]waitingTopic, error) {
	ws, err := o.Outbox.Waiting(ctx)
	out := make([]waitingTopic, len(ws))
	for i, w := range ws {
		out[i] = waitingTopic{Topic: w.Topic, Waiting: w.Waiting, Oldest: w.Oldest}
	}
	return out, err
}

type mariaOutbox struct{ *mariadb.Outbox }

func (o mariaOutbox) Waiting(ctx context.Context) ([]waitingTopic, error) {
	ws, err := o.Outbox.Waiting(ctx)
	out := make([]waitingTopic, len(ws))
	for i, w := range ws {
		out[i] = waitingTopic{Topic: w.Topic, Waiting: w.Waiting, Oldest: w.Oldest}
	}
	return out, err
}
