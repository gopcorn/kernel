// cmd/kernel/battery_sqlite.go

//go:build !without_sqlite

package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/gopcorn/kernel/adapters/sqlite"
	"github.com/gopcorn/kernel/kernel"
)

func openSQLite(ctx context.Context, log *slog.Logger, dir, flagsFile string, opts *[]kernel.Option) error {
	s, err := sqlite.New(dir)
	if err != nil {
		return fmt.Errorf("sqlite: %w", err)
	}
	*opts = append(*opts, kernel.WithStorage(s))
	if err := keepFlagsIn(ctx, flagsFile, s, kernelFeature, opts); err != nil {
		return err
	}
	log.Warn("SQLite has no durable outbox: events use the in-memory bus unless a broker is set")
	return nil
}
