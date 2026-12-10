// sdk/feature.go: the two interfaces that a feature must meet.
package sdk

import (
	"context"
	"log/slog"
)

// Feature is what you write. The kernel calls Init once at startup.
type Feature interface {
	Name() string
	Init(h Host) error
}

// Host is everything a feature is allowed to use.
// If it is not on this list, that feature cannot touch it.
//
// A feature calls Host and never implements it. The kernel and sdktest.Host
// implement it, and a later minor version may add methods, so a type of your
// own that implements Host can stop compiling.
type Host interface {
	// Handle declares an operation. Call it once per operation, from Init.
	Handle(op Op)
	// Call runs an operation of another feature through the kernel.
	Call(ctx context.Context, feature, op, key string, body []byte) (Response, error)
	Store() Store
	Cache() Cache
	Bus() Bus
	// the kernel will return a slog.Logger that already prints the feature name.
	Log() *slog.Logger

	// Schema hands the kernel the feature's SQL migrations. Call it from Init.
	Schema(s Schema)
	// Keys declares the cache key spaces the feature uses. Call it from Init.
	Keys(spaces ...KeySpace)
	// Key returns a handle on one declared space. It panics if the space was
	// not declared, which Init turns into a startup error.
	Key(space string) KeyHandle
}

// Versioned is an optional interface a Feature can implement to report its
// version. The kernel shows it in the admin API and the catalog.
type Versioned interface {
	Version() string
}
