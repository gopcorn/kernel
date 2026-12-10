// kernel/auth/auth.go

// Package auth turns a config file of sign-in providers into the kernel's
// Authenticate function, so adding an issuer, an API key or a gateway
// header is a config change rather than a code change.
//
// Each request goes to the first provider that claims it. Providers claim
// by the shape of the credential (a JWT from a given issuer, a header that
// is present), never by trying to verify it. Once a provider claims a
// credential its answer is final: a rejected token is not tried by the next
// provider, so a forged credential cannot fall through to a weaker check.
// A request no provider claims, or one whose credential is rejected, is
// anonymous, as kernel.Authenticate requires.
package auth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

// Provider is one way of signing in. The kernel reads sign-in settings into the
// built-in providers (JWT, API key, bearer token and trusted header); you can
// also write your own and pass it to the kernel through Chain.
type Provider interface {
	// Name identifies the provider in logs and metrics.
	Name() string
	// Claims reports whether the request carries this provider's kind of
	// credential. It must not verify anything and must be cheap.
	Claims(r *http.Request) bool
	// Verify checks the credential. An error means it is rejected; the
	// caller is then anonymous. The error must never contain the credential.
	Verify(r *http.Request) (sdk.Caller, error)
}

// stripper is a provider whose headers must be removed from requests it does
// not trust, before any provider looks at them.
type stripper interface{ strip(r *http.Request) }

// claimVerifier is a provider that claims and verifies in one pass, so an
// expensive parse happens once. Its answer must match Claims then Verify.
type claimVerifier interface {
	claimVerify(r *http.Request) (claimed bool, c sdk.Caller, err error)
}

// reloader is a provider that can re-read its files.
type reloader interface{ reload() error }

// starter is a provider with background work, such as refreshing keys.
type starter interface{ start(ctx context.Context) }

// Chain is a list of providers built from a Config. Its Authenticate method
// is a kernel.Authenticate. It is safe for concurrent use.
type Chain struct {
	providers []Provider
	strippers []stripper
	stats     []providerStats
	none      atomic.Uint64 // requests no provider claimed
	log       *slog.Logger
}

type providerStats struct {
	accepted, rejected atomic.Uint64
}

type options struct {
	now        func() time.Time
	client     *http.Client
	log        *slog.Logger
	getenv     func(string) (string, bool)
	skipSecret bool
}

// Option changes how New builds a Chain.
type Option func(*options)

// WithLogger sets the logger. Rejected credentials are logged at debug
// level with the provider and the reason, never the credential.
func WithLogger(l *slog.Logger) Option { return func(o *options) { o.log = l } }

// WithClock sets the clock used for token expiry. Tests use it.
func WithClock(now func() time.Time) Option { return func(o *options) { o.now = now } }

// WithHTTPClient sets the client used to fetch JWKS keys.
func WithHTTPClient(c *http.Client) Option { return func(o *options) { o.client = c } }

// WithEnv sets how environment variables are read. The default is os.LookupEnv.
func WithEnv(getenv func(string) (string, bool)) Option {
	return func(o *options) { o.getenv = getenv }
}

// WithoutSecrets checks the config and its files but does not read secrets
// from the environment. "kernelctl auth check --no-env" uses it. A chain
// built this way rejects every HS256 token and bearer token.
func WithoutSecrets() Option { return func(o *options) { o.skipSecret = true } }

// New builds a Chain. It checks the config, reads secrets from the
// environment and reads keys files; any problem is an error, so a mistake
// stops the kernel from starting instead of letting callers in. A config
// with no providers gives a chain where everyone is anonymous.
func New(cfg Config, opts ...Option) (*Chain, error) {
	o := options{now: time.Now, client: &http.Client{Timeout: 10 * time.Second}, log: slog.Default(), getenv: lookupEnv}
	for _, opt := range opts {
		opt(&o)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	c := &Chain{log: o.log, stats: make([]providerStats, len(cfg.Providers))}
	for _, pc := range cfg.Providers {
		var p Provider
		var err error
		switch {
		case pc.JWT != nil:
			p, err = newJWT(pc.Name, *pc.JWT, o)
		case pc.APIKey != nil:
			p, err = newAPIKey(pc.Name, *pc.APIKey)
		case pc.TrustedHeader != nil:
			p, err = newTrustedHeader(pc.Name, *pc.TrustedHeader)
		case pc.BearerToken != nil:
			p, err = newBearerToken(pc.Name, *pc.BearerToken, o)
		}
		if err != nil {
			return nil, fmt.Errorf("provider %s: %w", pc.Name, err)
		}
		c.providers = append(c.providers, p)
		if s, ok := p.(stripper); ok {
			c.strippers = append(c.strippers, s)
		}
	}
	return c, nil
}

// Start begins background work: an initial fetch of JWKS keys, then
// periodic refreshes until ctx ends. A fetch that fails is logged and
// retried; until keys arrive, tokens for that provider are rejected.
func (c *Chain) Start(ctx context.Context) {
	var wg sync.WaitGroup
	for _, p := range c.providers {
		if s, ok := p.(starter); ok {
			wg.Add(1)
			go func() { defer wg.Done(); s.start(ctx) }()
		}
	}
	wg.Wait() // each start returns after its first fetch, successful or not
}

// Reload re-reads every provider's files (API keys). A provider whose file
// fails to load keeps its old keys; the errors are returned together.
func (c *Chain) Reload() error {
	var errs []error
	for _, p := range c.providers {
		if r, ok := p.(reloader); ok {
			if err := r.reload(); err != nil {
				errs = append(errs, fmt.Errorf("provider %s: %w", p.Name(), err))
			}
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("auth reload: %w", errors.Join(errs...))
	}
	return nil
}

// CredentialHeaders lists the request headers the providers read, besides
// Authorization: the api_key headers and the trusted_header headers. Pass
// them to kernel.WithProtectedHeaders, so no operation can read a caller's
// key or a gateway's identity.
func (c *Chain) CredentialHeaders() []string {
	var out []string
	for _, p := range c.providers {
		switch p := p.(type) {
		case *apiKeyProvider:
			out = append(out, p.header)
		case *trustedHeaderProvider:
			for _, h := range []string{p.header, p.tenantHdr, p.scopeHdr} {
				if h != "" {
					out = append(out, h)
				}
			}
		}
	}
	return out
}

// Names lists the providers in the order they are tried.
func (c *Chain) Names() []string {
	out := make([]string, len(c.providers))
	for i, p := range c.providers {
		out[i] = p.Name()
	}
	return out
}

// Authenticate is a kernel.Authenticate: it works out who is calling.
func (c *Chain) Authenticate(r *http.Request) sdk.Caller {
	for _, s := range c.strippers {
		s.strip(r)
	}
	for i, p := range c.providers {
		var caller sdk.Caller
		var err error
		if cv, ok := p.(claimVerifier); ok { // parses the credential once
			var claimed bool
			if claimed, caller, err = cv.claimVerify(r); !claimed {
				continue
			}
		} else {
			if !p.Claims(r) {
				continue
			}
			caller, err = p.Verify(r)
		}
		if err != nil {
			c.stats[i].rejected.Add(1)
			c.log.DebugContext(r.Context(), "sign-in rejected", "provider", p.Name(), "reason", err.Error())
			return sdk.Caller{} // final: never tried by the next provider
		}
		c.stats[i].accepted.Add(1)
		return caller
	}
	c.none.Add(1)
	return sdk.Caller{}
}

// WritePrometheus writes sign-in counts per provider in the Prometheus text
// format, for kernel.WithMetrics.
func (c *Chain) WritePrometheus(w io.Writer) {
	fmt.Fprint(w, "# HELP kernel_auth_requests_total Sign-in outcomes by provider: accepted, rejected, or none (no provider claimed the request).\n# TYPE kernel_auth_requests_total counter\n")
	for i, p := range c.providers {
		fmt.Fprintf(w, "kernel_auth_requests_total{provider=%q,result=\"accepted\"} %d\n", p.Name(), c.stats[i].accepted.Load())
		fmt.Fprintf(w, "kernel_auth_requests_total{provider=%q,result=\"rejected\"} %d\n", p.Name(), c.stats[i].rejected.Load())
	}
	fmt.Fprintf(w, "kernel_auth_requests_total{provider=\"\",result=\"none\"} %d\n", c.none.Load())
}

func lookupEnv(name string) (string, bool) { return os.LookupEnv(name) }

func checkScopes(what string, names []string) error {
	for _, n := range names {
		if !sdk.ValidScope(n) {
			return fmt.Errorf("%s: %q is not a valid scope", what, n)
		}
	}
	return nil
}

// KeyStatus describes one API key for the admin page. The key itself is never
// known to the kernel, only its hash.
type KeyStatus struct {
	Name     string
	Provider string
	Subject  string
	Tenant   string
	Scopes   []string
	Operator bool
	LastUsed time.Time // zero when the key was never used
	Requests int64
	Revoked  bool
}

// Keys lists the API keys of every api_key provider, by name.
func (c *Chain) Keys() []KeyStatus {
	var out []KeyStatus
	for _, p := range c.providers {
		ap, ok := p.(*apiKeyProvider)
		if !ok {
			continue
		}
		for _, rec := range *ap.keys.Load() {
			ks := KeyStatus{Name: rec.name, Provider: ap.name, Subject: rec.caller.Subject, Tenant: rec.caller.Tenant,
				Scopes: rec.caller.Scopes.List(), Operator: rec.caller.Kind == sdk.Operator,
				Requests: rec.stat.count.Load(), Revoked: rec.stat.revoked.Load()}
			if ns := rec.stat.last.Load(); ns != 0 {
				ks.LastUsed = time.Unix(0, ns)
			}
			out = append(out, ks)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// RevokeKey stops the API key with this name at once. It lasts until the keys
// file is read again. It reports whether a key has that name.
func (c *Chain) RevokeKey(name string) bool {
	found := false
	for _, p := range c.providers {
		if ap, ok := p.(*apiKeyProvider); ok {
			for _, rec := range *ap.keys.Load() {
				if rec.name == name {
					rec.stat.revoked.Store(true)
					found = true
				}
			}
		}
	}
	return found
}
