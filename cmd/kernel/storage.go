// cmd/kernel/storage.go

package main

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os"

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
		return openSQLite(ctx, log, os.Getenv("SQLITE_DIR"), flagsFile, opts)
	case os.Getenv("MONGODB_URI") != "":
		return openMongoDB(ctx, log, os.Getenv("MONGODB_URI"), flagsFile, opts)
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
