// cmd/kernel/storage.go

package main

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os"

	"github.com/gopcorn/kernel/adapters/mongodb"
	"github.com/gopcorn/kernel/adapters/sqlite"
	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
)

// kernelFeature is the store the kernel itself uses for its own data (flags).
const kernelFeature = "kernel_system"

// setupOtherStorage handles SQLITE_DIR and MONGODB_URI. (Postgres and MariaDB
// are set up in main because they bring an outbox or their own flag stores.)
// Feature flags are kept in the same storage, unless KERNEL_FLAGS_FILE says otherwise.
func setupOtherStorage(ctx context.Context, log *slog.Logger, flagsFile string, opts *[]kernel.Option) error {
	switch {
	case os.Getenv("SQLITE_DIR") != "":
		s, err := sqlite.New(os.Getenv("SQLITE_DIR"))
		if err != nil {
			return fmt.Errorf("sqlite: %w", err)
		}
		*opts = append(*opts, kernel.WithStorage(s))
		if err := keepFlagsIn(ctx, flagsFile, s, kernelFeature, opts); err != nil {
			return err
		}
		log.Warn("SQLite has no durable outbox: events use the in-memory bus unless a broker is set")
	case os.Getenv("MONGODB_URI") != "":
		client, err := mongodb.Open(ctx, os.Getenv("MONGODB_URI"))
		if err != nil {
			return err
		}
		s := mongodb.New(client)
		*opts = append(*opts, kernel.WithStorage(s),
			kernel.WithReadinessCheck("mongodb", func(ctx context.Context) error { return client.Ping(ctx, nil) }))
		if err := keepFlagsIn(ctx, flagsFile, s, kernelFeature, opts); err != nil {
			return err
		}
		log.Warn("MongoDB has no durable outbox: events use the in-memory bus unless a broker is set")
	}
	return nil
}

// storageWithStores is what both adapters offer.
type storageWithStores interface {
	StoreFor(feature string) sdk.Store
	Prepare(ctx context.Context, feature string, migrations fs.FS) error
}

// keepFlagsIn stores feature flags in the kernel's own store of the storage.
func keepFlagsIn(ctx context.Context, flagsFile string, s storageWithStores, feature string, opts *[]kernel.Option) error {
	if flagsFile != "" {
		return nil // the file wins
	}
	if err := s.Prepare(ctx, feature, nil); err != nil {
		return fmt.Errorf("flags: %w", err)
	}
	*opts = append(*opts, kernel.WithFlagStore(kernel.NewStoreFlags(s.StoreFor(feature))))
	return nil
}
