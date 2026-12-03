// adapters/sqlite/sqlite.go

// Package sqlite is the kernel's storage on SQLite, using a pure-Go driver (no
// cgo). Use it for tests, laptops and small edge deployments where running a
// database server is too much.
//
// Each feature gets its own database file, <dir>/<feature>.db, so features are
// separated the way schemas separate them in Postgres: a feature's SQL only
// sees its own tables. It passes the same contract tests as the other adapters.
//
// Differences worth knowing: there is no per-request transaction across
// features (each Store call, and each InTx, is its own transaction), and one
// kernel process should own the files.
package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/gopcorn/kernel/sdk"
	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// Storage implements the kernel's Storage interface.
type Storage struct {
	dir string // "" means in memory

	mu  sync.Mutex
	dbs map[string]*sql.DB
}

// New returns a storage that keeps one file per feature in dir. An empty dir
// keeps everything in memory (lost when the process ends).
func New(dir string) (*Storage, error) {
	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	return &Storage{dir: dir, dbs: map[string]*sql.DB{}}, nil
}

// Close closes every open database.
func (s *Storage) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var first error
	for name, db := range s.dbs {
		if err := db.Close(); err != nil && first == nil {
			first = err
		}
		delete(s.dbs, name)
	}
	return first
}

var nameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)

func checkName(feature string) error {
	if !nameRE.MatchString(feature) {
		return fmt.Errorf("feature name %q must be lowercase letters, digits and _, and start with a letter", feature)
	}
	return nil
}

// open returns the feature's database, opening it on first use.
func (s *Storage) open(feature string) (*sql.DB, error) {
	if err := checkName(feature); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if db := s.dbs[feature]; db != nil {
		return db, nil
	}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Set("_txlock", "immediate") // take the write lock when a transaction begins, so it cannot fail halfway with "busy"
	var dsn string
	if s.dir == "" {
		// a named shared in-memory database: every connection of this feature sees the same data
		q.Set("mode", "memory")
		q.Set("cache", "shared")
		dsn = "file:kernel_" + feature + "_" + fmt.Sprintf("%p", s) + "?" + q.Encode()
	} else {
		q.Add("_pragma", "journal_mode(WAL)")
		dsn = "file:" + filepath.Join(s.dir, feature+".db") + "?" + q.Encode()
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	if s.dir == "" {
		db.SetMaxIdleConns(1) // an in-memory database vanishes when its last connection closes
		db.SetConnMaxLifetime(0)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS kv (k TEXT PRIMARY KEY, v BLOB NOT NULL)`); err != nil {
		db.Close()
		return nil, err
	}
	s.dbs[feature] = db
	return db, nil
}

// StoreFor returns the store one feature uses.
func (s *Storage) StoreFor(feature string) sdk.Store {
	return &Store{s: s, feature: feature}
}

// Prepare opens the feature's database and applies its migrations.
func (s *Storage) Prepare(ctx context.Context, feature string, migrations fs.FS) error {
	db, err := s.open(feature)
	if err != nil {
		return err
	}
	if migrations == nil {
		return nil
	}
	return migrate(ctx, db, feature, migrations)
}

// migrate applies each NNNN_name.sql once, in name order, refusing a file that
// changed after it was applied. SQLite DDL is transactional, so a file that
// fails halfway leaves nothing behind.
func migrate(ctx context.Context, db *sql.DB, feature string, fsys fs.FS) error {
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS kernel_migrations (
		name TEXT PRIMARY KEY, checksum TEXT NOT NULL, applied_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`); err != nil {
		return err
	}
	entries, err := fs.ReadDir(fsys, ".")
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
		err = db.QueryRowContext(ctx, `SELECT checksum FROM kernel_migrations WHERE name = ?`, e.Name()).Scan(&applied)
		switch {
		case err == nil && applied != checksum:
			return fmt.Errorf("migration %s/%s was changed after it was applied; add a new file instead", feature, e.Name())
		case err == nil:
			continue
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		if err := applyOne(ctx, db, e.Name(), string(data), checksum); err != nil {
			return fmt.Errorf("migration %s/%s: %w", feature, e.Name(), err)
		}
	}
	return nil
}

func applyOne(ctx context.Context, db *sql.DB, name, script, checksum string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, script); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO kernel_migrations (name, checksum) VALUES (?, ?)`, name, checksum); err != nil {
		return err
	}
	return tx.Commit()
}
