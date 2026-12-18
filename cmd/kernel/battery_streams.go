// cmd/kernel/battery_streams.go

//go:build !without_streams

package main

import (
	"log/slog"

	"github.com/gopcorn/kernel/adapters/broker"
	"github.com/gopcorn/kernel/adapters/redis"
	"github.com/gopcorn/kernel/adapters/streams"
)

func openStreams(url string, log *slog.Logger) (broker.Broker, error) {
	rdb, err := redis.Open(url)
	if err != nil {
		return nil, err
	}
	return streams.New(rdb, log), nil
}
