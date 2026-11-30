// kernel/keys.go

package kernel

import (
	"context"
	"fmt"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// spaceDeclarer is implemented by a cache that needs to know each key space
// and its TTL (memory.Cache and the Redis adapter both do). A zero ttl means
// the space is persistent.
type spaceDeclarer interface {
	DeclareSpace(space string, ttl time.Duration)
}

// Keys declares the feature's key spaces. A mistake panics; load turns the
// panic into an error that stops startup.
func (h *scopedHost) Keys(spaces ...sdk.KeySpace) {
	for _, s := range spaces {
		if err := s.Validate(); err != nil {
			panic(err.Error())
		}
		if _, dup := h.e.spaces[s.Name]; dup {
			panic(fmt.Sprintf("key space %q declared twice", s.Name))
		}
		h.e.spaces[s.Name] = s
		if d, ok := h.k.cache.(spaceDeclarer); ok {
			d.DeclareSpace(h.name+":"+s.Name, s.TTL)
		}
	}
}

// Key returns a handle bound to one declared space of this feature.
func (h *scopedHost) Key(space string) sdk.KeyHandle {
	if _, ok := h.e.spaces[space]; !ok {
		panic(fmt.Sprintf("key space %q was not declared; call h.Keys first", space))
	}
	return keyHandle{cache: h.k.cache, space: h.name + ":" + space}
}

// keyHandle prefixes every key with "<feature>:<space>". The feature cannot
// choose the prefix, so it cannot reach another feature's keys.
type keyHandle struct {
	cache sdk.Cache
	space string
}

func (k keyHandle) Get(ctx context.Context, key string) ([]byte, bool, error) {
	return k.cache.Get(ctx, k.space, key)
}
func (k keyHandle) Set(ctx context.Context, key string, v []byte) error {
	return k.cache.Set(ctx, k.space, key, v)
}
func (k keyHandle) Delete(ctx context.Context, key string) error {
	return k.cache.Delete(ctx, k.space, key)
}
