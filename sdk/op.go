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
	Request  any
	Response any
	Handle   Handler
}
