// kernel/storage.go

package kernel

import (
	"context"
	"fmt"
	"io/fs"
	"sync"

	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/memory"
)

// Storage is where feature data lives. The kernel talks only to this
// interface; the Postgres adapter (adapters/postgres) is one implementation
// and the in-memory store is another.
type Storage interface {
	// StoreFor returns the store one feature uses. A SQL storage returns a
	// store limited to that feature's own schema.
	StoreFor(feature string) sdk.Store
	// Prepare makes a feature's schema ready: create it, then apply the
	// feature's migrations. migrations is nil when the feature has none.
	Prepare(ctx context.Context, feature string, migrations fs.FS) error
}

// memoryStorage is the default: one in-memory store per feature (so two
// features can use the same key without meeting), and nothing to prepare.
type memoryStorage struct {
	mu     sync.Mutex
	stores map[string]*memory.Store
}

func (m *memoryStorage) StoreFor(feature string) sdk.Store {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stores == nil {
		m.stores = map[string]*memory.Store{}
	}
	if m.stores[feature] == nil {
		m.stores[feature] = memory.NewStore()
	}
	return m.stores[feature]
}

// Prepare refuses a feature with SQL migrations: the in-memory storage has no
// SQL, so the feature would fail on its first query. Stopping at startup names
// the feature and the fix.
func (*memoryStorage) Prepare(_ context.Context, feature string, migrations fs.FS) error {
	if migrations != nil {
		return fmt.Errorf("feature %s declares SQL migrations, but the storage is in memory and has no SQL: use Postgres, MariaDB or SQLite", feature)
	}
	return nil
}

// WithStorage replaces the default in-memory storage.
func WithStorage(s Storage) Option { return func(k *Kernel) { k.storage = s } }

// WithBus replaces the default in-memory bus. A bus that also has a Durable()
// method stores events and redelivers them.
func WithBus(b sdk.Bus) Option { return func(k *Kernel) { k.bus = b } }

// WithCache replaces the default in-memory cache.
func WithCache(c sdk.Cache) Option { return func(k *Kernel) { k.cache = c } }

// Schema records the feature's migrations. The kernel applies them in Start.
func (h *scopedHost) Schema(s sdk.Schema) { h.e.migrations = s.Migrations }

// prepareStorage runs Prepare for every loaded feature, in name order. It runs
// for switched-off features too: switching one on later must never find a
// missing table.
func (k *Kernel) prepareStorage(ctx context.Context) error {
	all := k.entries()
	for _, name := range sortedKeys(all) {
		if err := k.storage.Prepare(ctx, name, all[name].migrations); err != nil {
			return fmt.Errorf("feature %s: prepare storage: %w", name, err)
		}
	}
	return nil
}
