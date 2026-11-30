// adapters/postgres/storage.go

// Package postgres is the SQL storage for the kernel: one schema and one
// database role per feature, migrations the feature ships, one transaction per
// request, and an outbox for events.
package postgres

import (
	"context"
	"fmt"
	"io/fs"
	"regexp"

	"github.com/gopcorn/kernel/sdk"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Open connects to Postgres. maxConns caps the pool, so a burst of slow
// requests cannot use every connection the database has.
func Open(ctx context.Context, url string, maxConns int32) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	cfg.MaxConns = maxConns
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return pool, nil
}

// Storage implements the kernel's Storage (and Transactor) interfaces.
type Storage struct {
	pool *pgxpool.Pool
}

func New(pool *pgxpool.Pool) *Storage { return &Storage{pool: pool} }

// StoreFor returns the store one feature uses.
func (s *Storage) StoreFor(feature string) sdk.Store {
	return &Store{s: s, feature: feature}
}

// Prepare creates the feature's schema and role, then applies its migrations.
func (s *Storage) Prepare(ctx context.Context, feature string, migrations fs.FS) error {
	if err := checkName(feature); err != nil {
		return err
	}
	if err := s.ensureSchema(ctx, feature); err != nil {
		return fmt.Errorf("create schema: %w", err)
	}
	if migrations == nil {
		return nil
	}
	return s.migrate(ctx, feature, migrations)
}

// names become SQL identifiers, so only a strict pattern is accepted. They
// are also quoted with pgx.Identifier.Sanitize wherever they are used.
var nameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)

func checkName(feature string) error {
	if !nameRE.MatchString(feature) {
		return fmt.Errorf("feature name %q must be lowercase letters, digits and _, and start with a letter", feature)
	}
	return nil
}

func schemaOf(feature string) string { return pgx.Identifier{feature}.Sanitize() }
func roleOf(feature string) string   { return pgx.Identifier{"feature_" + feature}.Sanitize() }
