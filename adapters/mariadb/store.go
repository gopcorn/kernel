// adapters/mariadb/store.go

package mariadb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/gopcorn/kernel/sdk"
)

// txState is what a request's context carries: its open transaction and which
// feature's database the connection is currently pointed at.
type txState struct {
	tx  *sql.Tx
	cur string // the database selected with USE, "" when none
}

type txKey struct{}

func withTx(ctx context.Context, st *txState) context.Context {
	return context.WithValue(ctx, txKey{}, st)
}

func txFrom(ctx context.Context) (*txState, bool) {
	st, ok := ctx.Value(txKey{}).(*txState)
	return st, ok
}

// Store is the sdk.Store one feature gets.
type Store struct {
	s       *Storage
	feature string
}

var savepoints atomic.Uint64

// run is the one place a transaction is opened. Inside a request it joins the
// request's transaction (in a savepoint, so a failed call does not spoil the
// rest of the request); outside one it opens its own.
func (st *Store) run(ctx context.Context, fn func(q querier) error) error {
	if outer, ok := txFrom(ctx); ok {
		return st.runIn(ctx, outer, fn)
	}
	tx, err := st.s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() // no effect after Commit
	state := &txState{tx: tx}
	q := st.scope(state)
	defer q.sc.rollback() // no effect after commit
	if err := fn(q); err != nil {
		return err
	}
	if err := q.sc.commit(); err != nil { // the SQL of the feature user, when IsolateSQL is on
		return err
	}
	return tx.Commit()
}

func (st *Store) runIn(ctx context.Context, outer *txState, fn func(q querier) error) error {
	sp := fmt.Sprintf("sp%d", savepoints.Add(1))
	if _, err := outer.tx.ExecContext(ctx, "SAVEPOINT "+sp); err != nil {
		return err
	}
	prev := outer.cur
	q := st.scope(outer)
	defer q.sc.rollback()
	err := fn(q)
	if prev != "" && outer.cur != prev { // back to the calling feature's database
		if _, uerr := outer.tx.ExecContext(ctx, "USE "+prev); uerr != nil && err == nil {
			err = uerr
		}
		outer.cur = prev
	}
	if err != nil {
		_, _ = outer.tx.ExecContext(context.Background(), "ROLLBACK TO SAVEPOINT "+sp)
		return err
	}
	if _, err = outer.tx.ExecContext(ctx, "RELEASE SAVEPOINT "+sp); err != nil {
		return err
	}
	return q.sc.commit()
}

// scope points the transaction's connection at this feature's database and
// returns the querier for it.
func (st *Store) scope(state *txState) querier {
	q := querier{state: state, db: dbOf(st.feature)}
	if st.s.iso != nil {
		q.sc = &sqlScope{s: st.s, feature: st.feature}
	}
	return q
}

func (st *Store) InTx(ctx context.Context, fn func(sdk.Tx) error) error {
	return st.run(ctx, func(q querier) error { return fn(q) })
}

func (st *Store) Get(ctx context.Context, key string) (v []byte, err error) {
	err = st.run(ctx, func(q querier) error { v, err = q.Get(ctx, key); return err })
	return v, err
}

func (st *Store) Put(ctx context.Context, key string, value []byte) error {
	return st.run(ctx, func(q querier) error { return q.Put(ctx, key, value) })
}

func (st *Store) Delete(ctx context.Context, key string) error {
	return st.run(ctx, func(q querier) error { return q.Delete(ctx, key) })
}

// querier is the sdk.Tx a feature receives inside InTx. It is also an sdk.SQL:
// the feature's own tables are reached with tx.(sdk.SQL), unqualified, because
// the connection is pointed at the feature's database first.
type querier struct {
	state *txState
	db    string    // quoted database name
	sc    *sqlScope // the SQL of the feature user; nil unless IsolateSQL is on
}

// execer is what feature SQL runs on: a transaction of the feature user when
// IsolateSQL is on, and the transaction of the request otherwise.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// sqlConn picks it.
func (q querier) sqlConn(ctx context.Context) (execer, error) {
	if q.sc != nil {
		return q.sc.begin(ctx)
	}
	if err := q.use(ctx); err != nil {
		return nil, err
	}
	return q.state.tx, nil
}

// use points the connection at this feature's database, once per switch.
func (q querier) use(ctx context.Context) error {
	if q.state.cur == q.db {
		return nil
	}
	if _, err := q.state.tx.ExecContext(ctx, "USE "+q.db); err != nil {
		return err
	}
	q.state.cur = q.db
	return nil
}

func (q querier) Get(ctx context.Context, key string) ([]byte, error) {
	var v []byte
	err := q.state.tx.QueryRowContext(ctx, "SELECT v FROM "+q.db+".kv WHERE k = ?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, sdk.ErrNotFound
	}
	if v == nil && err == nil {
		v = []byte{}
	}
	return v, err
}

func (q querier) Put(ctx context.Context, key string, value []byte) error {
	if value == nil {
		value = []byte{}
	}
	_, err := q.state.tx.ExecContext(ctx,
		"INSERT INTO "+q.db+".kv (k, v) VALUES (?, ?) ON DUPLICATE KEY UPDATE v = VALUES(v)", key, value)
	return err
}

func (q querier) Delete(ctx context.Context, key string) error {
	_, err := q.state.tx.ExecContext(ctx, "DELETE FROM "+q.db+".kv WHERE k = ?", key)
	return err
}

func (q querier) Exec(ctx context.Context, query string, args ...any) (int64, error) {
	c, err := q.sqlConn(ctx)
	if err != nil {
		return 0, err
	}
	res, err := c.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (q querier) Query(ctx context.Context, query string, args ...any) (sdk.Rows, error) {
	c, err := q.sqlConn(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := c.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return sqlRows{rows}, nil
}

// sqlRows adapts *sql.Rows, whose Close returns an error, to sdk.Rows.
type sqlRows struct{ *sql.Rows }

func (r sqlRows) Close() { _ = r.Rows.Close() }

func (q querier) QueryRow(ctx context.Context, query string, args ...any) sdk.Row {
	c, err := q.sqlConn(ctx)
	if err != nil {
		return errRow{err}
	}
	return sqlRow{c.QueryRowContext(ctx, query, args...)}
}

type errRow struct{ err error }

func (r errRow) Scan(...any) error { return r.err }

// InTransaction makes Storage a kernel.Transactor: it runs a whole request in
// one transaction, shared by every feature the request calls.
func (s *Storage) InTransaction(ctx context.Context, fn func(context.Context) sdk.Response) sdk.Response {
	if _, ok := txFrom(ctx); ok {
		return fn(ctx)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return sdk.Fail(500, "internal", "internal error")
	}
	defer tx.Rollback() // every way out, including a panic; no effect after Commit

	res := fn(withTx(ctx, &txState{tx: tx}))
	if res.Status < 400 { // 0 means "200, filled in later"
		if err := tx.Commit(); err != nil {
			return sdk.Fail(500, "internal", "internal error")
		}
	}
	return res
}

// sqlRow reports "no rows" as both sql.ErrNoRows and sdk.ErrNotFound.
type sqlRow struct{ *sql.Row }

func (r sqlRow) Scan(dest ...any) error {
	err := r.Row.Scan(dest...)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %w", sdk.ErrNotFound, err)
	}
	return err
}
