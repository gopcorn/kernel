// conformance/adaptertest/adaptertest.go

// Package adaptertest is the contract every storage, cache and bus adapter
// must pass. An adapter's test calls Store, Cache or Bus with a constructor.
// Adding a new database or broker means passing these tests first.
package adaptertest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// Store checks an sdk.Store. newStore returns the store one feature uses;
// calling it with two names must give two isolated stores over one database.
func Store(t *testing.T, newStore func(t *testing.T, feature string) sdk.Store) {
	ctx := context.Background()
	fresh := func(t *testing.T) sdk.Store {
		t.Helper()
		return newStore(t, fmt.Sprintf("contract%d", time.Now().UnixNano()))
	}

	t.Run("missing key is ErrNotFound", func(t *testing.T) {
		if _, err := fresh(t).Get(ctx, "nope"); !errors.Is(err, sdk.ErrNotFound) {
			t.Fatalf("err = %v, want sdk.ErrNotFound", err)
		}
	})
	t.Run("put get overwrite delete", func(t *testing.T) {
		s := fresh(t)
		must(t, s.Put(ctx, "k", []byte("one")))
		expect(t, s, "k", "one")
		must(t, s.Put(ctx, "k", []byte("two")))
		expect(t, s, "k", "two")
		must(t, s.Delete(ctx, "k"))
		if _, err := s.Get(ctx, "k"); !errors.Is(err, sdk.ErrNotFound) {
			t.Fatalf("after delete: %v", err)
		}
		must(t, s.Delete(ctx, "k")) // deleting a missing key is not an error
	})
	t.Run("binary and large values survive", func(t *testing.T) {
		s := fresh(t)
		bin := []byte{0, 1, 2, 0xff, 0, 0x80, '\n', 0}
		must(t, s.Put(ctx, "bin", bin))
		got, err := s.Get(ctx, "bin")
		must(t, err)
		if !bytes.Equal(got, bin) {
			t.Fatalf("got %v, want %v", got, bin)
		}
		big := bytes.Repeat([]byte("x"), 1<<20)
		must(t, s.Put(ctx, "big", big))
		if got, _ := s.Get(ctx, "big"); !bytes.Equal(got, big) {
			t.Fatal("a 1 MiB value came back different")
		}
	})
	t.Run("caller cannot change stored bytes", func(t *testing.T) {
		s := fresh(t)
		in := []byte("abc")
		must(t, s.Put(ctx, "k", in))
		in[0] = 'X'
		expect(t, s, "k", "abc")
	})
	t.Run("InTx commits on success", func(t *testing.T) {
		s := fresh(t)
		must(t, s.InTx(ctx, func(tx sdk.Tx) error {
			if err := tx.Put(ctx, "a", []byte("1")); err != nil {
				return err
			}
			return tx.Put(ctx, "b", []byte("2"))
		}))
		expect(t, s, "a", "1")
		expect(t, s, "b", "2")
	})
	t.Run("InTx rolls back on error", func(t *testing.T) {
		s := fresh(t)
		must(t, s.Put(ctx, "keep", []byte("old")))
		boom := errors.New("boom")
		err := s.InTx(ctx, func(tx sdk.Tx) error {
			_ = tx.Put(ctx, "a", []byte("1"))
			_ = tx.Put(ctx, "keep", []byte("new"))
			_ = tx.Delete(ctx, "keep")
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want the function's error", err)
		}
		if _, err := s.Get(ctx, "a"); !errors.Is(err, sdk.ErrNotFound) {
			t.Fatalf("a rolled-back write is visible: %v", err)
		}
		expect(t, s, "keep", "old")
	})
	t.Run("InTx reads its own writes", func(t *testing.T) {
		s := fresh(t)
		must(t, s.InTx(ctx, func(tx sdk.Tx) error {
			if err := tx.Put(ctx, "k", []byte("v")); err != nil {
				return err
			}
			got, err := tx.Get(ctx, "k")
			if err != nil || string(got) != "v" {
				return fmt.Errorf("read back %q, %v", got, err)
			}
			if err := tx.Delete(ctx, "k"); err != nil {
				return err
			}
			if _, err := tx.Get(ctx, "k"); !errors.Is(err, sdk.ErrNotFound) {
				return fmt.Errorf("deleted key still visible: %v", err)
			}
			return nil
		}))
	})
	t.Run("features are isolated", func(t *testing.T) {
		name := fmt.Sprintf("iso%d", time.Now().UnixNano())
		a, b := newStore(t, name+"a"), newStore(t, name+"b")
		must(t, a.Put(ctx, "shared", []byte("from a")))
		if _, err := b.Get(ctx, "shared"); !errors.Is(err, sdk.ErrNotFound) {
			t.Fatalf("feature b can see feature a's key: %v", err)
		}
		must(t, b.Put(ctx, "shared", []byte("from b")))
		expect(t, a, "shared", "from a")
		expect(t, b, "shared", "from b")
	})
	t.Run("concurrent writers all land", func(t *testing.T) {
		s := fresh(t)
		var wg sync.WaitGroup
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				if err := s.Put(ctx, fmt.Sprintf("k%d", i), []byte("v")); err != nil {
					t.Error(err)
				}
			}(i)
		}
		wg.Wait()
		for i := 0; i < 20; i++ {
			expect(t, s, fmt.Sprintf("k%d", i), "v")
		}
	})
}

// SpaceDeclarer is what the kernel calls on a cache for each declared key space.
type SpaceDeclarer interface {
	DeclareSpace(space string, ttl time.Duration)
}

// Cache checks an sdk.Cache. newCache returns the cache, plus advance, which
// moves its clock forward (a fake clock, or a real sleep for a real server).
func Cache(t *testing.T, newCache func(t *testing.T) (c sdk.Cache, advance func(time.Duration))) {
	ctx := context.Background()
	setup := func(t *testing.T) (sdk.Cache, func(time.Duration)) {
		t.Helper()
		c, advance := newCache(t)
		d, ok := c.(SpaceDeclarer)
		if !ok {
			t.Fatal("a cache must implement DeclareSpace(space string, ttl time.Duration)")
		}
		d.DeclareSpace("f:short", time.Minute)
		d.DeclareSpace("f:other", time.Minute)
		d.DeclareSpace("f:forever", 0)
		return c, advance
	}

	t.Run("miss then set then hit", func(t *testing.T) {
		c, _ := setup(t)
		if _, ok, err := c.Get(ctx, "f:short", "k"); err != nil || ok {
			t.Fatalf("miss: ok=%v err=%v", ok, err)
		}
		must(t, c.Set(ctx, "f:short", "k", []byte("v")))
		got, ok, err := c.Get(ctx, "f:short", "k")
		if err != nil || !ok || string(got) != "v" {
			t.Fatalf("hit: %q ok=%v err=%v", got, ok, err)
		}
	})
	t.Run("delete", func(t *testing.T) {
		c, _ := setup(t)
		must(t, c.Set(ctx, "f:short", "k", []byte("v")))
		must(t, c.Delete(ctx, "f:short", "k"))
		if _, ok, _ := c.Get(ctx, "f:short", "k"); ok {
			t.Fatal("deleted key still there")
		}
		must(t, c.Delete(ctx, "f:short", "k")) // deleting a missing key is fine
	})
	t.Run("spaces do not share keys", func(t *testing.T) {
		c, _ := setup(t)
		must(t, c.Set(ctx, "f:short", "k", []byte("a")))
		if _, ok, _ := c.Get(ctx, "f:other", "k"); ok {
			t.Fatal("two spaces share a key")
		}
	})
	t.Run("binary values", func(t *testing.T) {
		c, _ := setup(t)
		bin := []byte{0, 0xff, 1, 0, '\r', '\n'}
		must(t, c.Set(ctx, "f:short", "b", bin))
		got, _, _ := c.Get(ctx, "f:short", "b")
		if !bytes.Equal(got, bin) {
			t.Fatalf("got %v, want %v", got, bin)
		}
	})
	t.Run("a value expires after its TTL", func(t *testing.T) {
		c, advance := setup(t)
		must(t, c.Set(ctx, "f:short", "k", []byte("v")))
		advance(30 * time.Second)
		if _, ok, _ := c.Get(ctx, "f:short", "k"); !ok {
			t.Fatal("expired too early")
		}
		advance(2 * time.Minute)
		if _, ok, _ := c.Get(ctx, "f:short", "k"); ok {
			t.Fatal("still there after its TTL")
		}
	})
	t.Run("a persistent space never expires", func(t *testing.T) {
		c, advance := setup(t)
		must(t, c.Set(ctx, "f:forever", "k", []byte("v")))
		advance(24 * time.Hour)
		if _, ok, _ := c.Get(ctx, "f:forever", "k"); !ok {
			t.Fatal("a persistent key expired")
		}
	})
}

// Bus checks an sdk.Bus. flush is called after publishing; a bus that delivers
// inside Publish passes a no-op. Delivery may be asynchronous, so the checks
// wait (up to 20 seconds) for what they expect instead of looking once.
func Bus(t *testing.T, newBus func(t *testing.T) (b sdk.Bus, flush func())) {
	ctx := context.Background()

	t.Run("delivers to every subscriber of the topic", func(t *testing.T) {
		b, flush := newBus(t)
		topic := uniqueTopic("every")
		var mu sync.Mutex
		got := map[string]string{}
		for _, who := range []string{"one", "two"} {
			who := who
			b.Subscribe(topic, func(_ context.Context, e sdk.Event) error {
				mu.Lock()
				defer mu.Unlock()
				got[who] = string(e.Payload)
				return nil
			})
		}
		must(t, b.Publish(ctx, sdk.Event{Topic: topic, Payload: []byte("hi")}))
		flush()
		eventually(t, "both subscribers receive the event", func() bool {
			mu.Lock()
			defer mu.Unlock()
			return got["one"] == "hi" && got["two"] == "hi"
		})
	})
	t.Run("other topics are not delivered", func(t *testing.T) {
		b, flush := newBus(t)
		a, other := uniqueTopic("a"), uniqueTopic("b")
		var mu sync.Mutex
		var seen []string
		b.Subscribe(a, func(_ context.Context, e sdk.Event) error {
			mu.Lock()
			seen = append(seen, string(e.Payload))
			mu.Unlock()
			return nil
		})
		must(t, b.Publish(ctx, sdk.Event{Topic: other, Payload: []byte("wrong")}))
		must(t, b.Publish(ctx, sdk.Event{Topic: a, Payload: []byte("right")}))
		flush()
		eventually(t, "the event for topic a arrives", func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(seen) > 0
		})
		time.Sleep(200 * time.Millisecond) // give a wrong delivery time to show up
		mu.Lock()
		defer mu.Unlock()
		for _, p := range seen {
			if p != "right" {
				t.Fatalf("a subscriber of topic a received %q", p)
			}
		}
	})
	t.Run("payload bytes are preserved and topic is set", func(t *testing.T) {
		b, flush := newBus(t)
		topic := uniqueTopic("p")
		want := []byte{0, 1, 0xff, '\n'}
		var mu sync.Mutex
		var got sdk.Event
		b.Subscribe(topic, func(_ context.Context, e sdk.Event) error {
			mu.Lock()
			got = e
			mu.Unlock()
			return nil
		})
		must(t, b.Publish(ctx, sdk.Event{Topic: topic, Payload: want}))
		flush()
		eventually(t, "the event arrives", func() bool {
			mu.Lock()
			defer mu.Unlock()
			return got.Topic != ""
		})
		mu.Lock()
		defer mu.Unlock()
		if got.Topic != topic || !bytes.Equal(got.Payload, want) {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("a failing handler is retried or reported, never lost", func(t *testing.T) {
		b, flush := newBus(t)
		topic := uniqueTopic("retry")
		var mu sync.Mutex
		calls := 0
		b.Subscribe(topic, func(context.Context, sdk.Event) error {
			mu.Lock()
			defer mu.Unlock()
			calls++
			if calls < 3 {
				return errors.New("not yet")
			}
			return nil
		})
		if err := b.Publish(ctx, sdk.Event{Topic: topic, Payload: []byte("x")}); err != nil {
			// A bus that runs handlers inside Publish may report the failure to
			// the publisher instead of retrying. That is allowed: it is not lost.
			return
		}
		flush()
		eventually(t, "the handler is called again after failing", func() bool {
			mu.Lock()
			defer mu.Unlock()
			return calls >= 3
		})
	})
}

func uniqueTopic(prefix string) string {
	return fmt.Sprintf("contract.%s.%d", prefix, time.Now().UnixNano())
}

// eventually polls cond until it is true or 20 seconds pass.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for: %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func expect(t *testing.T, s sdk.Store, key, want string) {
	t.Helper()
	got, err := s.Get(context.Background(), key)
	if err != nil || string(got) != want {
		t.Fatalf("Get(%q) = %q, %v; want %q", key, got, err, want)
	}
}

// Locker checks an sdk.Locker. newLockers returns two lockers over one backend,
// as two kernel instances would have: what one holds, the other cannot take.
func Locker(t *testing.T, newLockers func(t *testing.T) (a, b sdk.Locker)) {
	ctx := context.Background()
	name := func(s string) string { return fmt.Sprintf("contract-%s-%d", s, time.Now().UnixNano()) }
	take := func(t *testing.T, l sdk.Locker, n string) (sdk.Lease, bool) {
		t.Helper()
		ls, ok, err := l.TryLock(ctx, n, 3*time.Second)
		if err != nil {
			t.Fatalf("TryLock(%s): %v", n, err)
		}
		if ok {
			t.Cleanup(func() { ls.Unlock(context.Background()) })
		}
		return ls, ok
	}

	t.Run("one holder at a time", func(t *testing.T) {
		a, b := newLockers(t)
		n := name("one")
		if _, ok := take(t, a, n); !ok {
			t.Fatal("a could not take a free lock")
		}
		if _, ok := take(t, b, n); ok {
			t.Fatal("b took a lock that a holds")
		}
		if _, ok := take(t, a, n); ok {
			t.Fatal("a took its own lock twice")
		}
	})
	t.Run("unlock frees it", func(t *testing.T) {
		a, b := newLockers(t)
		n := name("free")
		ls, ok := take(t, a, n)
		if !ok {
			t.Fatal("a could not take a free lock")
		}
		must(t, ls.Unlock(ctx))
		must(t, ls.Unlock(ctx)) // twice is fine
		if _, ok := take(t, b, n); !ok {
			t.Fatal("b could not take the lock after a unlocked it")
		}
	})
	t.Run("unlock by a stale lease does not free the new holder's lock", func(t *testing.T) {
		a, b := newLockers(t)
		n := name("stale")
		old, _ := take(t, a, n)
		must(t, old.Unlock(ctx))
		if _, ok := take(t, b, n); !ok {
			t.Fatal("b could not take the lock")
		}
		must(t, old.Unlock(ctx))
		if _, ok := take(t, a, n); ok {
			t.Fatal("an old lease released the lock of the new holder")
		}
	})
	t.Run("names are independent", func(t *testing.T) {
		a, b := newLockers(t)
		if _, ok := take(t, a, name("x")); !ok {
			t.Fatal("x")
		}
		if _, ok := take(t, b, name("y")); !ok {
			t.Fatal("y")
		}
	})
	t.Run("a held lease is not lost", func(t *testing.T) {
		a, _ := newLockers(t)
		ls, _ := take(t, a, name("held"))
		select {
		case <-ls.Lost():
			t.Fatal("the lease was reported lost while held")
		case <-time.After(1500 * time.Millisecond):
		}
	})
}
