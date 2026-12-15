package sdk_test

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/memory"
)

func balance(t *testing.T, s sdk.Store) int {
	t.Helper()
	v, err := s.Get(context.Background(), "balance")
	if errors.Is(err, sdk.ErrNotFound) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(string(v))
	return n
}

// The pattern for testing any handler: deliver every event twice and check that
// the effect happened once.
func TestOnceHandlesAnEventOnceWhenDeliveredTwice(t *testing.T) {
	ctx := context.Background()
	s := memory.NewStore()
	credit := func(ctx context.Context, tx sdk.Tx, e sdk.Event) error {
		v, err := tx.Get(ctx, "balance")
		n := 0
		if err == nil {
			n, _ = strconv.Atoi(string(v))
		} else if !errors.Is(err, sdk.ErrNotFound) {
			return err
		}
		return tx.Put(ctx, "balance", []byte(strconv.Itoa(n+10)))
	}
	h := sdk.Once(s, sdk.PayloadKey, credit)
	e1 := sdk.Event{Topic: "deposit.confirmed", Payload: []byte(`{"id":"d1"}`)}
	e2 := sdk.Event{Topic: "deposit.confirmed", Payload: []byte(`{"id":"d2"}`)}
	for _, e := range []sdk.Event{e1, e1, e2, e2, e1} { // every event twice, and one late repeat
		if err := h(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	if got := balance(t, s); got != 20 {
		t.Fatalf("balance %d; want 20 (two events, each credited once)", got)
	}
}

// A handler that fails leaves no mark and no writes, so the retry handles the event.
func TestOnceRetriesAfterAFailure(t *testing.T) {
	ctx := context.Background()
	s := memory.NewStore()
	fail := true
	h := sdk.Once(s, sdk.PayloadKey, func(ctx context.Context, tx sdk.Tx, e sdk.Event) error {
		if err := tx.Put(ctx, "balance", []byte("10")); err != nil {
			return err
		}
		if fail {
			return errors.New("handler failed after a write")
		}
		return nil
	})
	e := sdk.Event{Topic: "t", Payload: []byte("x")}
	if err := h(ctx, e); err == nil {
		t.Fatal("the failure must reach the caller so the event is retried")
	}
	if got := balance(t, s); got != 0 {
		t.Fatalf("a failed handler left a write behind: %d", got)
	}
	fail = false
	if err := h(ctx, e); err != nil {
		t.Fatal(err)
	}
	if got := balance(t, s); got != 10 {
		t.Fatalf("the retry did not run: %d", got)
	}
}

func TestOnceNeedsAKey(t *testing.T) {
	h := sdk.Once(memory.NewStore(), func(sdk.Event) (string, error) { return "", nil }, nil)
	if err := h(context.Background(), sdk.Event{Topic: "t"}); err == nil {
		t.Fatal("an empty key must be refused")
	}
}
