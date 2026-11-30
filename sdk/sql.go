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
// A SQL-backed Store (and each Tx it hands out) also implements SQL: get it
// with db, ok := h.Store().(sdk.SQL).
type SQL interface {
	Exec(ctx context.Context, query string, args ...any) (rowsAffected int64, err error)
	Query(ctx context.Context, query string, args ...any) (Rows, error)
	QueryRow(ctx context.Context, query string, args ...any) Row
}
