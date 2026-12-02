// adapters/postgres/tx.go

package postgres

import (
	"context"

	"github.com/gopcorn/kernel/sdk"
)

// InTransaction makes Storage a kernel.Transactor: it runs a whole request in
// one transaction. If the context already carries one (a feature called
// another feature), the two share it.
func (s *Storage) InTransaction(ctx context.Context, fn func(context.Context) sdk.Response) sdk.Response {
	if _, ok := txFrom(ctx); ok {
		return fn(ctx)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return sdk.Fail(500, "internal", "internal error")
	}
	// Runs on every way out, including a panic in fn. After Commit it does
	// nothing. It uses a fresh context, because ctx may be cancelled.
	defer tx.Rollback(context.Background())

	res := fn(withTx(ctx, tx))
	if res.Status < 400 { // 0 means "200, filled in later"
		if err := tx.Commit(ctx); err != nil {
			return sdk.Fail(500, "internal", "internal error")
		}
	}
	return res
}
