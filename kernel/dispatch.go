// kernel/dispatch.go

package kernel

import (
	"context"
	"errors"
	"runtime/debug"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// Dispatch is the one function every call goes through. It runs the checks
// in dispatch and records how the call went.
func (k *Kernel) Dispatch(ctx context.Context, r sdk.Request) sdk.Response {
	start := time.Now()
	key, feature, op := k.metricKey(r)
	ctx, end := k.tracer.Start(ctx, feature, op)
	res := k.dispatch(ctx, r)
	end(res.Status)
	code := ""
	if res.Status >= 400 {
		code = errorCode(res.Body)
	}
	k.metrics.record(key, feature, op, res.Status, time.Since(start), code)
	k.noteCall(r, res.Status, time.Since(start))
	k.noteFailure(ctx, r, feature, op, res, time.Since(start))
	return res
}

// dispatch holds the checks. Their order is part of the contract: change it
// and the tests must fail.
func (k *Kernel) dispatch(ctx context.Context, r sdk.Request) (res sdk.Response) {
	// A call from another feature carries the caller's context, which may hold
	// the outer HTTP request's headers. They belong to that request only.
	if r.Caller.Kind == sdk.FromFeature && ctx.Value(guardInputKey{}) != nil {
		ctx = context.WithValue(ctx, guardInputKey{}, guardInput{})
	}
	// 1. The feature exists.
	e := k.feature(r.Feature)
	if e == nil {
		return sdk.Fail(404, "unknown_feature", r.Feature)
	}

	// 2. The operation exists, and an Internal one is called by a feature.
	op, ok := e.ops[r.Op]
	if !ok || (op.Access == sdk.Internal && r.Caller.Kind != sdk.FromFeature) {
		return sdk.Fail(404, "unknown_op", r.Op)
	}

	// 3. The feature is switched on.
	if !k.enabledFor(r.Feature, r) {
		return sdk.Fail(503, "feature_disabled", r.Feature)
	}

	// 3b. The operation itself is switched on.
	if !k.opEnabled(r.Feature, r.Op) {
		return sdk.Fail(503, "operation_off", r.Feature+"."+r.Op)
	}

	// 4. The caller is allowed. A policy rule can raise the access level.
	access := op.Access
	rule, hasRule := k.ruleFor(r.Feature, r.Op)
	if hasRule && rule.access > access {
		access = rule.access
	}
	switch authorize(access, r.Caller) {
	case 401:
		return sdk.Fail(401, "unauthorized", "sign in first")
	case 403:
		return sdk.Fail(403, "forbidden", "you may not call this operation")
	}
	// 4b. The caller holds every scope the operation requires.
	if scope, missing := missingScope(op, r.Caller); missing {
		return sdk.Fail(403, "missing_scope", "this operation needs the scope "+scope)
	}
	if r.Caller.Kind == sdk.FromFeature && len(op.Requires) > 0 {
		k.noteScopedCall(r.Caller.Feature, r.Feature, r.Op, op.Requires) // the check is skipped: make the call visible
	}
	if hasRule && r.Caller.Kind != sdk.FromFeature { // the policy's scopes, on top of the op's own
		if scope, missing := r.Caller.Scopes.Missing(rule.requires); missing {
			return sdk.Fail(403, "missing_scope", "this operation needs the scope "+scope)
		}
	}

	// 5. The body is within the size limit.
	if len(r.Body) > k.maxBody {
		return sdk.Fail(413, "too_large", "request body exceeds the limit")
	}

	// 5b. The request passes the op's guards (webhook signatures and the like).
	res, refused, done := k.runGuards(ctx, e, op, r)
	if refused {
		return res
	}
	if done != nil { // a signed callback URL: keep it used when the answer is below 400, free it otherwise
		defer func() { done(res.Status) }()
	}

	// 6. Run the handler with a timeout and panic recovery.
	if k.breakers != nil {
		allowed, wait := k.breakers.allow(r.Feature)
		if !allowed {
			_ = wait // the HTTP layer sets Retry-After from the cooldown
			return sdk.Fail(503, "circuit_open", "the feature is failing; try again shortly")
		}
		// From here the request is a real call and its outcome counts.
		defer func() { k.breakers.record(r.Feature, res.Status >= 500) }()
	}

	ctx, cancel := context.WithTimeout(ctx, k.timeoutDur())
	defer cancel()
	defer func() {
		if p := recover(); p != nil {
			k.log.ErrorContext(ctx, "handler panicked", // was k.log.Error(
				"feature", r.Feature, "op", r.Op, "panic", p, "stack", string(debug.Stack()))
			res = sdk.Fail(500, "internal", "internal error")
		}
	}()

	res = k.runHandler(ctx, op, r)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return sdk.Fail(504, "timeout", "the operation took too long")
	}
	if res.Status == 0 {
		res.Status = 200
	}
	return res
}
