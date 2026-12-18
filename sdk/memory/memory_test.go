// sdk/memory/memory_test.go

package memory_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/memory"
)

func TestStoreInTxRollsBackOnError(t *testing.T) {
	ctx := context.Background()
	s := memory.NewStore()
	_ = s.Put(ctx, "a", []byte("1"))

	boom := errors.New("boom")
	err := s.InTx(ctx, func(tx sdk.Tx) error {
		_ = tx.Put(ctx, "a", []byte("2"))
		_ = tx.Put(ctx, "b", []byte("3"))
		if got, _ := tx.Get(ctx, "a"); string(got) != "2" {
			t.Fatalf("inside the tx, a = %q, want 2", got)
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
	if got, _ := s.Get(ctx, "a"); string(got) != "1" {
		t.Fatalf("a = %q after rollback, want 1", got)
	}
	if _, err := s.Get(ctx, "b"); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("b should not exist after rollback, err = %v", err)
	}
}

func TestStoreInTxCommitsOnSuccess(t *testing.T) {
	ctx := context.Background()
	s := memory.NewStore()
	_ = s.InTx(ctx, func(tx sdk.Tx) error { return tx.Put(ctx, "a", []byte("1")) })
	if got, _ := s.Get(ctx, "a"); string(got) != "1" {
		t.Fatalf("a = %q, want 1", got)
	}
}

func TestCacheExpiry(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := memory.NewCache(func() time.Time { return now })
	c.SetTTL("pending", time.Minute)

	_ = c.Set(ctx, "pending", "k", []byte("v"))
	if _, ok, _ := c.Get(ctx, "pending", "k"); !ok {
		t.Fatal("value should be there before the TTL")
	}
	now = now.Add(2 * time.Minute) // move the clock; no sleeping
	if _, ok, _ := c.Get(ctx, "pending", "k"); ok {
		t.Fatal("value should be gone after the TTL")
	}
}

func TestBusDeliversInOrder(t *testing.T) {
	ctx := context.Background()
	b := memory.NewBus()
	var got string
	b.Subscribe("t", func(context.Context, sdk.Event) error { got += "a"; return nil })
	b.Subscribe("t", func(context.Context, sdk.Event) error { got += "b"; return nil })
	if err := b.Publish(ctx, sdk.Event{Topic: "t"}); err != nil {
		t.Fatal(err)
	}
	if got != "ab" {
		t.Fatalf("order = %q, want ab", got)
	}
}

func TestLocker(t *testing.T) {
	var _ sdk.Locker = (*memory.Locker)(nil)
	l := memory.NewLocker()
	a, ok, _ := l.TryLock(context.Background(), "x", time.Second)
	if !ok {
		t.Fatal("free lock")
	}
	if _, ok, _ := l.TryLock(context.Background(), "x", time.Second); ok {
		t.Fatal("held lock was taken")
	}
	l.Break("x")
	select {
	case <-a.Lost():
	default:
		t.Fatal("Break must close Lost")
	}
	if _, ok, _ := l.TryLock(context.Background(), "x", time.Second); !ok {
		t.Fatal("a broken lock must be free")
	}
}
