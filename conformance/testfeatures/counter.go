// conformance/testfeatures/counter.go

package testfeatures

import (
	"context"
	"errors"

	"github.com/gopcorn/kernel/sdk"
)

type bumpResponse struct {
	N int `json:"n"`
}

// Counter has one Public operation, "bump". Each call adds one to a number it
// keeps in the store and returns the new value: 1, 2, 3, and so on.
func Counter() sdk.Feature {
	return base{"counter", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "bump", Access: sdk.Public, Response: bumpResponse{},
			Handle: sdk.JSON(func(ctx context.Context, _ sdk.Request, _ struct{}) (bumpResponse, error) {
				var out bumpResponse
				err := h.Store().InTx(ctx, func(tx sdk.Tx) error {
					cur, err := sdk.GetJSON[bumpResponse](ctx, tx, "n")
					if err != nil && !errors.Is(err, sdk.ErrNotFound) {
						return err
					}
					out.N = cur.N + 1
					return sdk.PutJSON(ctx, tx, "n", out)
				})
				return out, err
			})})
		return nil
	}}
}
