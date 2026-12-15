package client

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// Finding 4: on a kernel that does not enforce Requires, Headers or Guards,
// a feature that uses them must not start.
func TestCheckEnforced(t *testing.T) {
	ok := func(context.Context, sdk.Request) sdk.Response { return sdk.Response{} }
	plain := map[string]sdk.Op{"a": {Name: "a", Access: sdk.Public, Handle: ok}}
	scoped := map[string]sdk.Op{"refund": {Name: "refund", Access: sdk.User, Requires: []string{"p:r"}, Handle: ok}}
	guarded := map[string]sdk.Op{"hook": {Name: "hook", Access: sdk.Public, Guards: []sdk.Guard{sdk.AllowIPs("10.0.0.0/8")}, Handle: ok}}
	headers := map[string]sdk.Op{"h": {Name: "h", Access: sdk.Public, Headers: []string{"X-A"}, Handle: ok}}

	if err := checkEnforced("f", plain, nil); err != nil {
		t.Fatalf("plain ops run on an old kernel: %v", err)
	}
	for name, ops := range map[string]map[string]sdk.Op{"requires": scoped, "guards": guarded, "headers": headers} {
		if err := checkEnforced("f", ops, nil); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s on an old kernel: err = %v", name, err)
		}
		if err := checkEnforced("f", ops, []string{"requires", "headers", "guards"}); err != nil {
			t.Errorf("%s on a new kernel: %v", name, err)
		}
	}
}

// Finding 7: the HMAC window is sent in milliseconds, so 1.5s stays 1.5s.
func TestGuardSpecsSendWindowInMillis(t *testing.T) {
	g := sdk.HMACSHA256("X-Sig", "S", sdk.HMACOptions{TimestampHeader: "X-Ts", Window: 1500 * time.Millisecond})
	if got := guardSpecs([]sdk.Guard{g})[0].GetWindowMillis(); got != 1500 {
		t.Fatalf("window_millis = %d", got)
	}
}

// A SignedURL guard needs a kernel that checks it. A kernel of the first 1.0
// release lists "guards" but does not know the kind: the features process must
// refuse to start, not run the operation with nobody checking the URL.
func TestSignedURLNeedsAKernelThatEnforcesIt(t *testing.T) {
	ok := func(context.Context, sdk.Request) sdk.Response { return sdk.Response{} }
	ops := map[string]sdk.Op{"cb": {Name: "cb", Access: sdk.Public, Callback: true, Guards: []sdk.Guard{sdk.SignedURL("CB_SECRET")}, Handle: ok}}
	if err := checkEnforced("f", ops, []string{"requires", "headers", "guards"}); err == nil || !strings.Contains(err.Error(), "signed_url") {
		t.Fatalf("an older kernel: err = %v", err)
	}
	if err := checkEnforced("f", ops, []string{"requires", "headers", "guards", "signed_url"}); err != nil {
		t.Fatalf("a kernel that enforces it: %v", err)
	}
}
