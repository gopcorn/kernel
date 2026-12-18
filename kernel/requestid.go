// kernel/requestid.go

package kernel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
)

type requestIDKey struct{}

// RequestID returns the ID of the request being served, or "" outside one.
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

func withRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

func newRequestID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// requestIDHandler adds request_id to every log line written with a context
// that carries one. Features get it for free by logging with InfoContext.
type requestIDHandler struct {
	slog.Handler
	trace func(context.Context) string // the trace id of ctx, or ""; may be nil
}

func (h requestIDHandler) Handle(ctx context.Context, r slog.Record) error {
	if id := RequestID(ctx); id != "" {
		r.AddAttrs(slog.String("request_id", id))
	}
	if h.trace != nil {
		if id := h.trace(ctx); id != "" {
			r.AddAttrs(slog.String("trace_id", id))
		}
	}
	return h.Handler.Handle(ctx, r)
}

// WithAttrs and WithGroup must return our type again, or the wrapper is lost
// as soon as someone calls logger.With(...).
func (h requestIDHandler) WithAttrs(a []slog.Attr) slog.Handler {
	return requestIDHandler{h.Handler.WithAttrs(a), h.trace}
}
func (h requestIDHandler) WithGroup(name string) slog.Handler {
	return requestIDHandler{h.Handler.WithGroup(name), h.trace}
}

// requestIDFor returns the caller's X-Request-ID, or makes one. An over-long
// value is replaced, so a caller cannot flood the logs with it.
func requestIDFor(r *http.Request) string {
	id := r.Header.Get("X-Request-ID")
	if id == "" || len(id) > 64 {
		return newRequestID()
	}
	return id
}
