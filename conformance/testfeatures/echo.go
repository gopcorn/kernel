// conformance/testfeatures/echo.go

// Package testfeatures holds small features that exist only to test a kernel.
// Each one has a single, easily spotted behaviour.
package testfeatures

import (
	"context"

	"github.com/gopcorn/kernel/sdk"
)

// base lets each test feature say only what is special about it.
type base struct {
	name string
	init func(h sdk.Host) error
}

func (b base) Name() string          { return b.name }
func (b base) Init(h sdk.Host) error { return b.init(h) }

type sayRequest struct {
	Text string `json:"text"`
}
type sayResponse struct {
	Text string `json:"text"`
}
type whoamiResponse struct {
	Subject string `json:"subject"`
	Kind    int    `json:"kind"`
}

// ShoutScope is the scope echo.shout requires.
const ShoutScope = "echo:shout"

// Echo has one operation for each outside access level, and one that needs a scope.
//
//	say    (Public) returns the text it was given
//	whoami (User)   returns who is calling
//	reset  (Admin)  does nothing and succeeds
//	shout  (User, requires echo:shout) does nothing and succeeds
func Echo() sdk.Feature {
	return base{"echo", func(h sdk.Host) error {
		h.Handle(sdk.Op{Name: "say", Access: sdk.Public, Request: sayRequest{}, Response: sayResponse{},
			Handle: sdk.JSON(func(_ context.Context, _ sdk.Request, in sayRequest) (sayResponse, error) {
				return sayResponse{Text: in.Text}, nil
			})})
		h.Handle(sdk.Op{Name: "whoami", Access: sdk.User, Response: whoamiResponse{},
			Handle: sdk.JSON(func(_ context.Context, r sdk.Request, _ struct{}) (whoamiResponse, error) {
				return whoamiResponse{Subject: r.Caller.Subject, Kind: int(r.Caller.Kind)}, nil
			})})
		h.Handle(sdk.Op{Name: "reset", Access: sdk.Admin,
			Handle: func(context.Context, sdk.Request) sdk.Response { return sdk.Response{Status: 204} }})
		h.Handle(sdk.Op{Name: "shout", Access: sdk.User, Requires: []string{ShoutScope},
			Handle: func(context.Context, sdk.Request) sdk.Response { return sdk.Response{Status: 204} }})
		return nil
	}}
}
