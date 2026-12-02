// kernel/dispatch.go

package kernel

import (
	"context"
	"errors"
	"runtime/debug"
	"time" // NEW

	"github.com/gopcorn/kernel/sdk"
)

// Dispatch is the one function every call goes through. It runs the checks
// in dispatch and records how the call went.
func (k *Kernel) Dispatch(ctx context.Context, r sdk.Request) sdk.Response {
	start := time.Now()
	res := k.dispatch(ctx, r)
	k.metrics.record(k.metricKey(r), res.Status, time.Since(start))
	return res
}

// dispatch holds the checks. Their order is part of the contract: change it
// and the tests must fail.
func (k *Kernel) dispatch(ctx context.Context, r sdk.Request) (res sdk.Response) {
	// 1. The feature exists.
	e := k.features[r.Feature]
	if e == nil {
		return sdk.Fail(404, "unknown_feature", r.Feature)
	}

	// 2. The operation exists, and an Internal one is called by a feature.
	op, ok := e.ops[r.Op]
	if !ok || (op.Access == sdk.Internal && r.Caller.Kind != sdk.FromFeature) {
		return sdk.Fail(404, "unknown_op", r.Op)
	}

	// 3. The feature is switched on.
	if !k.enabled(r.Feature) {
		return sdk.Fail(503, "feature_disabled", r.Feature)
	}

	// 4. The caller is allowed.
	switch authorize(op.Access, r.Caller) {
	case 401:
		return sdk.Fail(401, "unauthorized", "sign in first")
	case 403:
		return sdk.Fail(403, "forbidden", "you may not call this operation")
	}

	// 5. The body is within the size limit.
	if len(r.Body) > k.maxBody {
		return sdk.Fail(413, "too_large", "request body exceeds the limit")
	}

	// 6. Run the handler with a timeout and panic recovery.
	ctx, cancel := context.WithTimeout(ctx, k.timeout)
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
