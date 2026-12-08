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
// transaction:
//
//	err := h.Store().InTx(ctx, func(tx sdk.Tx) error {
//		db, ok := tx.(sdk.SQL)
//		if !ok {
//			return sdk.Err(501, "no_sql", "this storage has no SQL")
//		}
//		_, err := db.Exec(ctx, `UPDATE reviews SET stars = $1 WHERE author = $2`, 5, "alice")
//		return err
//	})
type SQL interface {
	Exec(ctx context.Context, query string, args ...any) (rowsAffected int64, err error)
	Query(ctx context.Context, query string, args ...any) (Rows, error)
	QueryRow(ctx context.Context, query string, args ...any) Row
}
