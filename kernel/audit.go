// kernel/audit.go

package kernel

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// AuditEvent records one security-relevant action: who did what, to what, and
// whether it worked. It never holds a token or a request body.
type AuditEvent struct {
	Time  time.Time
	Actor string // the admin token's Name, or "" when nobody could be identified
	// OnBehalfOf is the person for whom a dashboard made the call. Only a token
	// with the scope "actor:assert" can set it, with the header X-Admin-Actor.
	OnBehalfOf string
	Action     string // "flag.set", "admin.denied"
	Feature    string
	Outcome    string // "ok", "error", "unauthenticated", "forbidden"
	RequestID  string
	Remote     string // the caller's address
	Detail     map[string]string
}

// AuditSink receives audit events. Record must not block for long.
type AuditSink interface {
	Record(ctx context.Context, e AuditEvent)
}

// WithAuditSink sends audit events somewhere durable. The default writes them
// to the kernel's logger with audit=true, so they can be routed separately.
func WithAuditSink(s AuditSink) Option { return func(k *Kernel) { k.auditSink = s } }

// logAudit is the default sink.
type logAudit struct{ log *slog.Logger }

func (l logAudit) Record(ctx context.Context, e AuditEvent) {
	attrs := []any{
		"audit", true, "actor", e.Actor, "action", e.Action, "feature", e.Feature,
		"outcome", e.Outcome, "remote", e.Remote,
	}
	if e.OnBehalfOf != "" {
		attrs = append(attrs, "on_behalf_of", e.OnBehalfOf)
	}
	for k, v := range e.Detail {
		attrs = append(attrs, "detail_"+k, v)
	}
	l.log.InfoContext(ctx, "audit", attrs...)
}

// audit fills in what the kernel knows (time, request ID, remote address) and
// sends the event to the sink.
func (k *Kernel) audit(ctx context.Context, r *http.Request, e AuditEvent) {
	e.Time = k.now()
	e.RequestID = RequestID(ctx)
	if r != nil {
		e.Remote = k.clientIP(r)
	}
	if e.Actor == "" {
		if who, ok := adminFrom(ctx); ok {
			e.Actor = who.Name
		}
	}
	if e.OnBehalfOf == "" {
		e.OnBehalfOf = actorFrom(ctx)
	}
	k.recent.add(e)
	k.stream.publish("audit", auditToJSON(e))
	if e.Action == "admin.denied" && e.Outcome == "unauthenticated" {
		k.noteFailedAdmin(e.Time)
	}
	sink := k.auditSink
	if sink == nil {
		sink = logAudit{k.log}
	}
	sink.Record(ctx, e)
}

// remoteHost is the address the TCP connection came from. Behind a proxy that
// is the proxy; run the kernel where that is what you want, or limit by user.
func remoteHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
