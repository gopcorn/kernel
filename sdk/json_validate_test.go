// sdk/json_validate_test.go

package sdk_test

import (
	"context"
	"errors"
	"testing"

	"github.com/gopcorn/kernel/sdk"
)

type plainReq struct{ ID string }

func (r *plainReq) Validate() error {
	if r.ID == "" {
		return errors.New("id is required")
	}
	return nil
}

type statusReq struct{ ID string }

func (r *statusReq) Validate() error {
	if r.ID == "" {
		return sdk.Err(400, "missing_id", "id is required")
	}
	return nil
}

func TestValidateErrors(t *testing.T) {
	ctx := context.Background()
	plain := sdk.JSON(func(ctx context.Context, r sdk.Request, in plainReq) (struct{}, error) { return struct{}{}, nil })
	withStatus := sdk.JSON(func(ctx context.Context, r sdk.Request, in statusReq) (struct{}, error) { return struct{}{}, nil })

	cases := []struct {
		name string
		h    sdk.Handler
		want string
		code int
	}{
		{"a plain error is 422", plain, `{"error":{"code":"invalid_request","message":"id is required"}}`, 422},
		{"an sdk.Err keeps its status, code and message", withStatus, `{"error":{"code":"missing_id","message":"id is required"}}`, 400},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := c.h(ctx, sdk.Request{Body: []byte(`{}`)})
			if res.Status != c.code || string(res.Body) != c.want {
				t.Fatalf("got %d %s, want %d %s", res.Status, res.Body, c.code, c.want)
			}
		})
	}
}
