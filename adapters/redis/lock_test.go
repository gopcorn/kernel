// adapters/redis/lock_test.go

package redis

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gopcorn/kernel/conformance/adaptertest"
	"github.com/gopcorn/kernel/sdk"
)

func TestLockerContract(t *testing.T) {
	adaptertest.Locker(t, func(t *testing.T) (sdk.Locker, sdk.Locker) {
		mr := miniredis.RunT(t)
		var out [2]sdk.Locker
		for i := range out {
			rdb, err := Open("redis://" + mr.Addr())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { rdb.Close() })
			out[i] = NewLocker(rdb)
		}
		return out[0], out[1]
	})
}

// The key is renewed while the holder lives, and the lease is lost when another
// holder has the key.
func TestLockerRenewsAndDetectsLoss(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb, _ := Open("redis://" + mr.Addr())
	t.Cleanup(func() { rdb.Close() })
	l := NewLocker(rdb)
	ls, ok, err := l.TryLock(context.Background(), "r", time.Second)
	if err != nil || !ok {
		t.Fatalf("%v %v", ok, err)
	}
	// miniredis does not move time by itself: take the key away, as an expiry would.
	time.Sleep(500 * time.Millisecond)
	if mr.TTL("kernel:lock:r") <= 0 {
		t.Fatal("the key has no expiry")
	}
	mr.Del("kernel:lock:r")
	mr.Set("kernel:lock:r", "someone-else")
	select {
	case <-ls.Lost():
	case <-time.After(3 * time.Second):
		t.Fatal("the lease was not reported lost")
	}
	if v, _ := mr.Get("kernel:lock:r"); v != "someone-else" {
		t.Fatal("a lost lease must not touch the new holder's key")
	}
	_ = ls.Unlock(context.Background())
	if v, _ := mr.Get("kernel:lock:r"); v != "someone-else" {
		t.Fatal("Unlock of a lost lease deleted the new holder's key")
	}
}

// With the server gone the holder cannot renew, so the lease is lost before it expires.
func TestLockerLosesTheLeaseWhenRedisIsGone(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb, _ := Open("redis://" + mr.Addr())
	t.Cleanup(func() { rdb.Close() })
	ls, ok, _ := NewLocker(rdb).TryLock(context.Background(), "g", time.Second)
	if !ok {
		t.Fatal("lock")
	}
	mr.Close()
	select {
	case <-ls.Lost():
	case <-time.After(3 * time.Second):
		t.Fatal("not lost")
	}
}
