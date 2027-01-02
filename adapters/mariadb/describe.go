// adapters/mariadb/describe.go

package mariadb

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

// Describe reads the state of the pool. features lists the features whose
// migrations to read: each has its own database.
func (s *Storage) Describe(ctx context.Context, features []string) (Description, error) {
	st := s.db.Stats()
	d := Description{Open: st.OpenConnections, Max: st.MaxOpenConnections}
	for _, f := range features {
		if checkName(f) != nil {
			continue
		}
		rows, err := s.db.QueryContext(ctx, "SELECT name, checksum, applied_at FROM "+dbOf(f)+".kernel_migrations ORDER BY applied_at, name")
		if err != nil {
			continue // the feature has no migrations
		}
		for rows.Next() {
			m := AppliedMigration{Feature: f}
			if err := rows.Scan(&m.File, &m.Checksum, &m.AppliedAt); err != nil {
				rows.Close()
				return d, err
			}
			d.Migrations = append(d.Migrations, m)
		}
		rows.Close()
		if err := rows.Err(); err != nil { // the list would be incomplete
			return d, err
		}
	}
	return d, nil
}
