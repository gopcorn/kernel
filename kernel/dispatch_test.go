// kernel/dispatch_test.go

package kernel

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

func ok(context.Context, sdk.Request) sdk.Response {
	return sdk.Response{Body: []byte("ok")} // Status left at 0 on purpose: Dispatch defaults it
}

// quiet keeps the expected panic's log lines out of the test output.
var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestDispatch(t *testing.T) {
	user := sdk.Caller{Kind: sdk.EndUser, Subject: "u1"}
	staff := sdk.Caller{Kind: sdk.Operator, Subject: "o1"}
	anon := sdk.Caller{}
	feat := sdk.Caller{Kind: sdk.FromFeature, Feature: "other"}

	tests := []struct {
		name    string
		req     sdk.Request
		off     bool // switch the feature off
		maxBody int  // 0 keeps the default
		want    int
	}{
		{"unknown feature", sdk.Request{Feature: "nope", Op: "x", Caller: user}, false, 0, 404},
		{"unknown op", sdk.Request{Feature: "f", Op: "nope", Caller: user}, false, 0, 404},
		{"internal op from outside", sdk.Request{Feature: "f", Op: "internal", Caller: staff}, false, 0, 404},
		{"internal op from a feature", sdk.Request{Feature: "f", Op: "internal", Caller: feat}, false, 0, 200},
		{"switched off", sdk.Request{Feature: "f", Op: "public", Caller: user}, true, 0, 503},
		{"anonymous on a user op", sdk.Request{Feature: "f", Op: "user", Caller: anon}, false, 0, 401},
		{"end user on an admin op", sdk.Request{Feature: "f", Op: "admin", Caller: user}, false, 0, 403},
		{"operator on an admin op", sdk.Request{Feature: "f", Op: "admin", Caller: staff}, false, 0, 200},
		{"body too large", sdk.Request{Feature: "f", Op: "public", Caller: anon, Body: make([]byte, 11)}, false, 10, 413},
		{"panic becomes 500", sdk.Request{Feature: "f", Op: "panic", Caller: anon}, false, 0, 500},
		{"timeout becomes 504", sdk.Request{Feature: "f", Op: "slow", Caller: anon}, false, 0, 504},
		{"zero status becomes 200", sdk.Request{Feature: "f", Op: "public", Caller: anon}, false, 0, 200},

		// Order of checks: when two checks would both fail, the earlier one wins.
		{"off beats unauthorised", sdk.Request{Feature: "f", Op: "admin", Caller: anon}, true, 0, 503},
		{"unauthorised beats too large", sdk.Request{Feature: "f", Op: "admin", Caller: anon, Body: make([]byte, 11)}, false, 10, 401},
		{"unknown op beats off", sdk.Request{Feature: "f", Op: "nope", Caller: anon}, true, 0, 404},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// One Kernel per case, so nothing leaks from one case to the next.
			opts := []Option{WithTimeout(50 * time.Millisecond), WithLogger(quiet)}
			if tc.maxBody > 0 {
				opts = append(opts, WithMaxBody(tc.maxBody))
			}
			k := New(opts...)
			k.add("f",
				sdk.Op{Name: "public", Access: sdk.Public, Handle: ok},
				sdk.Op{Name: "user", Access: sdk.User, Handle: ok},
				sdk.Op{Name: "admin", Access: sdk.Admin, Handle: ok},
				sdk.Op{Name: "internal", Access: sdk.Internal, Handle: ok},
				sdk.Op{Name: "panic", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response {
					panic("boom")
				}},
				sdk.Op{Name: "slow", Access: sdk.Public, Handle: func(ctx context.Context, _ sdk.Request) sdk.Response {
					<-ctx.Done()
					return sdk.Response{Status: 200}
				}},
			)
			if tc.off {
				k.enabled = func(string) bool { return false }
			}
			got := k.Dispatch(context.Background(), tc.req)
			if got.Status != tc.want {
				t.Fatalf("status = %d, want %d (body %s)", got.Status, tc.want, got.Body)
			}
		})
	}
}

func TestPanicDoesNotStopTheNextCall(t *testing.T) {
	k := New(WithLogger(quiet))
	k.add("f",
		sdk.Op{Name: "panic", Access: sdk.Public, Handle: func(context.Context, sdk.Request) sdk.Response { panic("boom") }},
		sdk.Op{Name: "ok", Access: sdk.Public, Handle: ok},
	)
	if got := k.Dispatch(context.Background(), sdk.Request{Feature: "f", Op: "panic"}); got.Status != 500 {
		t.Fatalf("panic status = %d, want 500", got.Status)
	}
	if got := k.Dispatch(context.Background(), sdk.Request{Feature: "f", Op: "ok"}); got.Status != 200 {
		t.Fatalf("next call status = %d, want 200", got.Status)
	}
}

func TestAuthorizeAllCombinations(t *testing.T) {
	kinds := []sdk.CallerKind{sdk.Anonymous, sdk.EndUser, sdk.Operator, sdk.FromFeature}
	levels := []sdk.Access{sdk.Public, sdk.User, sdk.Admin, sdk.Internal, sdk.Access(0)}
	// want[level][kind]
	want := [][]int{
		/* Public   */ {0, 0, 0, 0},
		/* User     */ {401, 0, 0, 0},
		/* Admin    */ {401, 403, 0, 0},
		/* Internal */ {403, 403, 403, 0},
		/* zero     */ {403, 403, 403, 403},
	}
	for li, a := range levels {
		for ki, kind := range kinds {
			if got := authorize(a, sdk.Caller{Kind: kind}); got != want[li][ki] {
				t.Errorf("authorize(%v, kind %d) = %d, want %d", a, kind, got, want[li][ki])
			}
		}
	}
}
