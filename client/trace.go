// client/trace.go

package client

import "context"

type traceKey struct{}

type traceContext struct{ parent, state string }

// withTrace keeps the trace context that the kernel sent with an Invoke. A
// call that the handler makes sends it back, so the spans stay in one trace.
func withTrace(ctx context.Context, parent, state string) context.Context {
	if parent == "" {
		return ctx
	}
	return context.WithValue(ctx, traceKey{}, traceContext{parent, state})
}

func traceOf(ctx context.Context) traceContext {
	t, _ := ctx.Value(traceKey{}).(traceContext)
	return t
}
