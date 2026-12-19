// sdk/sql.go

package sdk

import "context"

// Row is one result row. Scan copies its columns into the values you pass.
type Row interface{ Scan(dest ...any) error }

// Rows is a set of result rows. Always Close it.
type Rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
	Close()
}

// SQL is the small part of a database a feature needs to use its own tables.
// Each Tx that a SQL-backed Store gives inside InTx implements SQL. The Store
// itself does not, because the rows of a query must not outlive their
// transaction. When no row matches, Row.Scan returns an error for which
// errors.Is(err, sdk.ErrNotFound) is true, with every adapter and also in a
// features process. Use InSQL, which does the type assertion for you.
type SQL interface {
	Exec(ctx context.Context, query string, args ...any) (rowsAffected int64, err error)
	Query(ctx context.Context, query string, args ...any) (Rows, error)
	QueryRow(ctx context.Context, query string, args ...any) Row
}

// InSQL runs fn in a transaction of s that can run SQL, and commits when fn
// returns nil. A storage without SQL, for example MongoDB, gets 501 no_sql.
// It is the check that every feature with its own tables needs:
//
//	err := sdk.InSQL(ctx, h.Store(), func(db sdk.SQL) error {
//		_, err := db.Exec(ctx, `UPDATE reviews SET stars = $1 WHERE author = $2`, 5, "alice")
//		return err
//	})
func InSQL(ctx context.Context, s Store, fn func(db SQL) error) error {
	return s.InTx(ctx, func(tx Tx) error {
		db, ok := tx.(SQL)
		if !ok {
			return Err(501, "no_sql", "this storage has no SQL")
		}
		return fn(db)
	})
}

// ColumnRows is implemented by Rows that can name their columns. The kernel
// needs it to send the rows of a query to a features process, so a SQL storage
// whose rows do not implement it cannot serve SQL over the socket. The rows of
// the postgres, mariadb and sqlite adapters implement it.
type ColumnRows interface {
	Columns() ([]string, error)
}
