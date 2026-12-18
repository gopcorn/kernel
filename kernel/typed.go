// kernel/typed.go

package kernel

import (
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/gopcorn/kernel/sdk"
)

// provider is one typed service and the feature that offers it.
type provider struct {
	feature string
	impl    any
	guard   func(get func() any, gate sdk.Gate) any
}

// ProvideTyped records a service under its interface type. It panics on a
// mistake; load turns the panic into an error that stops startup.
func (h *scopedHost) ProvideTyped(t reflect.Type, impl any, guard func(get func() any, gate sdk.Gate) any) {
	if prev, dup := h.k.providers[t]; dup {
		panic(fmt.Sprintf("provides %v, but feature %s already does", t, prev.feature))
	}
	h.k.providers[t] = provider{feature: h.name, impl: impl, guard: guard}
}

// RequireTyped finds the provider of t, records the dependency, and returns
// the provider's guarded wrapper.
func (h *scopedHost) RequireTyped(t reflect.Type) any {
	if h.k.sealed {
		panic("Require must be called from Init, not after Start")
	}
	p, ok := h.k.providers[t]
	if !ok {
		panic(fmt.Sprintf("requires %v, but no feature provides it", t))
	}
	if h.k.edges[h.name] == nil {
		h.k.edges[h.name] = map[string]bool{}
	}
	h.k.edges[h.name][p.feature] = true

	gate := func() error {
		if !h.k.enabled(p.feature) {
			return sdk.Err(503, "feature_disabled", p.feature)
		}
		return nil
	}
	return p.guard(func() any { return p.impl }, gate)
}

// forget removes everything a feature added, after a failed load.
func (k *Kernel) forget(name string) {
	k.featMu.Lock()
	delete(k.features, name)
	k.featMu.Unlock()
	delete(k.edges, name)
	k.forgetWorkflows(name)
	for t, p := range k.providers {
		if p.feature == name {
			delete(k.providers, t)
		}
	}
}

// checkCycles walks the dependency graph depth first. Meeting a feature that
// is already on the current path means a cycle.
func (k *Kernel) checkCycles() error {
	const (
		unseen = iota
		onPath
		done
	)
	state := map[string]int{}
	var path []string

	var visit func(name string) error
	visit = func(name string) error {
		switch state[name] {
		case done:
			return nil
		case onPath:
			// path holds the whole walk; cut it where the cycle starts.
			for i, n := range path {
				if n == name {
					return fmt.Errorf("features depend on each other in a circle: %s",
						strings.Join(append(append([]string{}, path[i:]...), name), " -> "))
				}
			}
		}
		state[name] = onPath
		path = append(path, name)
		for _, next := range sortedKeys(k.edges[name]) {
			if err := visit(next); err != nil {
				return err
			}
		}
		path = path[:len(path)-1]
		state[name] = done
		return nil
	}

	for _, name := range sortedKeys(k.edges) {
		if err := visit(name); err != nil {
			return err
		}
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
