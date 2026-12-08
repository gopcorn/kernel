// kernel/guard.go

package kernel

import (
	"context"
	"net/http"
	"runtime/debug"

	"github.com/gopcorn/kernel/sdk"
)

// guardInputKey carries what guards need from the HTTP request into
// Dispatch: the headers the op and its guards read, and the connection's
// address. Only serveOp sets it, so a direct Dispatch has neither and every
// guard on it refuses.
type guardInputKey struct{}

type guardInput struct {
	headers sdk.Headers
	remote  string
}

// pickHeaders copies from r only the headers the operation or its guards
// read. visible is the part the handler may see (Op.Headers).
func (k *Kernel) pickHeaders(r *http.Request, feature, op string) (visible, all sdk.Headers) {
	e := k.features[feature]
	if e == nil {
		return nil, nil
	}
	g, ok := e.guarded[op]
	if !ok {
		return nil, nil
	}
	all = sdk.Headers{}
	for _, h := range g.read {
		if v := r.Header.Get(h); v != "" {
			all[h] = v
		}
	}
	for _, h := range e.ops[op].Headers {
		if v, ok := all[h]; ok {
			if visible == nil {
				visible = sdk.Headers{}
			}
			visible[h] = v
		}
	}
	return visible, all
}

// ForwardedRequest returns the headers that the current operation and its
// guards read, and the connection's address. A host that sends calls to a
// features process passes them on, so the guards that run there see them.
func ForwardedRequest(ctx context.Context) (sdk.Headers, string) {
	in, _ := ctx.Value(guardInputKey{}).(guardInput)
	return in.headers, in.remote
}

// runGuards runs the op's guards. Calls from other features skip them, as
// they skip Requires. The first refusal answers 401 guard_failed; the
// reason is logged at debug level only, so a caller learns nothing about
// which check failed. A guard that panics is a 500, like a handler.
func (k *Kernel) runGuards(ctx context.Context, op sdk.Op, r sdk.Request) (res sdk.Response, refused bool) {
	if r.Caller.Kind == sdk.FromFeature {
		return sdk.Response{}, false
	}
	e := k.features[r.Feature]
	g := e.guarded[r.Op]
	if len(g.guards) == 0 {
		return sdk.Response{}, false
	}
	in, _ := ctx.Value(guardInputKey{}).(guardInput)
	req := sdk.GuardRequest{Feature: r.Feature, Op: r.Op, Headers: in.headers, Body: r.Body,
		RemoteAddr: in.remote, Caller: r.Caller, Time: k.now()}
	ctx, cancel := context.WithTimeout(ctx, k.timeout)
	defer cancel()
	defer func() {
		if p := recover(); p != nil {
			k.log.ErrorContext(ctx, "guard panicked", "feature", r.Feature, "op", r.Op, "panic", p, "stack", string(debug.Stack()))
			res, refused = sdk.Fail(500, "internal", "internal error"), true
		}
	}()
	for i, check := range g.guards {
		if err := check(ctx, req); err != nil {
			k.log.DebugContext(ctx, "guard refused the request", "feature", r.Feature, "op", r.Op,
				"guard", op.Guards[i].Spec().Kind, "reason", err.Error())
			return sdk.Fail(401, "guard_failed", "the request could not be verified"), true
		}
	}
	return sdk.Response{}, false
}
