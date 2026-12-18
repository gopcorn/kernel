// cmd/kernel/battery_mongodb_off.go

//go:build without_mongodb

package main

import (
	"context"
	"log/slog"

	"github.com/gopcorn/kernel/kernel"
)

func openMongoDB(_ context.Context, _ *slog.Logger, _, _ string, _ *[]kernel.Option) error {
	return errWithout("mongodb", "MONGODB_URI")
}
