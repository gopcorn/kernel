// kernel/kernel_test.go

package kernel

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gopcorn/kernel/sdk"
)

func TestDuplicateOperationStopsStartup(t *testing.T) {
	k := New(WithLogger(quiet))
	err := k.Use(fakeFeature{"dup", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "ping", Access: sdk.Public, Handle: ok})
		h.Handle(sdk.Op{Name: "ping", Access: sdk.Public, Handle: ok})
		return nil
	}})
	if err == nil || !strings.Contains(err.Error(), "dup") || !strings.Contains(err.Error(), "ping") {
		t.Fatalf("err = %v, want a message naming the feature and the operation", err)
	}
}

func TestInitErrorIsWrappedWithTheFeatureName(t *testing.T) {
	k := New(WithLogger(quiet))
	boom := errors.New("boom")
	err := k.Use(fakeFeature{"bad", func(sdk.Host) error { return boom }})
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "bad") {
		t.Fatalf("err = %v, want boom wrapped with the feature name", err)
	}
}

func TestFeatureCallsFeature(t *testing.T) {
	k := New(WithLogger(quiet))
	var seen sdk.Caller
	k.add("secret", sdk.Op{Name: "ping", Access: sdk.Internal,
		Handle: func(_ context.Context, r sdk.Request) sdk.Response {
			seen = r.Caller
			return sdk.Response{Status: 200, Body: []byte("pong")}
		}})
	err := k.Use(fakeFeature{"relay", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "ping", Access: sdk.Public,
			Handle: func(ctx context.Context, _ sdk.Request) sdk.Response {
				res, err := h.Call(ctx, "secret", "ping", "", nil)
				if err != nil {
					return sdk.Fail(500, "internal", err.Error())
				}
				return res
			}})
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}

	got := k.Dispatch(context.Background(), sdk.Request{Feature: "relay", Op: "ping"})
	if got.Status != 200 || string(got.Body) != "pong" {
		t.Fatalf("got %d %s", got.Status, got.Body)
	}
	if seen.Kind != sdk.FromFeature || seen.Feature != "relay" {
		t.Fatalf("secret saw caller %+v, want FromFeature relay", seen)
	}
}

func TestInternalOperationFromOutsideIs404(t *testing.T) {
	k := New(WithLogger(quiet))
	k.add("secret", sdk.Op{Name: "ping", Access: sdk.Internal, Handle: ok})
	got := k.Dispatch(context.Background(), sdk.Request{
		Feature: "secret", Op: "ping", Caller: sdk.Caller{Kind: sdk.EndUser},
	})
	if got.Status != 404 {
		t.Fatalf("status = %d, want 404", got.Status)
	}
}

func TestEventHandlerDoesNotRunWhileOff(t *testing.T) {
	k := New(WithLogger(quiet))
	ran := 0
	err := k.Use(fakeFeature{"listener", func(h sdk.Host) error {
		h.Bus().Subscribe("t", func(context.Context, sdk.Event) error { ran++; return nil })
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	on := true
	k.enabled = func(string) bool { return on }

	_ = k.bus.Publish(context.Background(), sdk.Event{Topic: "t"})
	on = false
	_ = k.bus.Publish(context.Background(), sdk.Event{Topic: "t"})
	if ran != 1 {
		t.Fatalf("handler ran %d times, want 1 (not while off)", ran)
	}
}

func TestUseAfterStartIsRefused(t *testing.T) {
	k := New(WithLogger(quiet))
	if err := k.Start(); err != nil {
		t.Fatal(err)
	}
	if err := k.Use(fakeFeature{"late", func(sdk.Host) error { return nil }}); err == nil {
		t.Fatal("Use after Start must fail")
	}
}
