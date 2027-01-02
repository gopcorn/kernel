// kernel/auth/providers.go

package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
)

// ---- api_key ----

// KeysFile is the format of an api_key provider's keys file. It holds only
// SHA-256 hashes of the keys, never the keys themselves.
//
//	keys:
//	  - name: acme-prod
//	    sha256: 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08
//	    subject: partner:acme
//	    tenant: acme
//	    scopes: [catalog:read]
type KeysFile struct {
	Keys []KeyEntry `yaml:"keys"`
}

// KeyEntry is one API key. Name shows in logs; it is not secret.
type KeyEntry struct {
	Name     string   `yaml:"name"`
	SHA256   string   `yaml:"sha256"` // hex of the SHA-256 of the key
	Subject  string   `yaml:"subject"`
	Tenant   string   `yaml:"tenant"`
	Scopes   []string `yaml:"scopes"`
	Operator bool     `yaml:"operator"` // the key acts as an operator
}

type apiKeyProvider struct {
	name   string
	header string
	path   string
	keys   atomic.Pointer[map[[32]byte]*keyRec]
}

// keyRec is one loaded key: who it is, and how it was used.
type keyRec struct {
	name   string
	caller sdk.Caller
	stat   *keyStat
}

// keyStat counts the use of a key. A reload keeps it, so the counts survive a
// change of the keys file.
type keyStat struct {
	last    atomic.Int64 // Unix nanoseconds of the last use
	count   atomic.Int64
	revoked atomic.Bool // set by the admin API; cleared when the keys file is read again
}

func newAPIKey(name string, cfg APIKeyConfig) (*apiKeyProvider, error) {
	p := &apiKeyProvider{name: name, header: http.CanonicalHeaderKey(cfg.header()), path: cfg.KeysFile}
	if err := p.reload(); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *apiKeyProvider) Name() string { return p.name }

func (p *apiKeyProvider) Claims(r *http.Request) bool { return r.Header.Get(p.header) != "" }

func (p *apiKeyProvider) Verify(r *http.Request) (sdk.Caller, error) {
	// Looking up the key's hash leaks nothing useful through timing: an
	// attacker would need a key whose hash shares a prefix with a real one.
	rec, ok := (*p.keys.Load())[sha256.Sum256([]byte(r.Header.Get(p.header)))]
	if !ok {
		return sdk.Caller{}, errors.New("unknown API key")
	}
	if rec.stat.revoked.Load() {
		return sdk.Caller{}, errors.New("API key revoked")
	}
	rec.stat.last.Store(time.Now().UnixNano())
	rec.stat.count.Add(1)
	return rec.caller, nil
}

// reload reads the keys file. On any error the old keys stay in use.
func (p *apiKeyProvider) reload() error {
	keys, err := readKeysFile(p.path)
	if err != nil {
		return err
	}
	if old := p.keys.Load(); old != nil { // keep the counts of a key that is still there
		for h, rec := range keys {
			if o, ok := (*old)[h]; ok {
				rec.stat.last.Store(o.stat.last.Load())
				rec.stat.count.Store(o.stat.count.Load())
			}
		}
	}
	p.keys.Store(&keys)
	return nil
}

func readKeysFile(path string) (map[[32]byte]*keyRec, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- the operator names this file
	if err != nil {
		return nil, fmt.Errorf("api_key: %w", err)
	}
	var f KeysFile
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("api_key: keys file %s: %w", path, err)
	}
	out := map[[32]byte]*keyRec{}
	names := map[string]bool{}
	for i, k := range f.Keys {
		where := fmt.Sprintf("api_key: keys file %s: key %d", path, i+1)
		if k.Name == "" || names[k.Name] {
			return nil, fmt.Errorf("%s: name is missing or used twice", where)
		}
		names[k.Name] = true
		raw, err := hex.DecodeString(k.SHA256)
		if err != nil || len(raw) != 32 {
			return nil, fmt.Errorf("%s (%s): sha256 must be 64 hex characters", where, k.Name)
		}
		var h [32]byte
		copy(h[:], raw)
		if _, dup := out[h]; dup {
			return nil, fmt.Errorf("%s (%s): the same key is listed twice", where, k.Name)
		}
		if k.Subject == "" {
			return nil, fmt.Errorf("%s (%s): subject is required", where, k.Name)
		}
		if k.Tenant != "" && !kernel.ValidTenant(k.Tenant) {
			return nil, fmt.Errorf("%s (%s): tenant %q is not valid", where, k.Name, k.Tenant)
		}
		if err := checkScopes(where+" ("+k.Name+")", k.Scopes); err != nil {
			return nil, err
		}
		kind := sdk.EndUser
		if k.Operator {
			kind = sdk.Operator
		}
		out[h] = &keyRec{name: k.Name, caller: sdk.Caller{Kind: kind, Subject: k.Subject, Tenant: k.Tenant, Scopes: sdk.Scopes(k.Scopes...)}, stat: &keyStat{}}
	}
	return out, nil
}

// ---- trusted_header ----

type trustedHeaderProvider struct {
	name                        string
	header, tenantHdr, scopeHdr string
	from                        []netip.Prefix
}

func newTrustedHeader(name string, cfg TrustedHeaderConfig) (*trustedHeaderProvider, error) {
	p := &trustedHeaderProvider{name: name, header: http.CanonicalHeaderKey(cfg.Header)}
	if cfg.TenantHeader != "" {
		p.tenantHdr = http.CanonicalHeaderKey(cfg.TenantHeader)
	}
	if cfg.ScopesHeader != "" {
		p.scopeHdr = http.CanonicalHeaderKey(cfg.ScopesHeader)
	}
	for _, c := range cfg.FromCIDRs {
		pf, err := netip.ParsePrefix(c)
		if err != nil {
			return nil, err
		}
		p.from = append(p.from, pf.Masked())
	}
	return p, nil
}

func (p *trustedHeaderProvider) Name() string { return p.name }

// trusted reports whether the request came straight from a listed network.
// Only the connection's own address counts; X-Forwarded-For is never read,
// because the client could have written it.
func (p *trustedHeaderProvider) trusted(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, pf := range p.from {
		if pf.Contains(addr) {
			return true
		}
	}
	return false
}

// strip removes the identity headers from any request that did not come
// from the gateway, so no provider or feature can be fooled by them.
func (p *trustedHeaderProvider) strip(r *http.Request) {
	if r.Header.Get(p.header) == "" && (p.tenantHdr == "" || r.Header.Get(p.tenantHdr) == "") && (p.scopeHdr == "" || r.Header.Get(p.scopeHdr) == "") {
		return
	}
	if !p.trusted(r) {
		r.Header.Del(p.header)
		if p.tenantHdr != "" {
			r.Header.Del(p.tenantHdr)
		}
		if p.scopeHdr != "" {
			r.Header.Del(p.scopeHdr)
		}
	}
}

func (p *trustedHeaderProvider) Claims(r *http.Request) bool { return r.Header.Get(p.header) != "" }

func (p *trustedHeaderProvider) Verify(r *http.Request) (sdk.Caller, error) {
	if !p.trusted(r) { // strip already ran; this is a second guard
		return sdk.Caller{}, errors.New("not from a trusted network")
	}
	sub := r.Header.Get(p.header)
	if len(sub) > 256 || strings.IndexFunc(sub, unicode.IsControl) >= 0 {
		return sdk.Caller{}, errors.New("malformed subject")
	}
	c := sdk.Caller{Kind: sdk.EndUser, Subject: sub}
	if p.tenantHdr != "" {
		if t := r.Header.Get(p.tenantHdr); t != "" {
			if !kernel.ValidTenant(t) {
				return sdk.Caller{}, errors.New("malformed tenant")
			}
			c.Tenant = t
		}
	}
	if p.scopeHdr != "" {
		c.Scopes = sdk.ParseScopes(r.Header.Get(p.scopeHdr))
	}
	return c, nil
}

// ---- bearer_token ----

type bearerTokenProvider struct {
	name   string
	hash   [32]byte // of the token; zero with no token loaded
	loaded bool
	caller sdk.Caller
}

func newBearerToken(name string, cfg BearerTokenConfig, o options) (*bearerTokenProvider, error) {
	tok := cfg.Token
	if tok == "" && !o.skipSecret {
		v, ok := o.getenv(cfg.TokenEnv)
		if !ok || v == "" {
			return nil, fmt.Errorf("bearer_token: environment variable %s is not set", cfg.TokenEnv)
		}
		if len(v) < 16 {
			return nil, fmt.Errorf("bearer_token: the token in %s must be at least 16 characters", cfg.TokenEnv)
		}
		tok = v
	}
	sub := cfg.Subject
	if sub == "" {
		sub = "user"
	}
	p := &bearerTokenProvider{name: name, caller: sdk.Caller{Kind: sdk.EndUser, Subject: sub, Scopes: sdk.Scopes(cfg.Scopes...)}}
	if tok != "" {
		p.hash, p.loaded = sha256.Sum256([]byte(tok)), true
	}
	return p, nil
}

func (p *bearerTokenProvider) Name() string { return p.name }

// Claims takes bearer tokens that are not JWTs; those belong to jwt providers.
func (p *bearerTokenProvider) Claims(r *http.Request) bool {
	tok := bearer(r)
	if tok == "" {
		return false
	}
	isJWT := jwtShape(tok)
	return !isJWT
}

func (p *bearerTokenProvider) Verify(r *http.Request) (sdk.Caller, error) {
	got := sha256.Sum256([]byte(bearer(r)))
	if !p.loaded || subtle.ConstantTimeCompare(got[:], p.hash[:]) != 1 {
		return sdk.Caller{}, errors.New("wrong token")
	}
	return p.caller, nil
}
