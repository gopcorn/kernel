// kernel/http.go

package kernel

import (
	"bytes"
	"context"
	"io"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// Authenticate works out who is calling. You supply it: the kernel never
// checks passwords or tokens itself. Return the zero Caller (anonymous) when
// the request carries no valid credentials.
type Authenticate func(r *http.Request) sdk.Caller

// serveOp handles POST /v1/{feature}/{op}.
func (k *Kernel) serveOp(w http.ResponseWriter, r *http.Request) {
	// Take a slot, or refuse at once. A kernel that queues without end
	// answers everyone slowly instead of some people quickly.
	if max := k.maxInFlight.Load(); max > 0 {
		if k.inFlight.Add(1) > max {
			k.inFlight.Add(-1)
			w.Header().Set("Retry-After", "1")
			writeResponse(w, sdk.Fail(503, "overloaded", "too many requests in progress"))
			return
		}
		defer k.inFlight.Add(-1)
	}
	// The write deadline follows the timeout, which can change while the kernel runs.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(k.timeoutDur() + 10*time.Second))

	id := requestIDFor(r)
	w.Header().Set("X-Request-ID", id)
	ctx := withRequestID(k.tracer.Extract(r.Context(), r.Header), id)

	caller := k.authn(r)
	if lim := k.limiter.Load(); lim != nil {
		feature, op := r.PathValue("feature"), r.PathValue("op")
		ok, wait, down := lim.allow(feature+"."+op, callerKey(caller, remoteHost(r)))
		if ok && caller.Tenant != "" {
			ok, wait, down = lim.allowTenant(caller.Tenant)
		}
		if down {
			w.Header().Set("Retry-After", "1")
			res := sdk.Fail(503, "rate_limit_unavailable", "the rate limit service cannot be reached; try again")
			key, f, o := k.metricKey(sdk.Request{Feature: feature, Op: op})
			k.metrics.record(key, f, o, res.Status, 0, "rate_limit_unavailable")
			writeResponse(w, res)
			return
		}
		if !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
			res := sdk.Fail(429, "rate_limited", "too many requests; slow down")
			key, f, o := k.metricKey(sdk.Request{Feature: feature, Op: op})
			k.metrics.record(key, f, o, res.Status, 0, "rate_limited")
			writeResponse(w, res)
			return
		}
	}

	// Read at most maxBody+1 bytes. The extra byte lets Dispatch see that the
	// body is too large, but only after the earlier checks have passed, so
	// an unauthorised caller still gets 401 and not 413.
	body, err := io.ReadAll(io.LimitReader(r.Body, int64(k.maxBody)+1))
	if err != nil {
		writeResponse(w, sdk.Fail(400, "bad_request", "could not read the request body"))
		return
	}
	// Only the headers the op and its guards listed go any further. This runs
	// after authenticate, so headers a sign-in provider stripped are gone.
	visible, in, guarded := k.pickHeaders(r, r.PathValue("feature"), r.PathValue("op"))
	if guarded {
		ctx = context.WithValue(ctx, guardInputKey{}, in)
	}
	res := k.Dispatch(ctx, sdk.Request{ // was k.Dispatch(r.Context(), ...
		Feature: r.PathValue("feature"),
		Op:      r.PathValue("op"),
		Key:     r.Header.Get("Idempotency-Key"), // passed through unchanged
		Body:    body,                            // passed through unread
		Caller:  caller,
		Headers: visible,
	})
	if res.Status == http.StatusServiceUnavailable && k.breakers != nil && bytes.Contains(res.Body, []byte(`"circuit_open"`)) {
		w.Header().Set("Retry-After", strconv.Itoa(int(k.breakers.cfg.Cooldown.Seconds())+1))
	}
	writeResponse(w, res)
}

// writeResponse sends the status and body exactly as the feature gave them.
func writeResponse(w http.ResponseWriter, res sdk.Response) {
	if len(res.Body) > 0 {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(res.Status)
	_, _ = w.Write(res.Body)
}

// Server returns an http.Server for the whole kernel (operations, admin API,
// dashboard and metrics on one address), with timeouts set. A server with no
// timeouts lets one slow client hold a connection open for ever.
func (k *Kernel) Server(addr string) *http.Server { return k.serverFor(addr, k.Handler()) }

// PublicServer is like Server, but it serves only PublicHandler.
func (k *Kernel) PublicServer(addr string) *http.Server { return k.serverFor(addr, k.PublicHandler()) }

// AdminServer is like Server, but it serves only AdminHandler.
func (k *Kernel) AdminServer(addr string) *http.Server { return k.serverFor(addr, k.AdminHandler()) }

func (k *Kernel) serverFor(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		// WriteTimeout must be longer than the handler timeout (default 10s),
		// or the connection closes before a 504 can be written.
		WriteTimeout: k.timeoutDur() + 10*time.Second,
		IdleTimeout:  60 * time.Second,
	}
}
