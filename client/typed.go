// client/typed.go

package client

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
	"github.com/gopcorn/kernel/sdk"
)

// enabledTTL is how long a "switched on" answer from the kernel is reused. A
// switch that is turned off takes effect for typed calls within this time.
const enabledTTL = time.Second

// typedRegistry holds the typed services of the features in one features
// process. A typed call is a plain Go call, so it can only reach a feature in
// the same process. Features in other processes use CallJSON.
type typedRegistry struct {
	providers map[reflect.Type]typedProvider
	edges     map[string]map[string]bool
	sealed    bool

	kernel kernelv1.KernelClient
	mu     sync.Mutex
	seen   map[string]enabledAt
}

type typedProvider struct {
	feature string
	impl    any
	guard   func(get func() any, gate sdk.Gate) any
}

type enabledAt struct {
	on bool
	at time.Time
}

func newTypedRegistry(kernel kernelv1.KernelClient) *typedRegistry {
	return &typedRegistry{providers: map[reflect.Type]typedProvider{}, edges: map[string]map[string]bool{},
		kernel: kernel, seen: map[string]enabledAt{}}
}

func (r *typedRegistry) used() bool { return len(r.providers) > 0 }

// ProvideTyped records a service under its interface type.
func (h *host) ProvideTyped(t reflect.Type, impl any, guard func(get func() any, gate sdk.Gate) any) {
	r := h.typed
	if prev, dup := r.providers[t]; dup {
		panic(fmt.Sprintf("provides %v, but feature %s already does", t, prev.feature))
	}
	r.providers[t] = typedProvider{feature: h.name, impl: impl, guard: guard}
}

// RequireTyped returns the guarded service of another feature in this process.
func (h *host) RequireTyped(t reflect.Type) any {
	r := h.typed
	if r.sealed {
		panic("Require must be called from Init, not after Start")
	}
	p, ok := r.providers[t]
	if !ok {
		panic(fmt.Sprintf("requires %v, but no feature in this process provides it (typed calls work only between features in the same process; use CallJSON across processes)", t))
	}
	if r.edges[h.name] == nil {
		r.edges[h.name] = map[string]bool{}
	}
	r.edges[h.name][p.feature] = true
	gate := func() error {
		on, err := r.enabled(context.Background(), p.feature)
		if err != nil {
			return sdk.Err(503, "unavailable", "the kernel is not reachable")
		}
		if !on {
			return sdk.Err(503, "feature_disabled", p.feature)
		}
		return nil
	}
	return p.guard(func() any { return p.impl }, gate)
}

// enabled asks the kernel whether a feature is on, and keeps a positive answer
// for enabledTTL.
func (r *typedRegistry) enabled(ctx context.Context, feature string) (bool, error) {
	r.mu.Lock()
	e, ok := r.seen[feature]
	r.mu.Unlock()
	if ok && e.on && time.Since(e.at) < enabledTTL {
		return true, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	reply, err := r.kernel.FeatureEnabled(ctx, &kernelv1.FeatureRef{Feature: feature})
	if err != nil {
		return false, err
	}
	r.mu.Lock()
	r.seen[feature] = enabledAt{on: reply.GetEnabled(), at: time.Now()}
	r.mu.Unlock()
	return reply.GetEnabled(), nil
}

// provideAll calls Provide on every feature that has one, before any Init, as
// the kernel does.
func provideAll(features []sdk.Feature, hosts map[string]*host) error {
	for _, f := range features {
		p, ok := f.(sdk.Provides)
		if !ok {
			continue
		}
		if err := safeCall(f.Name(), func() error { return p.Provide(hosts[f.Name()]) }); err != nil {
			return err
		}
	}
	return nil
}

func safeCall(name string, fn func() error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("feature %s: %v", name, p)
		}
	}()
	return fn()
}

// checkCycles refuses features that call each other's typed services in a circle.
func (r *typedRegistry) checkCycles() error {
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
			for i, n := range path {
				if n == name {
					return fmt.Errorf("features depend on each other in a circle: %s",
						strings.Join(append(append([]string{}, path[i:]...), name), " -> "))
				}
			}
		}
		state[name] = onPath
		path = append(path, name)
		for _, next := range sortedKeys(r.edges[name]) {
			if err := visit(next); err != nil {
				return err
			}
		}
		path = path[:len(path)-1]
		state[name] = done
		return nil
	}
	for _, name := range sortedKeys(r.edges) {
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
