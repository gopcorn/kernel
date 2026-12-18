// conformance/testfeatures/flow.go

package testfeatures

import (
	"context"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// Flow declares the workflow "flow.greet": it calls echo.say with its input
// as a step, waits for the signal "go", and returns what echo said.
//
//	start  (Public) starts the workflow; the body is its id, and its input is {"text":"hello <id>"}.
//	         Answers "started", or "exists" when the id was used before.
//	signal (Public) sends the signal "go" to the workflow whose id is the body.
//	         Answers "sent", or 404 when there is none.
func Flow() sdk.Feature {
	return base{"flow", func(h sdk.Host) error {
		h.Workflow(sdk.Workflow{
			Name: "flow.greet",
			Run: func(w sdk.WorkflowContext, in []byte) ([]byte, error) {
				out, err := w.Call("echo", "say", in)
				if err != nil {
					return nil, err
				}
				if _, ok := w.WaitSignal("go", time.Hour); !ok {
					return nil, sdk.Err(408, "timeout", "no go")
				}
				return out, nil
			},
		})
		h.Handle(sdk.Op{Name: "start", Access: sdk.Public,
			Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
				id := string(r.Body)
				started, err := h.Workflows().Start(ctx, "flow.greet", id, []byte(`{"text":"hello `+id+`"}`))
				if err != nil {
					return sdk.Fail(500, "internal", err.Error())
				}
				if !started {
					return sdk.Response{Status: 200, Body: []byte("exists")}
				}
				return sdk.Response{Status: 200, Body: []byte("started")}
			}})
		h.Handle(sdk.Op{Name: "signal", Access: sdk.Public,
			Handle: func(ctx context.Context, r sdk.Request) sdk.Response {
				if err := h.Workflows().Signal(ctx, string(r.Body), "go", nil); err != nil {
					if err == sdk.ErrWorkflowNotFound {
						return sdk.Fail(404, "not_found", "no such workflow")
					}
					return sdk.Fail(500, "internal", err.Error())
				}
				return sdk.Response{Status: 200, Body: []byte("sent")}
			}})
		return nil
	}}
}
