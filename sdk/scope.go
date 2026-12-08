// sdk/scope.go: named permissions a caller holds and an operation requires.
package sdk

import (
	"fmt"
	"slices"
	"strings"
)

// ScopeSet is the set of scopes a caller holds, such as "payments:refund".
//
// It is stored as the names, sorted, without repeats, joined by single
// spaces: the same shape as an OAuth "scope" claim. Keeping it a string means
// a Caller that holds scopes can still be compared with ==. Build one with
// Scopes or ParseScopes rather than converting a string yourself, so the
// names are checked and the order is fixed.
type ScopeSet string

// maxScopeLen is the longest scope name accepted.
const maxScopeLen = 128

// ValidScope reports whether name may be used as a scope: 1 to 128
// characters, each a letter, a digit or one of _ . : - /. The convention is
// "feature:action", for example "payments:refund".
func ValidScope(name string) bool {
	if name == "" || len(name) > maxScopeLen {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '_', c == '.', c == ':', c == '-', c == '/':
		default:
			return false
		}
	}
	return true
}

// Scopes builds a ScopeSet from names. Names that are not valid scopes are
// left out, so a stray value from a token can never match a requirement.
func Scopes(names ...string) ScopeSet {
	kept := make([]string, 0, len(names))
	for _, n := range names {
		if ValidScope(n) {
			kept = append(kept, n)
		}
	}
	slices.Sort(kept)
	return ScopeSet(strings.Join(slices.Compact(kept), " "))
}

// ParseScopes builds a ScopeSet from a space-separated list, the form of an
// OAuth "scope" claim. Invalid names are left out, as in Scopes.
func ParseScopes(s string) ScopeSet {
	return Scopes(strings.Fields(s)...)
}

// Has reports whether the set holds name. It does not allocate.
func (s ScopeSet) Has(name string) bool {
	if name == "" {
		return false
	}
	rest := string(s)
	for rest != "" {
		var cur string
		cur, rest, _ = strings.Cut(rest, " ")
		if cur == name {
			return true
		}
	}
	return false
}

// Missing returns the first of names that the set does not hold, and false
// when it holds them all. An empty list is always satisfied.
func (s ScopeSet) Missing(names []string) (string, bool) {
	for _, n := range names {
		if !s.Has(n) {
			return n, true
		}
	}
	return "", false
}

// HasAll reports whether the set holds every one of names.
func (s ScopeSet) HasAll(names []string) bool {
	_, missing := s.Missing(names)
	return !missing
}

// List returns the names in the set, sorted. It is nil for an empty set.
func (s ScopeSet) List() []string {
	if s == "" {
		return nil
	}
	return strings.Fields(string(s))
}

// String returns the space-separated names.
func (s ScopeSet) String() string { return string(s) }

// ValidateRequires checks an operation's Requires: every name must be a valid
// scope, and Requires is allowed only with Access User or Admin. A Public
// operation is for anyone, signed in or not, and an Internal one is called
// only by features, which hold no scopes, so a requirement on either is a
// mistake. Hosts call this from Handle so the mistake stops startup.
func (o Op) ValidateRequires() error {
	if len(o.Requires) == 0 {
		return nil
	}
	if o.Access != User && o.Access != Admin {
		return fmt.Errorf("operation %s: Requires needs Access User or Admin, not %s", o.Name, o.Access)
	}
	for _, n := range o.Requires {
		if !ValidScope(n) {
			return fmt.Errorf("operation %s: %q is not a valid scope (letters, digits and _ . : - / only, at most 128)", o.Name, n)
		}
	}
	return nil
}

// NormalizedRequires returns a sorted copy of Requires without repeats, or
// nil when there are none. Hosts keep this copy, so a feature that changes
// its slice after Handle cannot change what the kernel checks.
func (o Op) NormalizedRequires() []string {
	if len(o.Requires) == 0 {
		return nil
	}
	out := slices.Clone(o.Requires)
	slices.Sort(out)
	return slices.Compact(out)
}
