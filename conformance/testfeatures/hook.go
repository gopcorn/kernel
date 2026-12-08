// conformance/testfeatures/hook.go

package testfeatures

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/gopcorn/kernel/sdk"
)

// HookToken is the value Hook's guard accepts in the X-Hook-Token header.
const HookToken = "letmein"

// Hook has operations for request headers and guards.
//
//	headers (Public, lists X-Visible) returns the headers that reached it
//	guarded (Public, guard: X-Hook-Token must be HookToken) succeeds
//	member  (User, the same guard) returns who is calling
func Hook() sdk.Feature {
	tokenGuard := sdk.Custom([]string{"X-Hook-Token"}, func(_ context.Context, r sdk.GuardRequest) error {
		if r.Headers.Get("X-Hook-Token") != HookToken {
			return errors.New("wrong token")
		}
		return nil
	})
	return base{"hook", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "headers", Access: sdk.Public, Headers: []string{"X-Visible"},
			Handle: func(_ context.Context, r sdk.Request) sdk.Response {
				b, _ := json.Marshal(r.Headers)
				return sdk.Response{Status: 200, Body: b}
			}})
		h.Handle(sdk.Op{Name: "guarded", Access: sdk.Public, Guards: []sdk.Guard{tokenGuard},
			Handle: func(context.Context, sdk.Request) sdk.Response { return sdk.Response{Status: 204} }})
		h.Handle(sdk.Op{Name: "member", Access: sdk.User, Guards: []sdk.Guard{tokenGuard},
			Handle: sdk.JSON(func(_ context.Context, r sdk.Request, _ struct{}) (whoamiResponse, error) {
				return whoamiResponse{Subject: r.Caller.Subject, Kind: int(r.Caller.Kind)}, nil
			})})
		return nil
	}}
}
