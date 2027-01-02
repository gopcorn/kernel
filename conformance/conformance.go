// conformance/conformance.go

// Package conformance is a test suite any kernel must pass. It talks to the
// kernel only over HTTP, so it knows nothing about how the kernel is built.
package conformance

import (
	"net/http"
	"testing"
	"time"

	"github.com/gopcorn/kernel/conformance/testfeatures"
	"github.com/gopcorn/kernel/sdk"
)

// The suite tells you how to configure the kernel it tests. The values are
// small on purpose so the tests run fast.
const (
	Timeout    = 100 * time.Millisecond
	MaxBody    = 1024                      // bytes
	AdminToken = "conformance-admin-token" // #nosec G101 -- a token for tests only
)

// Factory builds a kernel that has loaded exactly the given features, is
// configured with the constants above and uses Authenticate, and returns its
// HTTP handler.
type Factory func(t *testing.T, features ...sdk.Feature) http.Handler

// Authenticate is the sign-in the test kernel must use: the X-Test-Caller
// header says who is calling. "user", "support" (a user holding the scope
// echo:shout) and "operator" (no scopes) are the only valid values; anything
// else is anonymous.
func Authenticate(r *http.Request) sdk.Caller {
	switch r.Header.Get("X-Test-Caller") {
	case "user":
		return sdk.Caller{Kind: sdk.EndUser, Subject: "u1"}
	case "support":
		return sdk.Caller{Kind: sdk.EndUser, Subject: "u2", Scopes: sdk.Scopes(testfeatures.ShoutScope)}
	case "operator":
		return sdk.Caller{Kind: sdk.Operator, Subject: "o1"}
	}
	return sdk.Caller{}
}

// all is every test feature, so one kernel serves every case.
func all() []sdk.Feature {
	return []sdk.Feature{
		testfeatures.Echo(), testfeatures.Panic(), testfeatures.Slow(),
		testfeatures.Secret(), testfeatures.Relay(), testfeatures.Counter(), testfeatures.Hook(), testfeatures.Callback(), testfeatures.Ticker(),
	}
}

// Run runs every conformance case against kernels built by newKernel.
func Run(t *testing.T, newKernel Factory) {
	// The secret of the signed URL guard of the Callback feature. The kernel
	// reads it from the environment when it loads the feature.
	t.Setenv(testfeatures.CallbackSecretEnv, testfeatures.CallbackSecret)
	cases := []struct {
		name string
		run  func(t *testing.T, c *client)
	}{
		{"unknown feature is 404", unknownFeature},
		{"unknown operation is 404", unknownOp},
		{"internal operation is 404 from outside", internalFromOutside},
		{"internal operation works through another feature", internalThroughFeature},
		{"access levels", accessLevels},
		{"required scopes", requiredScopes},
		{"required scopes are not checked between features", scopesBetweenFeatures},
		{"the catalog lists required scopes", catalogRequires},
		{"only listed headers reach an operation", listedHeaders},
		{"a failing guard is 401", guardRefuses},
		{"a guard cannot sign anyone in", guardGrantsNothing},
		{"a signed callback URL works once", callbackWorksOnce},
		{"a forged or changed callback URL is 401", callbackForged},
		{"an expired callback URL is 401", callbackExpired},
		{"guards do not run between features", guardsBetweenFeatures},
		{"the caller reaches the handler", callerReachesHandler},
		{"oversized body is 413", bodyTooLarge},
		{"slow handler is 504", slowHandler},
		{"panic is 500 and the kernel keeps serving", panicHandler},
		{"a feature switched off is 503 and on again works", flagging},
		{"admin API needs the token", adminToken},
		{"state survives between calls", stateful},
		{"a runner starts, restarts after an error and follows the feature switch", runnerLifecycle},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// A fresh kernel per case, so cases cannot affect each other.
			tc.run(t, newClient(t, newKernel(t, all()...)))
		})
	}
}
