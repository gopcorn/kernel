// kernel/adminauth.go

package kernel

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// AdminToken is one credential for the admin API. Give each person or tool its
// own token and only the scopes it needs; the audit log names the token.
//
// Scopes:
//
//	"*"                    everything
//	"read"                 list features, read the catalog
//	"metrics"              read /admin/metrics and /metrics
//	"flags:write"          switch any feature on or off
//	"flags:write:<name>"   switch only the feature <name>
//	"log:write"            change the log level
//	"log:read"             read the newest log lines (/admin/logs, dev only)
//	"actor:assert"         name the person on whose behalf a dashboard calls (X-Admin-Actor)
type AdminToken struct {
	Name   string // shown in the audit log; never the token itself
	Token  string
	Scopes []string
	// Expires is the end of the token. The zero time means it does not end.
	Expires time.Time
}

// holds reports whether the token has exactly this scope, or "*".
func (a AdminToken) holds(scope string) bool {
	return slices.Contains(a.Scopes, "*") || slices.Contains(a.Scopes, scope)
}

// can reports whether the token may reach an endpoint that needs scope. It is
// looser than holds for "flags:write": a token with only per-feature scopes
// may reach the endpoint, and the handler then checks the feature with holds.
func (a AdminToken) can(scope string) bool {
	if a.holds(scope) {
		return true
	}
	if scope == "flags:write" { // may reach the endpoint if it holds a per-feature scope; the handler checks which
		for _, s := range a.Scopes {
			if strings.HasPrefix(s, "flags:write:") {
				return true
			}
		}
	}
	return false
}

// WithAdminTokens sets the admin credentials. Each has a name, a token and the
// scopes it holds ("*" means all). Tokens with an empty value are ignored, so an
// unset environment variable never opens the API. Without a token the admin API
// refuses everybody. The ready-made kernel reads its tokens from the file in
// KERNEL_ADMIN_TOKENS_FILE and passes them here. It ignores any other source,
// such as a single token in the environment.
func WithAdminTokens(tokens ...AdminToken) Option {
	return func(k *Kernel) {
		for _, t := range tokens {
			if t.Token != "" {
				k.adminTokens = append(k.adminTokens, t)
			}
		}
	}
}

type adminKey struct{}

type actorKey struct{}

// actorFrom returns the person a dashboard named with X-Admin-Actor, if the
// token was allowed to name one.
func actorFrom(ctx context.Context) string {
	s, _ := ctx.Value(actorKey{}).(string)
	return s
}

// validActor accepts 1 to 128 printable characters, so a name cannot break a log line.
func validActor(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return utf8.ValidString(s)
}

// adminFrom returns the admin who made this request, set by adminOnly.
func adminFrom(ctx context.Context) (AdminToken, bool) {
	a, ok := ctx.Value(adminKey{}).(AdminToken)
	return a, ok
}

// allAdminTokens returns the tokens set with WithAdminTokens.
func (k *Kernel) allAdminTokens() []AdminToken {
	return append([]AdminToken(nil), k.adminTokens...)
}

// identify finds the admin a bearer token belongs to. It compares against
// every token, in constant time, so the time taken does not say which matched.
func (k *Kernel) identify(r *http.Request) (AdminToken, bool) {
	got, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found || got == "" {
		return AdminToken{}, false
	}
	hg := sha256.Sum256([]byte(got))
	var who AdminToken
	var ok bool
	for _, t := range k.allAdminTokens() {
		ht := sha256.Sum256([]byte(t.Token))
		if subtle.ConstantTimeCompare(hg[:], ht[:]) == 1 {
			who, ok = t, true
		}
	}
	if ok && (k.tokenRevoked(who.Name) || (!who.Expires.IsZero() && !k.now().Before(who.Expires))) {
		return AdminToken{}, false // a token that was revoked or has ended is as good as unknown
	}
	if ok {
		k.noteTokenUse(who.Name, k.clientIP(r))
	}
	return who, ok
}

// GET /admin/whoami: the name and scopes of the token that made the request,
// so the admin page can show who is signed in and hide what the token may not
// do. Any valid token may ask; the token itself is never returned.
func (k *Kernel) whoami(w http.ResponseWriter, r *http.Request) {
	id := requestIDFor(r)
	w.Header().Set("X-Request-ID", id)
	r = r.WithContext(withRequestID(r.Context(), id))
	if k.refuseBlocked(w, r) {
		return
	}
	who, ok := k.identify(r)
	if !ok {
		k.audit(r.Context(), r, AuditEvent{Action: "admin.denied", Outcome: "unauthenticated", Detail: map[string]string{"path": r.URL.Path}})
		k.afterFailedSignIn(r)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	scopes := slices.Clone(who.Scopes)
	slices.Sort(scopes)
	writeJSON(w, http.StatusOK, map[string]any{"name": who.Name, "scopes": scopes})
}

// adminOnly requires a valid admin token that holds scope. No token or an
// unknown one is 401; a known token without the scope is 403. Both are audited.
func (k *Kernel) adminOnly(scope string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := requestIDFor(r)
		w.Header().Set("X-Request-ID", id)
		r = r.WithContext(withRequestID(r.Context(), id))
		if k.refuseBlocked(w, r) {
			return
		}
		who, ok := k.identify(r)
		if !ok {
			k.audit(r.Context(), r, AuditEvent{Action: "admin.denied", Outcome: "unauthenticated", Detail: map[string]string{"path": r.URL.Path, "need": scope}})
			k.afterFailedSignIn(r)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		if !who.can(scope) {
			k.audit(r.Context(), r, AuditEvent{Actor: who.Name, Action: "admin.denied", Outcome: "forbidden", Detail: map[string]string{"path": r.URL.Path, "need": scope}})
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		ctx := context.WithValue(r.Context(), adminKey{}, who)
		if person := r.Header.Get("X-Admin-Actor"); person != "" && who.holds("actor:assert") {
			if !validActor(person) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "X-Admin-Actor must be 1 to 128 printable characters"})
				return
			}
			ctx = context.WithValue(ctx, actorKey{}, person)
		}
		next(w, r.WithContext(ctx))
	}
}
