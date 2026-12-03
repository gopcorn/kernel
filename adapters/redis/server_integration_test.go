// adapters/redis/server_integration_test.go

//go:build integration

package redis

import (
	"context"
	"os"
	"testing"
	"time"
)

// TEST_CACHE_URL points at a real Redis or Valkey, for example valkey://127.0.0.1:6379.
func TestRealServer(t *testing.T) {
	url := os.Getenv("TEST_CACHE_URL")
	if url == "" {
		t.Skip("set TEST_CACHE_URL to run against a real Redis or Valkey")
	}
	rdb, err := Open(url)
	if err != nil {
		t.Fatal(err)
	}
	defer rdb.Close()
	ctx := context.Background()
	c := New(rdb)
	c.DeclareSpace("it:short", 2*time.Second)
	c.DeclareSpace("it:forever", 0)

	if err := c.Set(ctx, "it:short", "k", []byte("v")); err != nil {
		t.Fatal(err)
	}
	if v, ok, err := c.Get(ctx, "it:short", "k"); err != nil || !ok || string(v) != "v" {
		t.Fatalf("get: %q %v %v", v, ok, err)
	}
	if ttl := rdb.TTL(ctx, "it:short:k").Val(); ttl <= 0 || ttl > 2*time.Second {
		t.Fatalf("ttl = %v", ttl)
	}
	if err := c.Set(ctx, "it:forever", "k", []byte("v")); err != nil {
		t.Fatal(err)
	}
	if ttl := rdb.TTL(ctx, "it:forever:k").Val(); ttl != -1 {
		t.Fatalf("persistent key has ttl %v, want none (-1)", ttl)
	}
	time.Sleep(2200 * time.Millisecond)
	if _, ok, _ := c.Get(ctx, "it:short", "k"); ok {
		t.Fatal("key outlived its TTL")
	}
	rdb.Del(ctx, "it:forever:k")
}
