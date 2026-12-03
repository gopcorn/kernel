// adapters/postgres/flags.go

package postgres

import (
	"context"
	"fmt"
)

// Flags is a FlagStore that keeps feature flags in Postgres, so every kernel
// that shares the database sees the same switches and they survive restarts.
// It satisfies kernel.FlagStore without importing the kernel package.
type Flags struct{ s *Storage }

// NewFlags returns the store. Call Setup once at start-up.
func NewFlags(s *Storage) *Flags { return &Flags{s: s} }

// Setup creates the flags table.
func (f *Flags) Setup(ctx context.Context) error {
	for _, q := range []string{
		`CREATE SCHEMA IF NOT EXISTS kernel`,
		`CREATE TABLE IF NOT EXISTS kernel.flags (
			feature    text PRIMARY KEY,
			enabled    boolean NOT NULL,
			updated_at timestamptz NOT NULL DEFAULT now())`,
	} {
		if _, err := f.s.pool.Exec(ctx, q); err != nil {
			return fmt.Errorf("flags setup: %w", err)
		}
	}
	return nil
}

func (f *Flags) Load(ctx context.Context) (map[string]bool, error) {
	rows, err := f.s.pool.Query(ctx, `SELECT feature, enabled FROM kernel.flags`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		var on bool
		if err := rows.Scan(&name, &on); err != nil {
			return nil, err
		}
		out[name] = on
	}
	return out, rows.Err()
}

func (f *Flags) Save(ctx context.Context, feature string, enabled bool) error {
	_, err := f.s.pool.Exec(ctx, `
		INSERT INTO kernel.flags (feature, enabled) VALUES ($1, $2)
		ON CONFLICT (feature) DO UPDATE SET enabled = EXCLUDED.enabled, updated_at = now()`,
		feature, enabled)
	return err
}
