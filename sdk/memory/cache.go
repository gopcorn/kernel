// sdk/memory/cache.go

package memory

import (
	"context"
	"sync"
	"time"
)

// Cache is an in-memory sdk.Cache whose entries can expire.
type Cache struct {
	mu    sync.Mutex
	now   func() time.Time
	ttl   map[string]time.Duration // per space; a space with no entry never expires
	items map[string]item
}

type item struct {
	value   []byte
	expires time.Time // zero means never
}

// NewCache takes the clock as an argument so a test can move time forward.
func NewCache(now func() time.Time) *Cache {
	return &Cache{now: now, ttl: map[string]time.Duration{}, items: map[string]item{}}
}

// SetTTL makes every value written to space expire after d.
func (c *Cache) SetTTL(space string, d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ttl[space] = d
}

// DeclareSpace is how the kernel tells a cache about a key space. A zero ttl
// means the space is persistent.
func (c *Cache) DeclareSpace(space string, ttl time.Duration) { c.SetTTL(space, ttl) }

func cacheKey(space, key string) string { return space + "\x00" + key }

func (c *Cache) Get(_ context.Context, space, key string) ([]byte, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := cacheKey(space, key)
	it, ok := c.items[k]
	if !ok {
		return nil, false, nil
	}
	if !it.expires.IsZero() && !c.now().Before(it.expires) {
		delete(c.items, k)
		return nil, false, nil
	}
	return clone(it.value), true, nil
}

func (c *Cache) Set(_ context.Context, space, key string, value []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	it := item{value: clone(value)}
	if d := c.ttl[space]; d > 0 {
		it.expires = c.now().Add(d)
	}
	c.items[cacheKey(space, key)] = it
	return nil
}

func (c *Cache) Delete(_ context.Context, space, key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.items, cacheKey(space, key))
	return nil
}
