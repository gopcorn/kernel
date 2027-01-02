// adapters/mariadb/migrate.go

package mariadb

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
)

// migrationLockName is the same in every kernel: two kernels starting together
// take turns on it. GET_LOCK belongs to one connection, which is why we hold one.
const migrationLockName = "gopcorn_kernel_migrate"

func (s *Storage) migrate(ctx context.Context, feature string, fsys fs.FS) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	var got sql.NullInt64
	if err := conn.QueryRowContext(ctx, `SELECT GET_LOCK(?, 60)`, migrationLockName).Scan(&got); err != nil {
		return err
	}
	if got.Int64 != 1 {
		return errors.New("could not get the migration lock within 60s")
	}
	defer func() {
		if _, err := conn.ExecContext(context.Background(), `DO RELEASE_LOCK(?)`, migrationLockName); err != nil {
			slog.Warn("mariadb: the migration lock was not released; other kernels may wait for it", "feature", feature, "err", err)
		}
	}()

	db := dbOf(feature)
	if _, err := conn.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+db+".kernel_migrations ("+
		"name VARCHAR(255) NOT NULL PRIMARY KEY, checksum CHAR(64) NOT NULL, "+
		"applied_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP)"); err != nil {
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
		err = conn.QueryRowContext(ctx, "SELECT checksum FROM "+db+".kernel_migrations WHERE name = ?", e.Name()).Scan(&applied)
		switch {
		case err == nil && applied != checksum:
			return fmt.Errorf("migration %s/%s was changed after it was applied; add a new file instead", feature, e.Name())
		case err == nil:
			continue // already applied, unchanged
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}

		// The file's tables belong to the feature's database. DDL commits on its
		// own, so the file runs first and is recorded only once it succeeded.
		if _, err := conn.ExecContext(ctx, "USE "+db); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, string(data)); err != nil {
			return fmt.Errorf("migration %s/%s: %w", feature, e.Name(), err)
		}
		if _, err := conn.ExecContext(ctx, "INSERT INTO "+db+".kernel_migrations (name, checksum) VALUES (?, ?)",
			e.Name(), checksum); err != nil {
			return fmt.Errorf("migration %s/%s: record: %w", feature, e.Name(), err)
		}
	}
	return nil
}
