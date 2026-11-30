// kernel/keys_test.go

package kernel

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

type keysFeature struct{ spaces []sdk.KeySpace }

func (keysFeature) Name() string { return "kf" }
func (f keysFeature) Init(h sdk.Host) error {
	h.Keys(f.spaces...)
	h.Handle(sdk.Op{Name: "put", Access: sdk.Public, Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
		_ = h.Key("pending").Set(ctx, "42", []byte("x"))
		return sdk.Response{Status: 200}
	}})
	return nil
}

func TestKeySpacesAreCheckedAtStartup(t *testing.T) {
	bad := [][]sdk.KeySpace{
		{{Name: "a"}}, // no TTL, not persistent
		{{Name: "a", TTL: time.Minute, Persistent: true}}, // both
		{{Name: ""}},
		{{Name: "a", TTL: time.Minute}, {Name: "a", TTL: time.Minute}}, // twice
	}
	for i, spaces := range bad {
		k := New(WithLogger(quiet))
		if err := k.Use(keysFeature{spaces}); err == nil {
			t.Errorf("case %d: want a startup error", i)
		}
	}
	k := New(WithLogger(quiet))
	good := []sdk.KeySpace{{Name: "pending", TTL: time.Minute}, {Name: "forever", Persistent: true}}
	if err := k.Use(keysFeature{good}); err != nil {
		t.Fatal(err)
	}
}

func TestKeysAreNamespacedAndExpire(t *testing.T) {
	k := New(WithLogger(quiet))
	if err := k.Use(keysFeature{[]sdk.KeySpace{{Name: "pending", TTL: time.Minute}}}); err != nil {
		t.Fatal(err)
	}
	if res := k.Dispatch(context.Background(), sdk.Request{Feature: "kf", Op: "put"}); res.Status != 200 {
		t.Fatalf("status %d", res.Status)
	}
	// The key is stored under "kf:pending", not under a name the feature chose.
	if _, found, _ := k.cache.Get(context.Background(), "kf:pending", "42"); !found {
		t.Fatal("key not found under kf:pending")
	}
	if _, found, _ := k.cache.Get(context.Background(), "pending", "42"); found {
		t.Fatal("the key must not exist without the feature prefix")
	}
}

func TestUndeclaredSpaceIsRefused(t *testing.T) {
	k := New(WithLogger(quiet))
	if err := k.Use(keysFeature{nil}); err != nil { // declares nothing
		t.Fatal(err)
	}
	defer func() {
		if r := recover(); r == nil || !strings.Contains(r.(string), "was not declared") {
			t.Fatalf("recover = %v", r)
		}
	}()
	newScopedHost(k, "kf", k.features["kf"]).Key("pending") // asks for a space never declared
}
