// sdk/guard.go: checks an operation runs on a request's own credential.
package sdk

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Headers holds the request headers an operation listed in Op.Headers, by
// canonical name. No other header ever reaches a feature.
type Headers map[string]string

// Get returns a header's value, or "". The name is matched case-insensitively.
func (h Headers) Get(name string) string { return h[textproto.CanonicalMIMEHeaderKey(name)] }

// GuardRequest is what a guard sees.
type GuardRequest struct {
	Feature, Op string
	// Headers holds the operation's listed headers and the guard's own.
	Headers Headers
	// Body is the raw request body, already within the size limit.
	Body []byte
	// RemoteAddr is the address of the connection, "ip:port". Behind a
	// proxy it is the proxy's.
	RemoteAddr string
	// Path is the path of the request, "/v1/{feature}/{op}", and Query its raw
	// query string. They are set for guards that run in the kernel (the
	// built-in ones, and custom guards of a feature in the same process). A
	// custom guard of a features process behind the socket gets them empty.
	Path, Query string
	// Caller is who signed in, if anyone. A guard cannot change it.
	Caller Caller
	// Time is the time the request arrived.
	Time time.Time
}

// GuardFunc is a custom guard: return an error to refuse the request.
type GuardFunc func(ctx context.Context, r GuardRequest) error

// Guard checks a request's own credential, such as a webhook signature,
// after the access and scope checks and before the handler. A guard can
// only refuse: a refusal is 401 guard_failed, and passing changes nothing
// about the caller. Guards do not run for calls from other features.
//
// Build one with HMACSHA256, StaticKey, AllowIPs, SignedURL or Custom.
type Guard struct {
	spec GuardSpec
	fn   GuardFunc
	err  error // a mistake in the guard's arguments, reported at startup
}

// GuardSpec describes a built-in guard as data, so it can be sent to the
// kernel from a features process. Hosts use it; features need not.
type GuardSpec struct {
	Kind            string // "hmac_sha256", "static_key", "allow_ips", "signed_url" or "custom"
	Header          string // the signature or key header (hmac_sha256, static_key)
	Secret          Secret
	TimestampHeader string        // hmac_sha256, optional
	Window          time.Duration // hmac_sha256 with TimestampHeader
	Prefix          string        // hmac_sha256: stripped from the header first, e.g. "sha256="
	Encoding        string        // hmac_sha256: "hex" or "base64"
	CIDRs           []string      // allow_ips
	Headers         []string      // custom: the headers it reads
}

// Secret names the environment variable that holds a guard's secret. It is
// read by the process that runs the guard: the kernel, for built-in guards.
// To rotate without downtime, put the new value in NAME and the old one in
// NAME_PREVIOUS; both are accepted until NAME_PREVIOUS is removed.
type Secret string

// minSecret is the shortest secret a guard accepts.
const minSecret = 16

// HMACOptions adjusts HMACSHA256. The zero value expects the header to hold
// the hex HMAC of the body alone.
type HMACOptions struct {
	// Prefix is removed from the header value before decoding, such as
	// "sha256=". When set, a header without it is refused.
	Prefix string
	// Encoding of the signature: "hex" (default) or "base64".
	Encoding string
	// TimestampHeader, when set, names a header holding Unix seconds. The
	// signed message is then "<timestamp>.<body>", and a timestamp outside
	// Window is refused, so a captured request cannot be replayed later.
	TimestampHeader string
	// Window is how far the timestamp may be from now: at least 1 second.
	// Default 5 minutes.
	Window time.Duration
}

// HMACSHA256 is a guard for signed webhooks: header must hold the
// HMAC-SHA256 of the request, keyed with secret.
func HMACSHA256(header string, secret Secret, opt HMACOptions) Guard {
	if opt.Encoding == "" {
		opt.Encoding = "hex"
	}
	if opt.Window == 0 {
		opt.Window = 5 * time.Minute
	}
	g := Guard{spec: GuardSpec{Kind: "hmac_sha256", Header: canon(header), Secret: secret,
		TimestampHeader: canon(opt.TimestampHeader), Window: opt.Window, Prefix: opt.Prefix, Encoding: opt.Encoding}}
	g.err = g.spec.check()
	return g
}

// StaticKey is a guard that compares header with a shared secret, in
// constant time. Prefer HMACSHA256 when the sender can sign.
func StaticKey(header string, secret Secret) Guard {
	g := Guard{spec: GuardSpec{Kind: "static_key", Header: canon(header), Secret: secret}}
	g.err = g.spec.check()
	return g
}

// AllowIPs is a guard that accepts only connections from the given networks,
// such as "196.201.214.0/24". It uses the connection's own address, never
// X-Forwarded-For; behind a proxy that is the proxy, so put the rule there.
func AllowIPs(cidrs ...string) Guard {
	g := Guard{spec: GuardSpec{Kind: "allow_ips", CIDRs: slices.Clone(cidrs)}}
	g.err = g.spec.check()
	return g
}

// Custom is a guard written by the feature. headers lists the request
// headers it reads; it sees only those and the operation's own. It runs in
// the process that holds the feature.
func Custom(headers []string, fn GuardFunc) Guard {
	hs := make([]string, len(headers))
	for i, h := range headers {
		hs[i] = canon(h)
	}
	g := Guard{spec: GuardSpec{Kind: "custom", Headers: hs}, fn: fn}
	g.err = g.spec.check()
	if fn == nil && g.err == nil {
		g.err = errors.New("custom guard: the function is nil")
	}
	return g
}

// GuardFromSpec rebuilds a guard sent as data. A "custom" spec has no
// function: the guard runs where the feature is, and Prepare passes it.
func GuardFromSpec(s GuardSpec) Guard {
	s.Header, s.TimestampHeader = canon(s.Header), canon(s.TimestampHeader)
	for i, h := range s.Headers {
		s.Headers[i] = canon(h)
	}
	g := Guard{spec: s}
	g.err = s.check()
	return g
}

// Spec returns the guard as data.
func (g Guard) Spec() GuardSpec { return g.spec }

// Remote reports whether this is a custom guard without its function here:
// one that runs in a features process.
func (g Guard) Remote() bool { return g.spec.Kind == "custom" && g.fn == nil }

// Err reports a mistake in how the guard was built.
func (g Guard) Err() error { return g.err }

// HeaderNames lists the headers the guard reads.
func (g Guard) HeaderNames() []string {
	var out []string
	for _, h := range []string{g.spec.Header, g.spec.TimestampHeader} {
		if h != "" {
			out = append(out, h)
		}
	}
	return append(out, g.spec.Headers...)
}

// Prepare reads the guard's secret with getenv and returns the check to run
// on each request. A missing or short secret is an error, so it stops
// startup. For a Remote guard the check always passes.
func (g Guard) Prepare(getenv func(string) (string, bool)) (GuardFunc, error) {
	if g.err != nil {
		return nil, g.err
	}
	s := g.spec
	switch s.Kind {
	case "custom":
		if g.fn == nil {
			return func(context.Context, GuardRequest) error { return nil }, nil
		}
		return g.fn, nil
	case "allow_ips":
		var nets []netip.Prefix
		for _, c := range s.CIDRs {
			p, _ := netip.ParsePrefix(c) // checked by check()
			nets = append(nets, p.Masked())
		}
		return func(_ context.Context, r GuardRequest) error {
			host, _, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil {
				return errors.New("no remote address")
			}
			ip, err := netip.ParseAddr(host)
			if err != nil {
				return errors.New("no remote address")
			}
			ip = ip.Unmap()
			for _, p := range nets {
				if p.Contains(ip) {
					return nil
				}
			}
			return errors.New("address not allowed")
		}, nil
	}
	keys, err := s.Secret.values(getenv)
	if err != nil {
		return nil, err
	}
	if s.Kind == "signed_url" {
		return func(_ context.Context, r GuardRequest) error { return s.verifyCallback(r, keys) }, nil
	}
	if s.Kind == "static_key" {
		sums := make([][32]byte, len(keys))
		for i, k := range keys {
			sums[i] = sha256.Sum256(k)
		}
		return func(_ context.Context, r GuardRequest) error {
			got := sha256.Sum256([]byte(r.Headers.Get(s.Header)))
			ok := 0
			for _, want := range sums { // compare with every key, so timing says nothing
				ok |= subtle.ConstantTimeCompare(got[:], want[:])
			}
			if ok != 1 {
				return errors.New("wrong key")
			}
			return nil
		}, nil
	}
	return func(_ context.Context, r GuardRequest) error { return s.verifyHMAC(r, keys) }, nil
}

func (s GuardSpec) verifyHMAC(r GuardRequest, keys [][]byte) error {
	raw := r.Headers.Get(s.Header)
	if s.Prefix != "" {
		var ok bool
		if raw, ok = strings.CutPrefix(raw, s.Prefix); !ok {
			return errors.New("signature prefix missing")
		}
	}
	var sig []byte
	var err error
	if s.Encoding == "base64" {
		sig, err = base64.StdEncoding.DecodeString(raw)
	} else {
		sig, err = hex.DecodeString(raw)
	}
	if err != nil || len(sig) != sha256.Size {
		return errors.New("malformed signature")
	}
	var prefix []byte
	if s.TimestampHeader != "" {
		ts := r.Headers.Get(s.TimestampHeader)
		secs, err := strconv.ParseInt(ts, 10, 64)
		if err != nil {
			return errors.New("malformed timestamp")
		}
		if d := r.Time.Sub(time.Unix(secs, 0)); d > s.Window || d < -s.Window {
			return errors.New("timestamp outside the window")
		}
		prefix = []byte(ts + ".")
	}
	ok := false
	for _, k := range keys {
		m := hmac.New(sha256.New, k)
		m.Write(prefix)
		m.Write(r.Body)
		if hmac.Equal(sig, m.Sum(nil)) {
			ok = true
		}
	}
	if !ok {
		return errors.New("bad signature")
	}
	return nil
}

// values reads the secret and, if set, its previous value.
func (s Secret) values(getenv func(string) (string, bool)) ([][]byte, error) {
	name := string(s)
	cur, ok := getenv(name)
	if !ok || cur == "" {
		return nil, fmt.Errorf("guard secret: environment variable %s is not set", name)
	}
	if len(cur) < minSecret {
		return nil, fmt.Errorf("guard secret: %s must be at least %d characters", name, minSecret)
	}
	out := [][]byte{[]byte(cur)}
	if prev, ok := getenv(name + "_PREVIOUS"); ok && prev != "" {
		if len(prev) < minSecret {
			return nil, fmt.Errorf("guard secret: %s_PREVIOUS must be at least %d characters", name, minSecret)
		}
		out = append(out, []byte(prev))
	}
	return out, nil
}

var envName = func(s string) bool {
	if s == "" {
		return false
	}
	for i, c := range s {
		if !(c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || (i > 0 && c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func (s GuardSpec) check() error {
	switch s.Kind {
	case "hmac_sha256", "static_key":
		if err := checkGuardHeader(s.Kind, s.Header); err != nil {
			return err
		}
		if !envName(string(s.Secret)) {
			return fmt.Errorf("%s: secret %q must name an environment variable", s.Kind, string(s.Secret))
		}
		if s.Kind == "static_key" {
			return nil
		}
		if s.Encoding != "hex" && s.Encoding != "base64" {
			return fmt.Errorf("hmac_sha256: encoding must be hex or base64, not %q", s.Encoding)
		}
		if s.TimestampHeader != "" {
			if err := checkGuardHeader(s.Kind, s.TimestampHeader); err != nil {
				return err
			}
			if s.Window < time.Second {
				return errors.New("hmac_sha256: the timestamp window must be at least 1s")
			}
		}
	case "signed_url":
		if !envName(string(s.Secret)) {
			return fmt.Errorf("signed_url: secret %q must name an environment variable", string(s.Secret))
		}
	case "allow_ips":
		if len(s.CIDRs) == 0 {
			return errors.New("allow_ips: list at least one network")
		}
		for _, c := range s.CIDRs {
			if _, err := netip.ParsePrefix(c); err != nil {
				return fmt.Errorf("allow_ips: %q is not a CIDR such as 10.0.0.0/8", c)
			}
		}
	case "custom":
		for _, h := range s.Headers {
			if err := checkGuardHeader("custom guard", h); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unknown guard kind %q", s.Kind)
	}
	return nil
}

// credentialHeaders never reach a feature: they carry sign-in credentials
// that belong to the kernel's authentication.
var credentialHeaders = []string{"Authorization", "Cookie", "Proxy-Authorization"}

func checkGuardHeader(what, h string) error {
	if h == "" {
		return fmt.Errorf("%s: a header name is required", what)
	}
	if !validHeaderName(h) {
		return fmt.Errorf("%s: %q is not a valid header name", what, h)
	}
	if slices.Contains(credentialHeaders, canon(h)) {
		return fmt.Errorf("%s: %s carries sign-in credentials and cannot be read by a feature", what, canon(h))
	}
	return nil
}

func validHeaderName(h string) bool {
	for i := 0; i < len(h); i++ {
		c := h[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0) {
			return false
		}
	}
	return h != ""
}

func canon(h string) string {
	if h == "" {
		return ""
	}
	return textproto.CanonicalMIMEHeaderKey(h)
}

// maxOpHeaders is the most headers one operation may list.
const maxOpHeaders = 16

// ValidateHeadersAndGuards checks Op.Headers and Op.Guards: valid header
// names, at most 16, none that carry sign-in credentials, guards built
// without mistakes, and no guards on an Internal operation (it is only
// called by features, which guards never check). Hosts call it from Handle.
func (o Op) ValidateHeadersAndGuards() error {
	if len(o.Headers) > maxOpHeaders {
		return fmt.Errorf("operation %s: at most %d headers", o.Name, maxOpHeaders)
	}
	for _, h := range o.Headers {
		if err := checkGuardHeader("operation "+o.Name+": Headers", h); err != nil {
			return err
		}
	}
	if o.Callback {
		if o.Access == Internal {
			return fmt.Errorf("operation %s: a callback cannot be Internal: no sender can call it", o.Name)
		}
		authenticated := false
		for _, g := range o.Guards {
			switch g.spec.Kind {
			case "hmac_sha256", "signed_url", "custom":
				authenticated = true
			}
		}
		if !authenticated {
			return fmt.Errorf("operation %s: a callback needs a guard that authenticates the sender: HMACSHA256, SignedURL or Custom (an address list or a shared key alone is not enough)", o.Name)
		}
	}
	if len(o.Guards) > 0 && o.Access == Internal {
		return fmt.Errorf("operation %s: guards never run on an Internal operation", o.Name)
	}
	for _, g := range o.Guards {
		if g.err != nil {
			return fmt.Errorf("operation %s: %w", o.Name, g.err)
		}
	}
	// A StaticKey header carries the shared secret itself: no handler and no
	// custom guard may read it.
	for _, g := range o.Guards {
		if g.spec.Kind != "static_key" {
			continue
		}
		for _, h := range o.CanonicalHeaders() {
			if h == g.spec.Header {
				return fmt.Errorf("operation %s: %s carries the StaticKey secret and cannot be listed in Headers", o.Name, h)
			}
		}
		for _, c := range o.Guards {
			if c.spec.Kind == "custom" && slices.Contains(c.spec.Headers, g.spec.Header) {
				return fmt.Errorf("operation %s: %s carries the StaticKey secret and a custom guard cannot read it", o.Name, g.spec.Header)
			}
		}
	}
	return nil
}

// Builtin reports whether the guard is one of the built-in kinds, which the
// kernel runs with its own secrets.
func (g Guard) Builtin() bool { return g.spec.Kind != "custom" }

// GuardSees returns the headers guard i of the operation may see: a built-in
// guard sees only the headers it reads; a custom guard sees its own and the
// operation's listed headers. Never another guard's.
func (o Op) GuardSees(i int) []string {
	g := o.Guards[i]
	if g.Builtin() {
		return g.HeaderNames()
	}
	out := append(o.CanonicalHeaders(), g.HeaderNames()...)
	slices.Sort(out)
	return slices.Compact(out)
}

// ForwardHeaders lists the headers a host may send to the process that runs
// the feature: the operation's listed headers and those its custom guards
// read. Headers only built-in guards read stay with the kernel.
func (o Op) ForwardHeaders() []string {
	out := o.CanonicalHeaders()
	for _, g := range o.Guards {
		if !g.Builtin() {
			out = append(out, g.HeaderNames()...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// CanonicalHeaders returns Op.Headers in canonical form, sorted, without
// repeats, or nil. Hosts keep this copy.
func (o Op) CanonicalHeaders() []string {
	if len(o.Headers) == 0 {
		return nil
	}
	out := make([]string, len(o.Headers))
	for i, h := range o.Headers {
		out[i] = canon(h)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// GuardHeaders returns every header the operation or its guards read,
// canonical, sorted, without repeats.
func (o Op) GuardHeaders() []string {
	out := o.CanonicalHeaders()
	for _, g := range o.Guards {
		out = append(out, g.HeaderNames()...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}
