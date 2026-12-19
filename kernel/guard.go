// kernel/guard.go

package kernel

import (
	"context"
	"net/http"
	"net/textproto"
	"runtime/debug"
	"time"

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
	path    string // the path of the request, for guards that check the URL
	query   string // the raw query of the request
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
	e := k.feature(feature)
	if e == nil {
		return nil, guardInput{}, false
	}
	g, found := e.guarded[op]
	if !found {
		return nil, guardInput{}, false
	}
	in = guardInput{all: subset(r.Header.Get, g.read), forward: subset(r.Header.Get, g.forward), remote: k.clientAddr(r),
		path: r.URL.Path, query: r.URL.RawQuery}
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

// forwardedRequest returns the headers that the current operation's handler
// and custom guards may read, and the connection's address. A host that
// sends calls to a features process passes them on. Headers that only a
// built-in guard reads, such as a StaticKey, are never included, and a call
// from another feature gets nothing.
func forwardedRequest(ctx context.Context) (sdk.Headers, string) {
	in, _ := ctx.Value(guardInputKey{}).(guardInput)
	return in.forward, in.remote
}

// runGuards runs the op's guards. Calls from other features skip them, as
// they skip Requires. The first refusal answers 401 guard_failed; the
// reason is logged at debug level only, so a caller learns nothing about
// which check failed. A guard that panics is a 500, like a handler. Each
// guard sees only the headers sdk.Op.GuardSees allows it.
//
// When the op has a SignedURL guard and every guard passed, the callback ID is
// reserved so that the URL works once. A repeat of a handled callback is 409
// already_handled, and one that is being handled now is 409 callback_in_progress;
// neither runs the handler. The returned done must be called with the status of
// the answer: below 400 it keeps the ID used, otherwise it frees it for a retry.
func (k *Kernel) runGuards(ctx context.Context, e *entry, op sdk.Op, r sdk.Request) (res sdk.Response, refused bool, done func(status int)) {
	if r.Caller.Kind == sdk.FromFeature {
		return sdk.Response{}, false, nil
	}
	g := e.guarded[r.Op]
	if len(g.guards) == 0 {
		return sdk.Response{}, false, nil
	}
	in, _ := ctx.Value(guardInputKey{}).(guardInput)
	ctx, cancel := context.WithTimeout(ctx, k.timeoutDur())
	defer cancel()
	defer func() {
		if p := recover(); p != nil {
			k.log.ErrorContext(ctx, "guard panicked", "feature", r.Feature, "op", r.Op, "panic", p, "stack", string(debug.Stack()))
			res, refused, done = sdk.Fail(500, "internal", "internal error"), true, nil
		}
	}()
	now := k.now()
	for i, check := range g.guards {
		req := sdk.GuardRequest{Feature: r.Feature, Op: r.Op, Headers: subset(in.all.Get, g.sees[i]),
			Body: r.Body, RemoteAddr: in.remote, Path: in.path, Query: in.query, Caller: r.Caller, Time: now}
		if err := check.run(ctx, req); err != nil {
			k.log.DebugContext(ctx, "guard refused the request", "feature", r.Feature, "op", r.Op,
				"guard", op.Guards[i].Spec().Kind, "reason", err.Error())
			return sdk.Fail(401, "guard_failed", "the request could not be verified"), true, nil
		}
	}
	for _, guard := range op.Guards {
		if guard.Spec().Kind == "signed_url" {
			return k.reserveCallback(ctx, r, in.query)
		}
	}
	return sdk.Response{}, false, nil
}

// reserveCallback makes the signed URL of this request work once. The URL has
// passed its guard, so its query holds a valid ID and expiry.
func (k *Kernel) reserveCallback(ctx context.Context, r sdk.Request, query string) (sdk.Response, bool, func(int)) {
	id, expires, err := sdk.ParseCallbackQuery(query)
	if err != nil { // cannot happen after the guard passed; refuse in the same way as the guard
		return sdk.Fail(401, "guard_failed", "the request could not be verified"), true, nil
	}
	key := r.Feature + "/" + r.Op + "/" + id
	lease := k.timeoutDur() + 5*time.Second
	state, err := k.replay.Begin(ctx, key, lease, expires)
	if err != nil {
		k.log.ErrorContext(ctx, "callback replay store failed; refusing the callback so that the sender retries", "feature", r.Feature, "op", r.Op, "err", err)
		return sdk.Fail(503, "callback_unavailable", "the callback could not be checked; try again"), true, nil
	}
	switch state {
	case ReplayDone:
		return sdk.Fail(409, "already_handled", "this callback was handled already"), true, nil
	case ReplayInFlight:
		return sdk.Fail(409, "callback_in_progress", "this callback is being handled now"), true, nil
	}
	return sdk.Response{}, false, func(status int) {
		// The request may be over (cancelled): finish with a context of its own.
		fctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := k.replay.Finish(fctx, key, expires, status < 400); err != nil {
			k.log.Error("callback replay store did not record the result", "feature", r.Feature, "op", r.Op, "err", err)
		}
	}
}
