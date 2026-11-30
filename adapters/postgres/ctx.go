// adapters/postgres/ctx.go

package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// txKey is an empty type only this package can name, so nothing else can read
// or overwrite the value by accident.
type txKey struct{}

func withTx(ctx context.Context, tx pgx.Tx) context.Context {
	return context.WithValue(ctx, txKey{}, tx)
}

func txFrom(ctx context.Context) (pgx.Tx, bool) {
	tx, ok := ctx.Value(txKey{}).(pgx.Tx)
	return tx, ok
}
