// sdk/gated.go

package sdk

import "context"

// The Gated functions make the guarded wrapper of a typed service short. The
// wrapper still has one method for each method of the interface, but each
// method is one line: you decide which methods check the switch of the
// provider, and which pass straight through.
//
//	func (g guarded) Balance(ctx context.Context, user string) (int64, error) {
//		return sdk.Gated1(g.gate, g.get, api.Wallet.Balance, ctx, user)
//	}
//
//	func (g guarded) Debit(ctx context.Context, user string, n int64) error {
//		return sdk.GatedErr2(g.gate, g.get, api.Wallet.Debit, ctx, user, n)
//	}
//
// Each function calls gate first. If it returns an error, that error is the
// result and the real method does not run. Otherwise it calls get() and runs the
// method. The number in the name is the number of arguments after ctx. The
// Err functions are for a method that returns only an error. The others are for
// a method that returns a value and an error.

// Gated0 calls a method with 0 arguments after ctx and returns a value and an error.
func Gated0[T any, R any](gate Gate, get func() T, method func(T, context.Context) (R, error), ctx context.Context) (R, error) {
	if err := gate(); err != nil {
		var zero R
		return zero, err
	}
	return method(get(), ctx)
}

// GatedErr0 calls a method with 0 arguments after ctx that returns only an error.
func GatedErr0[T any](gate Gate, get func() T, method func(T, context.Context) error, ctx context.Context) error {
	if err := gate(); err != nil {
		return err
	}
	return method(get(), ctx)
}

// Gated1 calls a method with 1 argument after ctx and returns a value and an error.
func Gated1[T any, A, R any](gate Gate, get func() T, method func(T, context.Context, A) (R, error), ctx context.Context, a A) (R, error) {
	if err := gate(); err != nil {
		var zero R
		return zero, err
	}
	return method(get(), ctx, a)
}

// GatedErr1 calls a method with 1 argument after ctx that returns only an error.
func GatedErr1[T, A any](gate Gate, get func() T, method func(T, context.Context, A) error, ctx context.Context, a A) error {
	if err := gate(); err != nil {
		return err
	}
	return method(get(), ctx, a)
}

// Gated2 calls a method with 2 arguments after ctx and returns a value and an error.
func Gated2[T any, A, B, R any](gate Gate, get func() T, method func(T, context.Context, A, B) (R, error), ctx context.Context, a A, b B) (R, error) {
	if err := gate(); err != nil {
		var zero R
		return zero, err
	}
	return method(get(), ctx, a, b)
}

// GatedErr2 calls a method with 2 arguments after ctx that returns only an error.
func GatedErr2[T, A, B any](gate Gate, get func() T, method func(T, context.Context, A, B) error, ctx context.Context, a A, b B) error {
	if err := gate(); err != nil {
		return err
	}
	return method(get(), ctx, a, b)
}

// Gated3 calls a method with 3 arguments after ctx and returns a value and an error.
func Gated3[T any, A, B, C, R any](gate Gate, get func() T, method func(T, context.Context, A, B, C) (R, error), ctx context.Context, a A, b B, c C) (R, error) {
	if err := gate(); err != nil {
		var zero R
		return zero, err
	}
	return method(get(), ctx, a, b, c)
}

// GatedErr3 calls a method with 3 arguments after ctx that returns only an error.
func GatedErr3[T, A, B, C any](gate Gate, get func() T, method func(T, context.Context, A, B, C) error, ctx context.Context, a A, b B, c C) error {
	if err := gate(); err != nil {
		return err
	}
	return method(get(), ctx, a, b, c)
}
