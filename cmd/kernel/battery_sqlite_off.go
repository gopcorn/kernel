// cmd/kernel/battery_sqlite_off.go

//go:build without_sqlite

package main

import (
	"context"
	"log/slog"

	"github.com/gopcorn/kernel/kernel"
)

func openSQLite(_ context.Context, _ *slog.Logger, _, _ string, _ *[]kernel.Option) error {
	return errWithout("sqlite", "SQLITE_DIR")
}
