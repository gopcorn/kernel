// kernel/replay.go

package kernel

import (
	"context"
	"errors"
	"sync"
	"time"
)

// The states that ReplayStore.Begin reports. They are plain numbers so that an
// adapter in another module can return them without importing this package.
const (
	ReplayReserved = 0 // the caller may handle the callback; it must call Finish
	ReplayInFlight = 1 // another request is handling this callback now
	ReplayDone     = 2 // this callback was handled before
)

// ReplayStore makes a signed callback URL work once. Begin reserves the ID for
// the time of one request; Finish ends the reservation. After Finish with
// handled true, Begin reports ReplayDone until the URL expires. After Finish
// with handled false, the ID is free again, so the sender's retry is handled.
// A reservation that is never finished ends by itself after lease, so a crash
// does not block an ID for ever.
//
// The default store is in the memory of one kernel. With several kernels, share
// the records with a store such as the Redis one in the adapters
// (WithReplayStore); then a callback is handled at most once across all of them.
type ReplayStore interface {
	Begin(ctx context.Context, key string, lease time.Duration, expires time.Time) (state int, err error)
	Finish(ctx context.Context, key string, expires time.Time, handled bool) error
}

// WithReplayStore replaces the in-memory store that makes signed callback URLs
// work once.
func WithReplayStore(s ReplayStore) Option { return func(k *Kernel) { k.replay = s } }

// maxReplayEntries bounds the memory of the default store. Only a URL with a
// valid signature makes an entry, so the bound is reached only by the operator's
// own volume. At the bound, new callbacks are refused with 503 until entries expire.
const maxReplayEntries = 1_000_000

type memoryReplay struct {
	now func() time.Time

	mu        sync.Mutex
	entries   map[string]replayEntry
	lastSweep time.Time
}

type replayEntry struct {
	done  bool
	until time.Time
}

func newMemoryReplay(now func() time.Time) *memoryReplay {
	return &memoryReplay{now: now, entries: map[string]replayEntry{}}
}

func (m *memoryReplay) Begin(_ context.Context, key string, lease time.Duration, _ time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.sweep(now)
	if e, ok := m.entries[key]; ok && now.Before(e.until) {
		if e.done {
			return ReplayDone, nil
		}
		return ReplayInFlight, nil
	}
	if len(m.entries) >= maxReplayEntries {
		return 0, errors.New("replay store is full")
	}
	m.entries[key] = replayEntry{until: now.Add(lease)}
	return ReplayReserved, nil
}

func (m *memoryReplay) Finish(_ context.Context, key string, expires time.Time, handled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !handled {
		delete(m.entries, key)
		return nil
	}
	// A minute past the expiry: the URL is refused as expired by then anyway.
	m.entries[key] = replayEntry{done: true, until: expires.Add(time.Minute)}
	return nil
}

// sweep forgets finished entries and ended leases, at most once a minute.
func (m *memoryReplay) sweep(now time.Time) {
	if now.Sub(m.lastSweep) < time.Minute {
		return
	}
	m.lastSweep = now
	for k, e := range m.entries {
		if !now.Before(e.until) {
			delete(m.entries, k)
		}
	}
}
