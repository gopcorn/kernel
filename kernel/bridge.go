// kernel/bridge.go

package kernel

import (
	"context"
	"net/http"

	"github.com/gopcorn/kernel/sdk"
)

// Bridge is what the ready-made kernel (cmd/kernel) needs to carry a call to a
// features process over the socket: the trace and the forwarded headers. Get
// it with Kernel.Bridge. Your own program does not need it.
//
// Bridge is not part of the compatibility promise of the kernel module: it may
// change in a minor version, together with the socket protocol.
type Bridge struct{ k *Kernel }

// Bridge returns the helpers for the socket.
func (k *Kernel) Bridge() Bridge { return Bridge{k} }

// TracingOn says whether a tracer was set, so that a kernel without tracing does no trace work for each call.
func (b Bridge) TracingOn() bool { return b.k.tracingOn() }

// InjectTrace writes the current trace into h (the "traceparent" header).
func (b Bridge) InjectTrace(ctx context.Context, h http.Header) { b.k.injectTrace(ctx, h) }

// ExtractTrace reads a trace from h into ctx, so that the spans of a call that came over the socket join the trace of the caller.
func (b Bridge) ExtractTrace(ctx context.Context, h http.Header) context.Context {
	return b.k.extractTrace(ctx, h)
}

// ForwardedRequest returns the headers that the current operation's handler and
// custom guards may read, and the address of the connection. Headers that only a
// built-in guard reads are never included, and a call from another feature gets nothing.
func (Bridge) ForwardedRequest(ctx context.Context) (sdk.Headers, string) {
	return forwardedRequest(ctx)
}
