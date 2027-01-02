// adapters/postgres/migrate.go

package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5"
)

// migrationLock is any fixed number, the same in every kernel. Two kernels
// starting together take turns on it.
const migrationLock int64 = 7203411

func (s *Storage) migrate(ctx context.Context, feature string, fsys fs.FS) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	// An advisory lock belongs to one connection, which is why we hold one.
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrationLock); err != nil {
		return err
	}
	defer func() {
		if _, err := conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, migrationLock); err != nil {
			slog.Warn("postgres: the migration lock was not released; other kernels may wait for it", "feature", feature, "err", err)
		}
	}()

	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS kernel.migrations (
		feature    text NOT NULL,
		name       text NOT NULL,
		checksum   text NOT NULL,
		applied_at timestamptz NOT NULL DEFAULT now(),
		PRIMARY KEY (feature, name))`); err != nil {
		return err
	}

	entries, err := fs.ReadDir(fsys, ".") // sorted by name: 0001_ before 0002_
	if err != nil {
		return fmt.Errorf("read migrations: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		data, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		checksum := hex.EncodeToString(sum[:])

		var applied string
		err = conn.QueryRow(ctx, `SELECT checksum FROM kernel.migrations WHERE feature = $1 AND name = $2`,
			feature, e.Name()).Scan(&applied)
		switch {
		case err == nil && applied != checksum:
			return fmt.Errorf("migration %s/%s was changed after it was applied; add a new file instead", feature, e.Name())
		case err == nil:
			continue // already applied, unchanged
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}

		if err := s.applyOne(ctx, conn, feature, e.Name(), string(data), checksum); err != nil {
			return fmt.Errorf("migration %s/%s: %w", feature, e.Name(), err)
		}
	}
	return nil
}

// applyOne runs one file and records it in the same transaction, so a file
// that fails halfway is not recorded and leaves no tables behind.
func (s *Storage) applyOne(ctx context.Context, conn interface {
	Begin(context.Context) (pgx.Tx, error)
}, feature, name, sql, checksum string) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())

	if err := enter(ctx, tx, feature); err != nil { // the tables belong to the feature's role
		return err
	}
	if _, err := tx.Exec(ctx, sql); err != nil {
		return err
	}
	if err := leave(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO kernel.migrations (feature, name, checksum) VALUES ($1, $2, $3)`,
		feature, name, checksum); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
