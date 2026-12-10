package sdk

import (
	"context"
	"errors"
	"testing"
)

type wallet interface {
	Balance(ctx context.Context, user string) (int64, error)
	Debit(ctx context.Context, user string, n int64) error
	Total(ctx context.Context) (int64, error)
	Move(ctx context.Context, a, b string, n int64) error
}

type realWallet struct{ calls int }

func (r *realWallet) Balance(_ context.Context, u string) (int64, error) { r.calls++; return 7, nil }
func (r *realWallet) Debit(_ context.Context, u string, n int64) error   { r.calls++; return nil }
func (r *realWallet) Total(context.Context) (int64, error)               { r.calls++; return 99, nil }
func (r *realWallet) Move(_ context.Context, a, b string, n int64) error { r.calls++; return nil }

type guardedWallet struct {
	get  func() wallet
	gate Gate
}

func (g guardedWallet) Balance(ctx context.Context, u string) (int64, error) {
	return Gated1(g.gate, g.get, wallet.Balance, ctx, u)
}
func (g guardedWallet) Debit(ctx context.Context, u string, n int64) error {
	return GatedErr2(g.gate, g.get, wallet.Debit, ctx, u, n)
}
func (g guardedWallet) Total(ctx context.Context) (int64, error) {
	return Gated0(g.gate, g.get, wallet.Total, ctx)
}

// Move is not guarded: the author passes it straight through.
func (g guardedWallet) Move(ctx context.Context, a, b string, n int64) error {
	return g.get().Move(ctx, a, b, n)
}

func TestGatedCallsOnlyWhenTheGateIsOpen(t *testing.T) {
	real := &realWallet{}
	off := errors.New("wallet is off")
	open := true
	g := guardedWallet{get: func() wallet { return real }, gate: func() error {
		if open {
			return nil
		}
		return off
	}}
	ctx := context.Background()
	if v, err := g.Balance(ctx, "u"); v != 7 || err != nil {
		t.Fatalf("%v %v", v, err)
	}
	if err := g.Debit(ctx, "u", 1); err != nil {
		t.Fatal(err)
	}
	if v, err := g.Total(ctx); v != 99 || err != nil {
		t.Fatalf("%v %v", v, err)
	}
	if real.calls != 3 {
		t.Fatalf("calls %d", real.calls)
	}
	open = false
	if v, err := g.Balance(ctx, "u"); v != 0 || !errors.Is(err, off) {
		t.Fatalf("closed gate: %v %v", v, err)
	}
	if err := g.Debit(ctx, "u", 1); !errors.Is(err, off) {
		t.Fatal(err)
	}
	if _, err := g.Total(ctx); !errors.Is(err, off) {
		t.Fatal(err)
	}
	if real.calls != 3 {
		t.Fatalf("a closed gate must not reach the provider: %d calls", real.calls)
	}
	if err := g.Move(ctx, "a", "b", 1); err != nil || real.calls != 4 {
		t.Fatalf("an unguarded method passes straight through: %v %d", err, real.calls)
	}
}

func TestGatedThreeArguments(t *testing.T) {
	var got string
	gate := func() error { return nil }
	get := func() string { return "t" }
	r, err := Gated3(gate, get, func(s string, _ context.Context, a, b, c int) (string, error) {
		got = s
		return "ok", nil
	}, context.Background(), 1, 2, 3)
	if r != "ok" || err != nil || got != "t" {
		t.Fatalf("%q %v %q", r, err, got)
	}
	if err := GatedErr3(gate, get, func(string, context.Context, int, int, int) error { return nil }, context.Background(), 1, 2, 3); err != nil {
		t.Fatal(err)
	}
	if err := GatedErr0(gate, get, func(string, context.Context) error { return nil }, context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := Gated2(gate, get, func(string, context.Context, int, int) (int, error) { return 0, nil }, context.Background(), 1, 2); err != nil {
		t.Fatal(err)
	}
}
