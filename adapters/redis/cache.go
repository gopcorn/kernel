// adapters/redis/cache.go

// Package redis is the kernel's cache on Redis. Every key it writes is
// "<feature>:<space>:<key>", and every key it writes expires unless its
// space was declared Persistent.
package redis

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// Cache implements sdk.Cache. The kernel calls DeclareSpace for every space a
// feature declares, before any Set.
type Cache struct {
	rdb *goredis.Client

	mu     sync.RWMutex
	spaces map[string]time.Duration // "<feature>:<space>" -> TTL; 0 means persistent
}

func New(rdb *goredis.Client) *Cache {
	return &Cache{rdb: rdb, spaces: map[string]time.Duration{}}
}

// DeclareSpace records a space. The kernel has already checked the rules (a
// TTL unless Persistent), so ttl == 0 here always means Persistent.
func (c *Cache) DeclareSpace(space string, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.spaces[space] = ttl
}

// ttl looks a space up. An undeclared space is an error, so no key can be
// written outside the declared ones.
func (c *Cache) ttl(space string) (time.Duration, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	d, ok := c.spaces[space]
	if !ok {
		return 0, fmt.Errorf("key space %q was not declared", space)
	}
	return d, nil
}

func redisKey(space, key string) string { return space + ":" + key }

func (c *Cache) Get(ctx context.Context, space, key string) ([]byte, bool, error) {
	if _, err := c.ttl(space); err != nil {
		return nil, false, err
	}
	v, err := c.rdb.Get(ctx, redisKey(space, key)).Bytes()
	if errors.Is(err, goredis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return v, true, nil
}

// Set writes the value. Beware: in go-redis a TTL of 0 means "never expires".
// That is only reached for a space declared Persistent.
func (c *Cache) Set(ctx context.Context, space, key string, value []byte) error {
	ttl, err := c.ttl(space)
	if err != nil {
		return err
	}
	return c.rdb.Set(ctx, redisKey(space, key), value, ttl).Err()
}

func (c *Cache) Delete(ctx context.Context, space, key string) error {
	if _, err := c.ttl(space); err != nil {
		return err
	}
	return c.rdb.Del(ctx, redisKey(space, key)).Err()
}
