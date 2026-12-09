// adapters/postgres/store.go

package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/gopcorn/kernel/sdk"
	"github.com/jackc/pgx/v5"
)

// Store is the sdk.Store one feature gets. Every call runs as the feature's
// role, with the feature's schema on the search path.
type Store struct {
	s       *Storage
	feature string
}

// run is the one place a transaction is opened. Inside a request it joins the
// request's transaction; outside one (the outbox relay, a test) it opens its own.
func (st *Store) run(ctx context.Context, fn func(tx pgx.Tx) error) error {
	if outer, ok := txFrom(ctx); ok {
		return st.runIn(ctx, outer, fn)
	}
	tx, err := st.s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background()) // no effect after Commit
	if err := st.runIn(ctx, tx, fn); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// runIn runs fn as this feature inside tx. A savepoint (a nested transaction)
// keeps a failed fn from spoiling the rest of the request's transaction.
func (st *Store) runIn(ctx context.Context, tx pgx.Tx, fn func(tx pgx.Tx) error) error {
	sp, err := tx.Begin(ctx) // on an open transaction, pgx makes a savepoint
	if err != nil {
		return err
	}
	defer sp.Rollback(context.Background())

	if err := enter(ctx, sp, st.feature); err != nil {
		return err
	}
	if err := fn(sp); err != nil {
		return err
	}
	if err := leave(ctx, sp); err != nil {
		return err
	}
	return sp.Commit(ctx) // releases the savepoint
}

func (st *Store) InTx(ctx context.Context, fn func(sdk.Tx) error) error {
	return st.run(ctx, func(tx pgx.Tx) error { return fn(dbTx{tx}) })
}

func (st *Store) Get(ctx context.Context, key string) (v []byte, err error) {
	err = st.run(ctx, func(tx pgx.Tx) error { v, err = dbTx{tx}.Get(ctx, key); return err })
	return v, err
}

func (st *Store) Put(ctx context.Context, key string, value []byte) error {
	return st.run(ctx, func(tx pgx.Tx) error { return dbTx{tx}.Put(ctx, key, value) })
}

func (st *Store) Delete(ctx context.Context, key string) error {
	return st.run(ctx, func(tx pgx.Tx) error { return dbTx{tx}.Delete(ctx, key) })
}

// dbTx is the sdk.Tx a feature receives inside InTx. It is also an sdk.SQL,
// so a feature that has its own tables reaches them with tx.(sdk.SQL).
type dbTx struct{ tx pgx.Tx }

func (t dbTx) Get(ctx context.Context, key string) ([]byte, error) {
	var v []byte
	err := t.tx.QueryRow(ctx, `SELECT value FROM kv WHERE key = $1`, key).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, sdk.ErrNotFound
	}
	return v, err
}

func (t dbTx) Put(ctx context.Context, key string, value []byte) error {
	_, err := t.tx.Exec(ctx, `INSERT INTO kv (key, value) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, key, value)
	return err
}

func (t dbTx) Delete(ctx context.Context, key string) error {
	_, err := t.tx.Exec(ctx, `DELETE FROM kv WHERE key = $1`, key)
	return err
}

func (t dbTx) Exec(ctx context.Context, query string, args ...any) (int64, error) {
	tag, err := t.tx.Exec(ctx, query, args...)
	return tag.RowsAffected(), err
}

func (t dbTx) Query(ctx context.Context, query string, args ...any) (sdk.Rows, error) {
	rows, err := t.tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return pgRows{rows}, nil
}

// pgRows adds Columns, which sdk.ColumnRows needs, to pgx.Rows.
type pgRows struct{ pgx.Rows }

func (r pgRows) Columns() ([]string, error) {
	fds := r.FieldDescriptions()
	names := make([]string, len(fds))
	for i, fd := range fds {
		names[i] = fd.Name
	}
	return names, nil
}

func (t dbTx) QueryRow(ctx context.Context, query string, args ...any) sdk.Row {
	return pgRow{t.tx.QueryRow(ctx, query, args...)}
}

// pgRow reports "no rows" as both pgx.ErrNoRows and sdk.ErrNotFound.
type pgRow struct{ pgx.Row }

func (r pgRow) Scan(dest ...any) error {
	err := r.Row.Scan(dest...)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: %w", sdk.ErrNotFound, err)
	}
	return err
}
