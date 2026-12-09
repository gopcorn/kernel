// adapters/postgres/describe.go

package postgres

import (
	"context"
	"time"
)

// Description is what the admin page shows about the database.
type Description struct {
	Open, Max  int
	Migrations []AppliedMigration
}

// AppliedMigration is one migration file that the kernel applied.
type AppliedMigration struct {
	Feature, File, Checksum string
	AppliedAt               time.Time
}

// Describe reads the state of the pool and the migrations that were applied.
func (s *Storage) Describe(ctx context.Context) (Description, error) {
	st := s.pool.Stat()
	d := Description{Open: int(st.TotalConns()), Max: int(st.MaxConns())}
	rows, err := s.pool.Query(ctx, `SELECT feature, name, checksum, applied_at FROM kernel.migrations ORDER BY applied_at, feature, name`)
	if err != nil {
		return d, nil // the table exists only after the first migration
	}
	defer rows.Close()
	for rows.Next() {
		var m AppliedMigration
		if err := rows.Scan(&m.Feature, &m.File, &m.Checksum, &m.AppliedAt); err != nil {
			return d, err
		}
		d.Migrations = append(d.Migrations, m)
	}
	return d, rows.Err()
}
