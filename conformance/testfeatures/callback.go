// conformance/testfeatures/callback.go

package testfeatures

import (
	"context"

	"github.com/gopcorn/kernel/sdk"
)

// CallbackSecretEnv names the environment variable that holds the secret of
// Callback's signed URL guard, and CallbackSecret is the value that the suite
// sets for it. Run sets it before the kernels are built.
const (
	CallbackSecretEnv = "CONFORMANCE_CALLBACK_SECRET"
	CallbackSecret    = "conformance-callback-secret-0123456789"
)

// Callback has one operation for a sender that cannot sign.
//
//	result (Public, marked as a callback, guard: a signed URL) answers 204
//
// A URL for it works once: the second call of a handled URL is 409.
func Callback() sdk.Feature {
	return base{"callbacks", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "result", Access: sdk.Public, Callback: true,
			Guards: []sdk.Guard{sdk.SignedURL(CallbackSecretEnv)},
			Handle: func(context.Context, sdk.Request) sdk.Response { return sdk.Response{Status: 204} }})
		return nil
	}}
}
