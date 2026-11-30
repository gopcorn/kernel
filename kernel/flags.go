// kernel/flags.go

package kernel

import (
	"context"
	"sync"
)

// FlagStore saves which features are switched on. Swap it for Postgres or
// Redis later without changing anything else.
type FlagStore interface {
	// Load returns every saved flag: feature name -> enabled.
	Load(ctx context.Context) (map[string]bool, error)
	// Save records one flag.
	Save(ctx context.Context, feature string, enabled bool) error
}

// MemoryFlags is a FlagStore that forgets everything when the program stops.
type MemoryFlags struct {
	mu    sync.Mutex
	flags map[string]bool
}

func NewMemoryFlags() *MemoryFlags { return &MemoryFlags{flags: map[string]bool{}} }

func (m *MemoryFlags) Load(context.Context) (map[string]bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]bool, len(m.flags))
	for k, v := range m.flags {
		out[k] = v
	}
	return out, nil
}

func (m *MemoryFlags) Save(_ context.Context, feature string, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.flags[feature] = enabled
	return nil
}

// LoadFlags reads every saved flag into the kernel. Start calls it once.
func (k *Kernel) LoadFlags(ctx context.Context) error {
	saved, err := k.flags.Load(ctx)
	if err != nil {
		return err
	}
	k.flagMu.Lock()
	defer k.flagMu.Unlock()
	for name, on := range saved {
		k.flagState[name] = on
	}
	return nil
}

// flagEnabled is the lookup Dispatch uses. A feature nobody has switched is on.
func (k *Kernel) flagEnabled(feature string) bool {
	k.flagMu.RLock()
	defer k.flagMu.RUnlock()
	on, known := k.flagState[feature]
	return !known || on
}

// setEnabled changes the in-memory flag. Callers save it first.
func (k *Kernel) setEnabled(feature string, on bool) {
	k.flagMu.Lock()
	defer k.flagMu.Unlock()
	k.flagState[feature] = on
}
