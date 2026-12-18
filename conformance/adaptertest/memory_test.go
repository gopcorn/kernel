// conformance/adaptertest/memory_test.go

package adaptertest

import (
	"sync"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/memory"
)

// The in-memory implementations are the reference: they must pass first.

func TestMemoryStore(t *testing.T) {
	var mu sync.Mutex
	shared := map[string]*memory.Store{}
	Store(t, func(t *testing.T, feature string) sdk.Store {
		mu.Lock()
		defer mu.Unlock()
		if shared[feature] == nil {
			shared[feature] = memory.NewStore()
		}
		return shared[feature]
	})
}

func TestMemoryCache(t *testing.T) {
	Cache(t, func(t *testing.T) (sdk.Cache, func(time.Duration)) {
		now := time.Unix(1_800_000_000, 0)
		c := memory.NewCache(func() time.Time { return now })
		return c, func(d time.Duration) { now = now.Add(d) }
	})
}

func TestMemoryBus(t *testing.T) {
	Bus(t, func(t *testing.T) (sdk.Bus, func()) { return memory.NewBus(), func() {} })
}

func TestMemoryLocker(t *testing.T) {
	Locker(t, func(t *testing.T) (sdk.Locker, sdk.Locker) {
		l := memory.NewLocker()
		return l, l
	})
}
