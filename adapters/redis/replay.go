// adapters/redis/replay.go

package redis

import (
	"context"
	"errors"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// The states of kernel.ReplayStore, as plain numbers: this package does not
// import the kernel.
const (
	replayReserved = 0
	replayInFlight = 1
	replayDone     = 2
)

// ReplayStore keeps the records that make a signed callback URL work once in
// Redis (or Valkey), so that several kernels share them. It satisfies
// kernel.ReplayStore. A reservation is one key set with NX, so two kernels
// cannot both reserve the same callback.
type ReplayStore struct {
	rdb    *goredis.Client
	prefix string
}

// NewReplayStore makes a store that keeps its keys under "kernel:cb:".
func NewReplayStore(rdb *goredis.Client) *ReplayStore {
	return &ReplayStore{rdb: rdb, prefix: "kernel:cb:"}
}

const (
	markReserved = "r"
	markDone     = "d"
)

// Begin reserves the callback for lease, or says why it cannot.
func (s *ReplayStore) Begin(ctx context.Context, key string, lease time.Duration, _ time.Time) (int, error) {
	k := s.prefix + key
	for attempt := 0; attempt < 2; attempt++ {
		ok, err := s.rdb.SetNX(ctx, k, markReserved, lease).Result()
		if err != nil {
			return 0, err
		}
		if ok {
			return replayReserved, nil
		}
		v, err := s.rdb.Get(ctx, k).Result()
		if errors.Is(err, goredis.Nil) { // it ended between the two calls: try again
			continue
		}
		if err != nil {
			return 0, err
		}
		if v == markDone {
			return replayDone, nil
		}
		return replayInFlight, nil
	}
	return replayInFlight, nil
}

// Finish keeps the callback as handled until a minute after the URL expires, or
// frees it.
func (s *ReplayStore) Finish(ctx context.Context, key string, expires time.Time, handled bool) error {
	k := s.prefix + key
	if !handled {
		return s.rdb.Del(ctx, k).Err()
	}
	ttl := time.Until(expires) + time.Minute
	if ttl < time.Second {
		ttl = time.Second
	}
	return s.rdb.Set(ctx, k, markDone, ttl).Err()
}
