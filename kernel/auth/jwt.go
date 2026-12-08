// kernel/auth/jwt.go

package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
)

// jwtProvider verifies "Authorization: Bearer <JWT>". It claims a token
// that has the shape of a JWT and, when it has an issuer, whose unverified
// "iss" is that issuer. Then it verifies everything.
type jwtProvider struct {
	name     string
	cfg      JWTConfig
	defaults bool      // claim names are the defaults: decode into a struct
	macs     sync.Pool // of HMAC-SHA256 hashes keyed with the secret
	secret   []byte    // HS256; nil means every HS256 token is rejected
	keys     *keySet   // RS256 / ES256
	now      func() time.Time
}

func newJWT(name string, cfg JWTConfig, o options) (*jwtProvider, error) {
	c := cfg.Claims
	if c.Subject == "" {
		c.Subject = "sub"
	}
	if c.Tenant == "" {
		c.Tenant = "tenant"
	}
	if c.Scopes == "" {
		c.Scopes = "scope"
	}
	if c.Role == "" {
		c.Role = "role"
	}
	cfg.Claims = c
	if cfg.OperatorRole == "" {
		cfg.OperatorRole = "operator"
	}
	p := &jwtProvider{name: name, cfg: cfg, now: o.now,
		defaults: c == ClaimNames{Subject: "sub", Tenant: "tenant", Scopes: "scope", Role: "role"}}
	switch cfg.Algorithm {
	case "HS256":
		secret := cfg.Secret
		if len(secret) == 0 && !o.skipSecret {
			v, ok := o.getenv(cfg.SecretEnv)
			if !ok || v == "" {
				return nil, fmt.Errorf("jwt: environment variable %s is not set", cfg.SecretEnv)
			}
			secret = []byte(v)
		}
		if len(secret) > 0 && len(secret) < 32 {
			return nil, errors.New("jwt: the HS256 secret must be at least 32 bytes")
		}
		p.secret = secret
		p.macs.New = func() any { return hmac.New(sha256.New, p.secret) }
	case "RS256", "ES256":
		refresh, minRefresh := cfg.JWKSRefresh, cfg.JWKSMinRefresh
		if refresh == 0 {
			refresh = time.Hour
		}
		if minRefresh == 0 {
			minRefresh = 5 * time.Minute
		}
		p.keys = &keySet{url: cfg.JWKSURL, alg: cfg.Algorithm, client: o.client, refresh: refresh,
			minRefresh: minRefresh, log: o.log.With("provider", name)}
	}
	return p, nil
}

func (p *jwtProvider) Name() string { return p.name }

func (p *jwtProvider) start(ctx context.Context) {
	if p.keys != nil {
		p.keys.start(ctx)
	}
}

// bearer returns the token after "Bearer ", or "".
func bearer(r *http.Request) string {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return tok
}

type jwtHeader struct {
	Alg  string          `json:"alg"`
	Kid  string          `json:"kid"`
	Crit json.RawMessage `json:"crit"`
}

// token is a JWT split into its parts, with the header decoded.
type token struct {
	signed  string // header.payload, what the signature covers
	payload string // still base64url
	sig     string // still base64url
	header  jwtHeader
}

// parseJWT splits a token that looks like a JWT: three base64url parts whose
// first decodes to a JSON object. It does not allocate for the split.
func parseJWT(tok string) (token, bool) {
	h, rest, ok1 := strings.Cut(tok, ".")
	pl, sig, ok2 := strings.Cut(rest, ".")
	if !ok1 || !ok2 || h == "" || pl == "" || strings.Contains(sig, ".") {
		return token{}, false
	}
	t := token{signed: tok[:len(h)+1+len(pl)], payload: pl, sig: sig}
	if !decodePart(h, &t.header) {
		return token{}, false
	}
	return t, true
}

func jwtShape(tok string) bool { _, ok := parseJWT(tok); return ok }

// Claims and Verify make jwtProvider a Provider. The chain uses claimVerify
// instead, which parses the token once.
func (p *jwtProvider) Claims(r *http.Request) bool {
	_, ok := p.claim(r)
	return ok
}

func (p *jwtProvider) Verify(r *http.Request) (sdk.Caller, error) {
	t, ok := p.claim(r)
	if !ok {
		return sdk.Caller{}, errors.New("not a JWT for this provider")
	}
	return p.verify(t)
}

func (p *jwtProvider) claimVerify(r *http.Request) (bool, sdk.Caller, error) {
	t, ok := p.claim(r)
	if !ok {
		return false, sdk.Caller{}, nil
	}
	c, err := p.verify(t)
	return true, c, err
}

// claim parses the bearer token and checks it is one for this provider.
func (p *jwtProvider) claim(r *http.Request) (token, bool) {
	t, ok := parseJWT(bearer(r))
	if !ok {
		return token{}, false
	}
	if p.cfg.Issuer != "" {
		var cl struct {
			Iss string `json:"iss"`
		}
		if !decodePart(t.payload, &cl) || cl.Iss != p.cfg.Issuer {
			return token{}, false
		}
	}
	return t, true
}

func (p *jwtProvider) verify(t token) (sdk.Caller, error) {
	if t.header.Alg != p.cfg.Algorithm {
		return sdk.Caller{}, fmt.Errorf("algorithm must be %s", p.cfg.Algorithm) // stops "none" and algorithm swaps
	}
	if t.header.Crit != nil {
		return sdk.Caller{}, errors.New("critical header extensions are not supported")
	}
	sig, err := base64.RawURLEncoding.DecodeString(t.sig)
	if err != nil {
		return sdk.Caller{}, errors.New("bad signature encoding")
	}
	if err := p.checkSignature(t.signed, sig, t.header.Kid); err != nil {
		return sdk.Caller{}, err
	}
	cs, err := p.readClaims(t.payload)
	if err != nil {
		return sdk.Caller{}, err
	}
	return p.caller(cs)
}

func (p *jwtProvider) checkSignature(signed string, sig []byte, kid string) error {
	if p.cfg.Algorithm == "HS256" {
		if len(p.secret) == 0 {
			return errors.New("no HS256 secret loaded")
		}
		mac := p.macs.Get().(hash.Hash)
		mac.Reset()
		mac.Write([]byte(signed))
		var sum [sha256.Size]byte
		good := hmac.Equal(sig, mac.Sum(sum[:0]))
		p.macs.Put(mac)
		if !good {
			return errors.New("bad signature")
		}
		return nil
	}
	// RS256 and ES256: the key comes from the JWKS, chosen by kid. Keys named
	// inside the token (jku, jwk, x5u, x5c) are never read.
	if kid == "" {
		return errors.New("a kid is required")
	}
	key, ok := p.keys.get(kid)
	if !ok {
		return errors.New("unknown kid") // a refresh has been started, rate-limited
	}
	sum := sha256.Sum256([]byte(signed))
	switch k := key.(type) {
	case *rsa.PublicKey:
		if rsa.VerifyPKCS1v15(k, crypto.SHA256, sum[:], sig) != nil {
			return errors.New("bad signature")
		}
	case *ecdsa.PublicKey:
		if len(sig) != 64 {
			return errors.New("bad signature length")
		}
		r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])
		if !ecdsa.Verify(k, sum[:], r, s) {
			return errors.New("bad signature")
		}
	default:
		return errors.New("key type does not match the algorithm")
	}
	return nil
}

// claimSet is what verification needs from the payload, whatever the claims
// are called. Raw values keep their JSON so types can be checked.
type claimSet struct {
	Exp, Nbf, Iss, Aud       json.RawMessage
	Sub, Tenant, Scope, Role json.RawMessage
}

// defaultClaims decodes a payload with the default claim names in one pass.
type defaultClaims struct {
	Exp    json.RawMessage `json:"exp"`
	Nbf    json.RawMessage `json:"nbf"`
	Iss    json.RawMessage `json:"iss"`
	Aud    json.RawMessage `json:"aud"`
	Sub    json.RawMessage `json:"sub"`
	Tenant json.RawMessage `json:"tenant"`
	Scope  json.RawMessage `json:"scope"`
	Role   json.RawMessage `json:"role"`
}

func (p *jwtProvider) readClaims(payload string) (claimSet, error) {
	if p.defaults {
		var d defaultClaims
		if !decodePart(payload, &d) {
			return claimSet{}, errors.New("unreadable claims")
		}
		return claimSet(d), nil
	}
	var m map[string]json.RawMessage
	if !decodePart(payload, &m) || m == nil {
		return claimSet{}, errors.New("unreadable claims")
	}
	n := p.cfg.Claims
	return claimSet{Exp: m["exp"], Nbf: m["nbf"], Iss: m["iss"], Aud: m["aud"],
		Sub: m[n.Subject], Tenant: m[n.Tenant], Scope: m[n.Scopes], Role: m[n.Role]}, nil
}

// caller checks the time window, issuer and audience, then builds the Caller.
func (p *jwtProvider) caller(cl claimSet) (sdk.Caller, error) {
	now := p.now().Unix()
	exp, ok := number(cl.Exp)
	if !ok || exp == 0 {
		return sdk.Caller{}, errors.New("tokens must carry exp")
	}
	if now >= exp {
		return sdk.Caller{}, errors.New("token expired")
	}
	if present(cl.Nbf) {
		nbf, ok := number(cl.Nbf)
		if !ok {
			return sdk.Caller{}, errors.New("nbf is not a number")
		}
		if now < nbf {
			return sdk.Caller{}, errors.New("token not yet valid")
		}
	}
	if p.cfg.Issuer != "" {
		if iss, _ := str(cl.Iss); iss != p.cfg.Issuer {
			return sdk.Caller{}, errors.New("wrong issuer")
		}
	}
	if p.cfg.Audience != "" {
		aud, ok := strs(cl.Aud)
		if !ok || !slices.Contains(aud, p.cfg.Audience) {
			return sdk.Caller{}, errors.New("wrong audience")
		}
	}
	sub, ok := str(cl.Sub)
	if !ok || sub == "" {
		return sdk.Caller{}, errors.New("no subject")
	}
	c := sdk.Caller{Kind: sdk.EndUser, Subject: sub}
	if present(cl.Tenant) {
		t, ok := str(cl.Tenant)
		if !ok || (t != "" && !kernel.ValidTenant(t)) {
			return sdk.Caller{}, errors.New("malformed tenant") // it would end up in keys and logs
		}
		c.Tenant = t
	}
	if present(cl.Scope) {
		if one, ok := str(cl.Scope); ok {
			c.Scopes = sdk.ParseScopes(one)
		} else if many, ok := strs(cl.Scope); ok {
			c.Scopes = sdk.Scopes(many...)
		} else {
			return sdk.Caller{}, errors.New("scope claim is neither a string nor a list")
		}
	}
	if present(cl.Role) {
		roles, ok := strs(cl.Role)
		if !ok {
			return sdk.Caller{}, errors.New("role claim is neither a string nor a list")
		}
		if slices.Contains(roles, p.cfg.OperatorRole) {
			c.Kind = sdk.Operator
		}
	}
	return c, nil
}

func decodePart(s string, v any) bool {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil && json.Unmarshal(raw, v) == nil
}

// present reports whether a claim was given with a non-null value.
func present(raw json.RawMessage) bool { return raw != nil && string(raw) != "null" }

// number reads a NumericDate. A value outside the int64 range is refused:
// converting it would give a different result on different CPUs.
func number(raw json.RawMessage) (int64, bool) {
	var f float64
	if raw == nil || json.Unmarshal(raw, &f) != nil {
		return 0, false
	}
	if f >= 1<<63 || f < -(1<<63) {
		return 0, false
	}
	return int64(f), true
}

// str reads a JSON string. A plain valid-UTF-8 string without escapes, the
// usual case, is read without the decoder; raw is already valid JSON.
func str(raw json.RawMessage) (string, bool) {
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		in := raw[1 : len(raw)-1]
		if !slices.Contains(in, '\\') && !slices.Contains(in, '"') && utf8.Valid(in) {
			return string(in), true
		}
	}
	var s string
	if raw == nil || json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

// strs reads a string or a list of strings.
func strs(raw json.RawMessage) ([]string, bool) {
	if s, ok := str(raw); ok {
		return []string{s}, true
	}
	var many []string
	if raw == nil || json.Unmarshal(raw, &many) != nil {
		return nil, false
	}
	return many, true
}
