// kernel/guard.go

package kernel

import (
	"context"
	"net/http"
	"net/textproto"
	"runtime/debug"

	"github.com/gopcorn/kernel/sdk"
)

// guardInputKey carries what guards need from the HTTP request into
// Dispatch: the headers the op and its guards read, and the connection's
// address. Only serveOp sets it, and dispatch clears it for calls from other
// features, so it never reaches an operation the HTTP request did not name.
type guardInputKey struct{}

type guardInput struct {
	all     sdk.Headers // every header the op or its guards read
	forward sdk.Headers // the part a features process may receive (sdk.Op.ForwardHeaders)
	remote  string
}

// WithProtectedHeaders names request headers that carry sign-in credentials,
// such as an API key header. No operation may list them in Headers or read
// them in a guard: an operation that tries stops startup. Authorization,
// Cookie and Proxy-Authorization are always protected. The stock binary
// passes auth.Chain.CredentialHeaders.
func WithProtectedHeaders(names ...string) Option {
	return func(k *Kernel) {
		for _, n := range names {
			k.protected[textproto.CanonicalMIMEHeaderKey(n)] = true
		}
	}
}

// pickHeaders copies from r only the headers the operation or its guards
// read. visible is the part the handler may see (Op.Headers).
func (k *Kernel) pickHeaders(r *http.Request, feature, op string) (visible sdk.Headers, in guardInput, ok bool) {
	e := k.features[feature]
	if e == nil {
		return nil, guardInput{}, false
	}
	g, found := e.guarded[op]
	if !found {
		return nil, guardInput{}, false
	}
	in = guardInput{all: subset(r.Header.Get, g.read), forward: subset(r.Header.Get, g.forward), remote: r.RemoteAddr}
	visible = subset(r.Header.Get, e.ops[op].Headers)
	return visible, in, true
}

// subset collects the named headers that have a value; nil when none do.
func subset(get func(string) string, names []string) sdk.Headers {
	var out sdk.Headers
	for _, n := range names {
		if v := get(n); v != "" {
			if out == nil {
				out = sdk.Headers{}
			}
			out[n] = v
		}
	}
	return out
}

// ForwardedRequest returns the headers that the current operation's handler
// and custom guards may read, and the connection's address. A host that
// sends calls to a features process passes them on. Headers that only a
// built-in guard reads, such as a StaticKey, are never included, and a call
// from another feature gets nothing.
func ForwardedRequest(ctx context.Context) (sdk.Headers, string) {
	in, _ := ctx.Value(guardInputKey{}).(guardInput)
	return in.forward, in.remote
}

// runGuards runs the op's guards. Calls from other features skip them, as
// they skip Requires. The first refusal answers 401 guard_failed; the
// reason is logged at debug level only, so a caller learns nothing about
// which check failed. A guard that panics is a 500, like a handler. Each
// guard sees only the headers sdk.Op.GuardSees allows it.
func (k *Kernel) runGuards(ctx context.Context, op sdk.Op, r sdk.Request) (res sdk.Response, refused bool) {
	if r.Caller.Kind == sdk.FromFeature {
		return sdk.Response{}, false
	}
	g := k.features[r.Feature].guarded[r.Op]
	if len(g.guards) == 0 {
		return sdk.Response{}, false
	}
	in, _ := ctx.Value(guardInputKey{}).(guardInput)
	ctx, cancel := context.WithTimeout(ctx, k.timeout)
	defer cancel()
	defer func() {
		if p := recover(); p != nil {
			k.log.ErrorContext(ctx, "guard panicked", "feature", r.Feature, "op", r.Op, "panic", p, "stack", string(debug.Stack()))
			res, refused = sdk.Fail(500, "internal", "internal error"), true
		}
	}()
	now := k.now()
	for i, check := range g.guards {
		req := sdk.GuardRequest{Feature: r.Feature, Op: r.Op, Headers: subset(in.all.Get, g.sees[i]),
			Body: r.Body, RemoteAddr: in.remote, Caller: r.Caller, Time: now}
		if err := check(ctx, req); err != nil {
			k.log.DebugContext(ctx, "guard refused the request", "feature", r.Feature, "op", r.Op,
				"guard", op.Guards[i].Spec().Kind, "reason", err.Error())
			return sdk.Fail(401, "guard_failed", "the request could not be verified"), true
		}
	}
	return sdk.Response{}, false
}
