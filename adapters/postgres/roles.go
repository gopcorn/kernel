// adapters/postgres/roles.go

package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// ensureSchema makes the feature's schema, its NOLOGIN role and its key-value
// table. It is safe to run on every start.
func (s *Storage) ensureSchema(ctx context.Context, feature string) error {
	schema, role := schemaOf(feature), roleOf(feature)
	stmts := []string{
		`CREATE SCHEMA IF NOT EXISTS kernel`,
		`CREATE SCHEMA IF NOT EXISTS ` + schema,
		// CREATE ROLE has no IF NOT EXISTS, so ignore "already exists".
		fmt.Sprintf(`DO $$ BEGIN CREATE ROLE %s NOLOGIN; EXCEPTION WHEN duplicate_object THEN NULL; END $$`, role),
		fmt.Sprintf(`GRANT USAGE, CREATE ON SCHEMA %s TO %s`, schema, role),
		// The kernel's own login role may switch to the feature role.
		fmt.Sprintf(`GRANT %s TO CURRENT_USER`, role),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s.kv (key text PRIMARY KEY, value bytea NOT NULL)`, schema),
		fmt.Sprintf(`GRANT SELECT, INSERT, UPDATE, DELETE ON %s.kv TO %s`, schema, role),
	}
	for _, q := range stmts {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			return fmt.Errorf("%s: %w", q, err)
		}
	}
	return nil
}

// enter makes the open transaction act as the feature: its role, and its
// schema first on the search path. LOCAL means both end with the transaction.
func enter(ctx context.Context, tx pgx.Tx, feature string) error {
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE `+roleOf(feature)); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `SET LOCAL search_path TO `+schemaOf(feature))
	return err
}

// leave puts the transaction back to the kernel's own role.
func leave(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `RESET ROLE`); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `RESET search_path`)
	return err
}
