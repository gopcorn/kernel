// adapters/redis/contract_test.go

package redis

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gopcorn/kernel/conformance/adaptertest"
	"github.com/gopcorn/kernel/sdk"
)

// The Redis cache must pass the same contract as the in-memory one.
func TestCacheContract(t *testing.T) {
	adaptertest.Cache(t, func(t *testing.T) (sdk.Cache, func(time.Duration)) {
		mr := miniredis.RunT(t)
		rdb, err := Open("redis://" + mr.Addr())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { rdb.Close() })
		return New(rdb), mr.FastForward
	})
}

// Valkey is the same adapter reached through a valkey:// URL.
func TestOpenAcceptsValkeyURLs(t *testing.T) {
	mr := miniredis.RunT(t)
	for _, scheme := range []string{"redis", "valkey"} {
		rdb, err := Open(scheme + "://" + mr.Addr() + "/0")
		if err != nil {
			t.Fatalf("%s: %v", scheme, err)
		}
		if err := rdb.Ping(context.Background()).Err(); err != nil {
			t.Fatalf("%s ping: %v", scheme, err)
		}
		rdb.Close()
	}
	for _, bad := range []string{"http://x", "valkey://%zz", ""} {
		if _, err := Open(bad); err == nil {
			t.Fatalf("%q should be refused", bad)
		}
	}
	if rdb, err := Open("valkeys://u:p@host:6380/1"); err != nil || rdb.Options().TLSConfig == nil {
		t.Fatalf("valkeys:// must turn TLS on: %v", err)
	}
}
