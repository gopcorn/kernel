// adapters/redis/cache_test.go

package redis

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"
)

func newCache(t *testing.T) (*Cache, *miniredis.Miniredis, *goredis.Client) {
	t.Helper()
	mr := miniredis.RunT(t) // a tiny Redis in this process, stopped when the test ends
	rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { rdb.Close() })
	c := New(rdb)
	c.DeclareSpace("deposit:pending", 15*time.Minute)
	c.DeclareSpace("deposit:rate", time.Minute)
	c.DeclareSpace("wallet:pending", time.Minute)
	c.DeclareSpace("deposit:forever", 0) // persistent
	return c, mr, rdb
}

func TestSetUsesThePrefixAndTheTTL(t *testing.T) {
	c, mr, _ := newCache(t)
	ctx := context.Background()
	if err := c.Set(ctx, "deposit:pending", "42", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if !mr.Exists("deposit:pending:42") {
		t.Fatal("key deposit:pending:42 not found")
	}
	if got := mr.TTL("deposit:pending:42"); got != 15*time.Minute {
		t.Fatalf("TTL = %v, want 15m", got)
	}
}

func TestUndeclaredSpaceWritesNothing(t *testing.T) {
	c, mr, _ := newCache(t)
	if err := c.Set(context.Background(), "deposit:nope", "1", []byte("x")); err == nil {
		t.Fatal("want an error")
	}
	if len(mr.Keys()) != 0 {
		t.Fatalf("keys = %v, want none", mr.Keys())
	}
}

func TestValueExpires(t *testing.T) {
	c, mr, _ := newCache(t)
	ctx := context.Background()
	_ = c.Set(ctx, "deposit:rate", "u1", []byte("1"))
	mr.FastForward(2 * time.Minute)
	if _, ok, err := c.Get(ctx, "deposit:rate", "u1"); err != nil || ok {
		t.Fatalf("Get after expiry: ok=%v err=%v", ok, err)
	}
}

func TestPersistentSpaceHasNoTTL(t *testing.T) {
	c, mr, _ := newCache(t)
	_ = c.Set(context.Background(), "deposit:forever", "k", []byte("x"))
	if got := mr.TTL("deposit:forever:k"); got != 0 {
		t.Fatalf("TTL = %v, want none", got)
	}
}

func TestDeleteFeatureRemovesOnlyThatFeature(t *testing.T) {
	c, mr, rdb := newCache(t)
	ctx := context.Background()
	_ = c.Set(ctx, "deposit:pending", "1", []byte("x"))
	_ = c.Set(ctx, "deposit:rate", "2", []byte("x"))
	_ = c.Set(ctx, "wallet:pending", "3", []byte("x"))

	n, err := DeleteFeature(ctx, rdb, "deposit")
	if err != nil || n != 2 {
		t.Fatalf("deleted %d, err %v; want 2", n, err)
	}
	if !mr.Exists("wallet:pending:3") {
		t.Fatal("another feature's key was deleted")
	}
	if n, _ := DeleteFeature(ctx, rdb, "deposit"); n != 0 {
		t.Fatalf("second run deleted %d, want 0", n)
	}
}
