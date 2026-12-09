// kernel/replace.go

package kernel

import (
	"context"
	"fmt"

	"github.com/gopcorn/kernel/sdk"
)

// Describer is an optional method of a feature. Its answer is kept with the
// feature and shown by the admin API, for example {"process": "host:1234"}.
type Describer interface {
	Meta() map[string]string
}

func metaOf(f sdk.Feature) map[string]string {
	if d, ok := f.(Describer); ok {
		return d.Meta()
	}
	return nil
}

// Replace loads a feature after Start, in place of the feature of the same name,
// or as a new feature. It is how a features process joins a kernel that already
// runs: a new version of the process says hello, and the kernel swaps its
// features in one step each.
//
// Calls that are already running finish on the old generation. New calls use
// the new one. The switch of the feature, its rollout and its circuit stay as
// they were. If Init fails, nothing changes.
//
// A feature that provides typed services cannot be replaced, because other
// features hold its service.
func (k *Kernel) Replace(f sdk.Feature) error {
	name := f.Name()
	if !k.sealed {
		return fmt.Errorf("feature %s: Replace works after Start; use Use before it", name)
	}
	if _, ok := f.(sdk.Provides); ok {
		return fmt.Errorf("feature %s: a feature that provides typed services cannot be replaced while the kernel runs", name)
	}
	k.replaceMu.Lock()
	defer k.replaceMu.Unlock()
	if k.providesTyped(name) {
		return fmt.Errorf("feature %s: it provides typed services, so it cannot be replaced while the kernel runs", name)
	}

	old := k.feature(name)
	e := &entry{ops: map[string]sdk.Op{}, spaces: map[string]sdk.KeySpace{}, guarded: map[string]guardedOp{}, generation: 1, meta: metaOf(f)}
	if v, ok := f.(sdk.Versioned); ok {
		e.version = v.Version()
	}
	if old != nil {
		e.generation = old.generation + 1
	}
	h := newScopedHost(k, name, e)
	b := h.bus.(*scopedBus)
	b.staged = map[string][]sdk.EventHandler{}
	if err := guarded(name, "init", func() error { return f.Init(h) }); err != nil {
		return err
	}
	if err := k.storage.Prepare(context.Background(), name, e.migrations); err != nil {
		return fmt.Errorf("feature %s: prepare storage: %w", name, err)
	}
	k.featMu.Lock()
	k.features[name] = e
	k.featMu.Unlock()
	staged := b.staged
	b.staged = nil
	k.setHandlers(name, staged)
	k.log.Info("feature loaded", "feature", name, "generation", e.generation, "ops", len(e.ops))
	return nil
}

func (k *Kernel) providesTyped(name string) bool {
	for _, p := range k.providers {
		if p.feature == name {
			return true
		}
	}
	return false
}
