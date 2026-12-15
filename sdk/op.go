// sdk/op.go : an operation that a feature can do.
package sdk

import "context"

// Handler runs one operation.
// It receives the request and returns a response.
type Handler func(ctx context.Context, req Request) Response

// Op describes one operation that a feature offers
type Op struct {
	Name   string
	Access Access
	// Requires lists scopes the caller must hold, all of them, on top of
	// Access. A caller without one gets 403 missing_scope. It is allowed only
	// with Access User or Admin; an operator is not exempt. Calls from other
	// features are not checked, as they are not checked for Access either.
	// Each name must pass ValidScope, or startup fails.
	Requires []string
	// Headers lists request headers the handler may read through
	// Request.Headers. No other header reaches a feature, and headers that
	// carry sign-in credentials (Authorization, Cookie) cannot be listed.
	Headers []string
	// Guards check the request's own credential, such as a webhook
	// signature, after Access and Requires and before the handler. All must
	// pass, or the answer is 401 guard_failed. They can only refuse. They do
	// not run for calls from other features, and not on Internal operations.
	Guards []Guard
	// Callback marks an operation that another system calls on its own, such
	// as a payment provider reporting a result. Startup stops unless it has a
	// guard that authenticates the sender: HMACSHA256, SignedURL or Custom. An
	// address list (AllowIPs) or a shared key (StaticKey) alone is not enough.
	// The mark is optional today, so existing operations are unaffected; it
	// will be required in the next major version for operations that have no
	// Access check. Not allowed on an Internal operation.
	Callback bool
	// Request and Response are example values, such as an empty struct. The
	// kernel reads their fields (with the json tags) to describe the operation in
	// the catalog. They are not used to check a call. Nil means "not described".
	Request  any
	Response any
	Handle   Handler
}
