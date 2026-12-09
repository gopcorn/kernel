// adapters/sqlite/store.go

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/gopcorn/kernel/sdk"
)

// Store is the sdk.Store one feature gets.
type Store struct {
	s       *Storage
	feature string
}

func (st *Store) db() (*sql.DB, error) { return st.s.open(st.feature) }

// InTx runs fn in one transaction: all its writes land, or none do.
func (st *Store) InTx(ctx context.Context, fn func(sdk.Tx) error) error {
	db, err := st.db()
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() // no effect after Commit
	if err := fn(txn{tx}); err != nil {
		return err
	}
	return tx.Commit()
}

func (st *Store) Get(ctx context.Context, key string) ([]byte, error) {
	db, err := st.db()
	if err != nil {
		return nil, err
	}
	return get(ctx, db, key)
}

func (st *Store) Put(ctx context.Context, key string, value []byte) error {
	db, err := st.db()
	if err != nil {
		return err
	}
	return put(ctx, db, key, value)
}

func (st *Store) Delete(ctx context.Context, key string) error {
	db, err := st.db()
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `DELETE FROM kv WHERE k = ?`, key)
	return err
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func get(ctx context.Context, q execer, key string) ([]byte, error) {
	var v []byte
	err := q.QueryRowContext(ctx, `SELECT v FROM kv WHERE k = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, sdk.ErrNotFound
	}
	if err == nil && v == nil {
		v = []byte{}
	}
	return v, err
}

func put(ctx context.Context, q execer, key string, value []byte) error {
	if value == nil {
		value = []byte{}
	}
	_, err := q.ExecContext(ctx, `INSERT INTO kv (k, v) VALUES (?, ?) ON CONFLICT (k) DO UPDATE SET v = excluded.v`, key, value)
	return err
}

// txn is the sdk.Tx a feature receives inside InTx. It is also an sdk.SQL, so
// a feature with its own tables reaches them with tx.(sdk.SQL).
type txn struct{ tx *sql.Tx }

func (t txn) Get(ctx context.Context, key string) ([]byte, error) { return get(ctx, t.tx, key) }
func (t txn) Put(ctx context.Context, key string, v []byte) error { return put(ctx, t.tx, key, v) }
func (t txn) Delete(ctx context.Context, key string) error {
	_, err := t.tx.ExecContext(ctx, `DELETE FROM kv WHERE k = ?`, key)
	return err
}

func (t txn) Exec(ctx context.Context, query string, args ...any) (int64, error) {
	res, err := t.tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (t txn) Query(ctx context.Context, query string, args ...any) (sdk.Rows, error) {
	rows, err := t.tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return sqlRows{rows}, nil
}

func (t txn) QueryRow(ctx context.Context, query string, args ...any) sdk.Row {
	return sqlRow{t.tx.QueryRowContext(ctx, query, args...)}
}

// sqlRows adapts *sql.Rows, whose Close returns an error, to sdk.Rows.
type sqlRows struct{ *sql.Rows }

func (r sqlRows) Close() { _ = r.Rows.Close() }

// sqlRow reports "no rows" as both sql.ErrNoRows and sdk.ErrNotFound.
type sqlRow struct{ *sql.Row }

func (r sqlRow) Scan(dest ...any) error {
	err := r.Row.Scan(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %w", sdk.ErrNotFound, err)
	}
	return err
}
