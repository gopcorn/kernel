// adapters/mariadb/storage.go

// Package mariadb is the SQL storage for the kernel on MariaDB or MySQL: one
// database per feature, migrations the feature ships, and one transaction per
// request. It is the second implementation of the same ports the Postgres
// adapter fills, and it passes the same contract tests.
//
// Differences from Postgres, on purpose and worth knowing:
//   - There is no per-feature database role. Features are separated by database
//     (every key-value call is qualified with the feature's own database), but
//     SQL a feature runs through sdk.SQL runs with the kernel's credentials.
//   - DDL in MariaDB/MySQL commits by itself, so a migration file that fails
//     halfway can leave part of its changes behind. Keep migration files small,
//     one change per file.
//   - There is no outbox yet. Use it with the in-memory bus or a broker.
package mariadb

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"regexp"

	"github.com/go-sql-driver/mysql"
	"github.com/gopcorn/kernel/sdk"
)

// Open connects to MariaDB or MySQL. maxConns caps the pool. Multi-statement
// mode is turned on because migration files hold several statements.
func Open(ctx context.Context, dsn string, maxConns int) (*sql.DB, error) {
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse database dsn: %w", err)
	}
	cfg.MultiStatements = true
	cfg.ParseTime = true
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(maxConns)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return db, nil
}

// Storage implements the kernel's Storage (and Transactor) interfaces.
type Storage struct {
	db  *sql.DB
	iso *isolation // set by IsolateSQL
}

// New wraps a pool. The pool must allow multiple statements per query (Open does).
func New(db *sql.DB) *Storage { return &Storage{db: db} }

// StoreFor returns the store one feature uses.
func (s *Storage) StoreFor(feature string) sdk.Store { return &Store{s: s, feature: feature} }

// names become SQL identifiers, so only a strict pattern is accepted.
var nameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)

func checkName(feature string) error {
	if !nameRE.MatchString(feature) {
		return fmt.Errorf("feature name %q must be lowercase letters, digits and _, and start with a letter", feature)
	}
	return nil
}

// dbOf is the database one feature owns. The name was checked by checkName, so
// quoting it with backticks is safe.
func dbOf(feature string) string { return "`kernel_" + feature + "`" }

// Prepare creates the feature's database, then applies its migrations.
func (s *Storage) Prepare(ctx context.Context, feature string, migrations fs.FS) error {
	if err := checkName(feature); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, "CREATE DATABASE IF NOT EXISTS "+dbOf(feature)+
		" CHARACTER SET utf8mb4 COLLATE utf8mb4_bin"); err != nil {
		return fmt.Errorf("create database: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+dbOf(feature)+".kv ("+
		"k VARCHAR(255) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL PRIMARY KEY, "+
		"v LONGBLOB NOT NULL)"); err != nil {
		return fmt.Errorf("create kv table: %w", err)
	}
	if s.iso != nil {
		if err := s.ensureUser(ctx, feature); err != nil {
			return err
		}
	}
	if migrations == nil {
		return nil
	}
	return s.migrate(ctx, feature, migrations)
}
