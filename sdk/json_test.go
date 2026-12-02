// sdk/json_test.go

package sdk_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/memory"
	"github.com/gopcorn/kernel/sdk/sdktest"
)

type addReq struct {
	A, B int
}

// Validate is picked up by sdk.JSON automatically.
func (r addReq) Validate() error {
	if r.A < 0 || r.B < 0 {
		return errors.New("numbers must not be negative")
	}
	return nil
}

type addResp struct {
	Sum int `json:"sum"`
}

// created is a response that picks its own success status.
type created struct{}

func (created) HTTPStatus() int { return 201 }

func TestJSON(t *testing.T) {
	boom := errors.New("database is on fire")

	tests := []struct {
		name       string
		fn         func(ctx context.Context, r sdk.Request, in addReq) (any, error)
		body       string
		wantStatus int
		wantIn     string // a piece that the response body must contain
	}{
		{
			name: "valid body",
			fn: func(_ context.Context, _ sdk.Request, in addReq) (any, error) {
				return addResp{Sum: in.A + in.B}, nil
			},
			body: `{"A":2,"B":3}`, wantStatus: 200, wantIn: `"sum":5`,
		},
		{
			name: "empty body means a zero value",
			fn: func(_ context.Context, _ sdk.Request, in addReq) (any, error) {
				return addResp{Sum: in.A + in.B}, nil
			},
			body: ``, wantStatus: 200, wantIn: `"sum":0`,
		},
		{
			name: "bad body",
			fn: func(context.Context, sdk.Request, addReq) (any, error) {
				t.Fatal("fn must not run when the body cannot be decoded")
				return nil, nil
			},
			body: `{not json`, wantStatus: 400, wantIn: `"bad_request"`,
		},
		{
			name: "failed validation",
			fn: func(context.Context, sdk.Request, addReq) (any, error) {
				t.Fatal("fn must not run when validation fails")
				return nil, nil
			},
			body: `{"A":-1,"B":3}`, wantStatus: 422, wantIn: `"invalid_request"`,
		},
		{
			name: "custom status",
			fn: func(context.Context, sdk.Request, addReq) (any, error) {
				return created{}, nil
			},
			body: `{}`, wantStatus: 201,
		},
		{
			name: "business error keeps its status and code",
			fn: func(context.Context, sdk.Request, addReq) (any, error) {
				return nil, sdk.Err(409, "already_done", "that was already done")
			},
			body: `{}`, wantStatus: 409, wantIn: `"already_done"`,
		},
		{
			name: "unexpected error hides its message",
			fn: func(context.Context, sdk.Request, addReq) (any, error) {
				return nil, boom
			},
			body: `{}`, wantStatus: 500, wantIn: `"internal"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := sdk.JSON(tc.fn)
			res := h(context.Background(), sdk.Request{Body: []byte(tc.body)})
			if res.Status != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", res.Status, tc.wantStatus, res.Body)
			}
			if tc.wantIn != "" && !strings.Contains(string(res.Body), tc.wantIn) {
				t.Fatalf("body %s does not contain %s", res.Body, tc.wantIn)
			}
			if strings.Contains(string(res.Body), boom.Error()) {
				t.Fatalf("the real error leaked to the caller: %s", res.Body)
			}
		})
	}
}

// adder is a small feature used to test the other helpers through sdktest.
type adder struct{}

func (adder) Name() string { return "adder" }

func (adder) Init(h sdk.Host) error {
	h.Handle(sdk.Op{
		Name:   "add",
		Access: sdk.Public,
		Handle: sdk.JSON(func(ctx context.Context, _ sdk.Request, in addReq) (addResp, error) {
			// CallJSON: ask another feature to double the sum.
			out, err := sdk.CallJSON[addResp, addResp](ctx, h, "doubler", "double", "", addResp{Sum: in.A + in.B})
			if err != nil {
				return addResp{}, err
			}
			// PutJSON: remember the last result.
			if err := sdk.PutJSON(ctx, h.Store(), "last", out); err != nil {
				return addResp{}, err
			}
			return out, nil
		}),
	})
	return nil
}

func TestCallJSONAndPutJSON(t *testing.T) {
	ctx := context.Background()
	host := sdktest.New(t, adder{})
	host.Stub("doubler", "double", sdk.JSON(func(_ context.Context, _ sdk.Request, in addResp) (addResp, error) {
		return addResp{Sum: in.Sum * 2}, nil
	}))

	res := host.Do(ctx, "add", sdk.Caller{}, []byte(`{"A":2,"B":3}`))
	if res.Status != 200 || !strings.Contains(string(res.Body), `"sum":10`) {
		t.Fatalf("got %d %s", res.Status, res.Body)
	}
	if len(host.Calls) != 1 || host.Calls[0].Feature != "doubler" {
		t.Fatalf("calls = %+v", host.Calls)
	}
	got, err := sdk.GetJSON[addResp](ctx, host.Store(), "last")
	if err != nil || got.Sum != 10 {
		t.Fatalf("stored = %+v, err = %v", got, err)
	}
}

func TestCallJSONTurnsFailuresIntoErrors(t *testing.T) {
	host := sdktest.New(t, adder{})
	host.Stub("doubler", "double", func(context.Context, sdk.Request) sdk.Response {
		return sdk.Fail(422, "too_big", "too big to double")
	})
	res := host.Do(context.Background(), "add", sdk.Caller{}, []byte(`{"A":1,"B":1}`))
	if res.Status != 422 || !strings.Contains(string(res.Body), `"too_big"`) {
		t.Fatalf("got %d %s", res.Status, res.Body)
	}
}

func TestMissingStubIsAClearFailure(t *testing.T) {
	host := sdktest.New(t, adder{})
	_, err := host.Call(context.Background(), "doubler", "double", "", nil)
	if err == nil || !strings.Contains(err.Error(), "no stub") {
		t.Fatalf("err = %v, want a message naming the missing stub", err)
	}
}

func TestGetJSONPassesNotFoundThrough(t *testing.T) {
	s := memory.NewStore()
	_, err := sdk.GetJSON[addResp](context.Background(), s, "nope")
	if !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestFailBodyShape(t *testing.T) {
	res := sdk.Fail(422, "x", "y")
	var got struct {
		Error struct{ Code, Message string }
	}
	if err := json.Unmarshal(res.Body, &got); err != nil || got.Error.Code != "x" || got.Error.Message != "y" {
		t.Fatalf("body = %s, err = %v", res.Body, err)
	}
}
