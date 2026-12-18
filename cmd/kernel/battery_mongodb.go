// cmd/kernel/battery_mongodb.go

//go:build !without_mongodb

package main

import (
	"context"
	"log/slog"

	"github.com/gopcorn/kernel/adapters/mongodb"
	"github.com/gopcorn/kernel/kernel"
)

func openMongoDB(ctx context.Context, log *slog.Logger, uri, flagsFile string, opts *[]kernel.Option) error {
	client, err := mongodb.Open(ctx, uri)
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
	return nil
}
