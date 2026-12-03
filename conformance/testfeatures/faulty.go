// conformance/testfeatures/faulty.go

package testfeatures

import (
	"context"

	"github.com/gopcorn/kernel/sdk"
)

// Panic has one Public operation, "boom", that panics. A kernel must turn
// that into a 500 and keep serving.
func Panic() sdk.Feature {
	return base{"panic", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "boom", Access: sdk.Public,
			Handle: func(context.Context, sdk.Request) sdk.Response { panic("boom") }})
		return nil
	}}
}

// Slow has one Public operation, "wait", that blocks until its context ends.
// A kernel with a timeout must answer 504.
func Slow() sdk.Feature {
	return base{"slow", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "wait", Access: sdk.Public,
			Handle: func(ctx context.Context, _ sdk.Request) sdk.Response {
				<-ctx.Done()
				return sdk.Response{Status: 200}
			}})
		return nil
	}}
}
