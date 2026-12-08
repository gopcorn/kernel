package sdktest_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/gopcorn/kernel/sdk"
	"github.com/gopcorn/kernel/sdk/sdktest"
)

type hookFeature struct{}

func (hookFeature) Name() string { return "hook" }
func (hookFeature) Init(h sdk.Host) error {
	h.Handle(sdk.Op{Name: "in", Access: sdk.Public,
		Guards: []sdk.Guard{sdk.HMACSHA256("X-Signature", "SDKTEST_HOOK_SECRET", sdk.HMACOptions{})},
		Handle: func(context.Context, sdk.Request) sdk.Response { return sdk.Response{Status: 204} }})
	return nil
}

func TestRunGuards(t *testing.T) {
	t.Setenv("SDKTEST_HOOK_SECRET", "a-secret-of-some-length")
	h := sdktest.New(t, hookFeature{})
	body := []byte(`{"ok":true}`)
	m := hmac.New(sha256.New, []byte("a-secret-of-some-length"))
	m.Write(body)
	good := sdk.GuardRequest{Body: body, Headers: sdk.Headers{"X-Signature": hex.EncodeToString(m.Sum(nil))}}
	if err := h.RunGuards(context.Background(), "in", good); err != nil {
		t.Fatal(err)
	}
	bad := good
	bad.Body = []byte(`{"ok":false}`)
	if err := h.RunGuards(context.Background(), "in", bad); err == nil {
		t.Fatal("a changed body must fail the signature")
	}
}
