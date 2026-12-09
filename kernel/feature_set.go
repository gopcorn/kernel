// kernel/feature_set.go

package kernel

import "sort"

// feature returns the entry of a feature, or nil. Replace can swap an entry
// while the kernel runs, so a reader must not keep the map.
func (k *Kernel) feature(name string) *entry {
	k.featMu.RLock()
	defer k.featMu.RUnlock()
	return k.features[name]
}

// featureNames returns the names of all features, in order.
func (k *Kernel) featureNames() []string {
	k.featMu.RLock()
	defer k.featMu.RUnlock()
	names := make([]string, 0, len(k.features))
	for n := range k.features {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// entries returns a copy of the map of entries.
func (k *Kernel) entries() map[string]*entry {
	k.featMu.RLock()
	defer k.featMu.RUnlock()
	out := make(map[string]*entry, len(k.features))
	for n, e := range k.features {
		out[n] = e
	}
	return out
}

// FeatureNames returns the names of the loaded features, in order.
func (k *Kernel) FeatureNames() []string { return k.featureNames() }
