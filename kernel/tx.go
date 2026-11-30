// kernel/tx.go

package kernel

import (
	"context"
	"errors"

	"github.com/gopcorn/kernel/sdk"
)

// Transactor is an optional interface for a Storage that can run a whole
// request in one database transaction (the Postgres adapter does).
type Transactor interface {
	// InTransaction runs fn inside one transaction and passes fn a context
	// that carries it. If ctx already carries one (a feature called another
	// feature), it just runs fn: the two share the outer transaction. The
	// outermost call commits when fn returns a status below 400, and rolls
	// back otherwise, and also when fn panics.
	InTransaction(ctx context.Context, fn func(ctx context.Context) sdk.Response) sdk.Response
}

// runHandler runs an operation's handler, inside a transaction when the
// storage supports one.
func (k *Kernel) runHandler(ctx context.Context, op sdk.Op, r sdk.Request) sdk.Response {
	if t, ok := k.storage.(Transactor); ok {
		return t.InTransaction(ctx, func(ctx context.Context) sdk.Response {
			return op.Handle(ctx, r)
		})
	}
	return op.Handle(ctx, r)
}

// errFeatureOff is returned to a durable bus when an event is due for a
// feature that is switched off. The bus keeps the event and tries again later.
var errFeatureOff = errors.New("feature is switched off")

// durable is implemented by a bus that stores events and redelivers them.
type durable interface{ Durable() }
