// adapters/postgres/tx_integration_test.go

//go:build integration

package postgres

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
)

// txFeature writes a key in its own schema, then either calls another feature
// or fails on purpose.
type txFeature struct {
	name string
	next string // feature to call after writing ("" = none)
	fail bool
}

func (f txFeature) Name() string { return f.name }
func (f txFeature) Init(h sdk.Host) error {
	acc := sdk.Public
	if f.name == "inner" {
		acc = sdk.Internal
	}
	h.Handle(sdk.Op{Name: "run", Access: acc, Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
		if err := h.Store().Put(ctx, "k", []byte("v")); err != nil {
			return sdk.Fail(500, "internal", err.Error())
		}
		if f.next != "" {
			res, _ := h.Call(ctx, f.next, "run", "", nil)
			return res
		}
		if f.fail {
			return sdk.Fail(500, "boom", "failed on purpose")
		}
		return sdk.Response{Status: 200}
	}})
	return nil
}

func TestFailureInAnotherFeatureRollsBackBoth(t *testing.T) {
	ctx := context.Background()
	s := testStorage(t)
	k := kernel.New(kernel.WithStorage(s))
	if err := k.Use(txFeature{name: "outer", next: "inner"}); err != nil {
		t.Fatal(err)
	}
	if err := k.Use(txFeature{name: "inner", fail: true}); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	if res := k.Dispatch(ctx, sdk.Request{Feature: "outer", Op: "run"}); res.Status != 500 {
		t.Fatalf("status = %d, want 500", res.Status)
	}
	// Both features wrote a key. Neither write may have survived.
	for _, f := range []string{"outer", "inner"} {
		if _, err := s.StoreFor(f).Get(ctx, "k"); err != sdk.ErrNotFound {
			t.Errorf("%s: Get err = %v, want ErrNotFound (the write should have rolled back)", f, err)
		}
	}
}

func TestOutboxDeliversAfterAFailedAttempt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := testStorage(t)
	if err := s.SetupOutbox(ctx); err != nil {
		t.Fatal(err)
	}
	o := NewOutbox(s, slog.Default())

	attempts, delivered := 0, make(chan string, 1)
	o.Subscribe("t.ping", func(_ context.Context, e sdk.Event) error {
		attempts++
		if attempts == 1 {
			return context.DeadlineExceeded // the first attempt fails
		}
		delivered <- string(e.Payload)
		return nil
	})
	if err := o.Publish(ctx, sdk.Event{Topic: "t.ping", Payload: []byte("hello")}); err != nil {
		t.Fatal(err)
	}
	go o.Run(ctx, 50*time.Millisecond)

	select {
	case got := <-delivered:
		if got != "hello" || attempts < 2 {
			t.Fatalf("got %q after %d attempts", got, attempts)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the event was never delivered")
	}
}
