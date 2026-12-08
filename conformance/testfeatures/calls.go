// conformance/testfeatures/calls.go

package testfeatures

import (
	"context"

	"github.com/gopcorn/kernel/sdk"
)

// Secret has one Internal operation, "ping". Only another feature may call it.
func Secret() sdk.Feature {
	return base{"secret", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "ping", Access: sdk.Internal,
			Handle: func(context.Context, sdk.Request) sdk.Response {
				return sdk.Response{Status: 200, Body: []byte(`{"pong":true}`)}
			}})
		return nil
	}}
}

// Relay has one Public operation, "forward", that calls secret.ping through
// the host and returns what it got. It proves features can call each other.
func Relay() sdk.Feature {
	return base{"relay", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "forward", Access: sdk.Public,
			Handle: func(ctx context.Context, _ sdk.Request) sdk.Response {
				res, err := h.Call(ctx, "secret", "ping", "", nil)
				if err != nil {
					return sdk.Fail(502, "call_failed", err.Error())
				}
				return res
			}})
		// hook calls hook.guarded, which has a guard. Guards do not run for
		// calls from features, so this succeeds without the token.
		h.Handle(sdk.Op{Name: "hook", Access: sdk.Public,
			Handle: func(ctx context.Context, _ sdk.Request) sdk.Response {
				res, err := h.Call(ctx, "hook", "guarded", "", nil)
				if err != nil {
					return sdk.Fail(502, "call_failed", err.Error())
				}
				return res
			}})
		// shout calls echo.shout, which requires a scope. A call from a
		// feature is not checked for scopes, so this succeeds for anyone.
		h.Handle(sdk.Op{Name: "shout", Access: sdk.Public,
			Handle: func(ctx context.Context, _ sdk.Request) sdk.Response {
				res, err := h.Call(ctx, "echo", "shout", "", nil)
				if err != nil {
					return sdk.Fail(502, "call_failed", err.Error())
				}
				return res
			}})
		return nil
	}}
}
