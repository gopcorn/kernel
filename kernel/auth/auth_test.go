// kernel/auth/auth_test.go

package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

var (
	now    = time.Unix(1_800_000_000, 0)
	clock  = func() time.Time { return now }
	quiet  = slog.New(slog.NewTextHandler(io.Discard, nil))
	secret = []byte("0123456789abcdef0123456789abcdef") // 32 bytes

	keysOnce sync.Once
	rsaPriv  *rsa.PrivateKey
	ecPriv   *ecdsa.PrivateKey
)

func testKeys(t testing.TB) {
	t.Helper()
	keysOnce.Do(func() {
		var err error
		if rsaPriv, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
		if ecPriv, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
			panic(err)
		}
	})
}

func b64(v any) string {
	raw, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func claims(extra map[string]any) map[string]any {
	c := map[string]any{"sub": "u1", "exp": now.Add(time.Hour).Unix()}
	for k, v := range extra {
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
	}
	return c
}

func signHS(key []byte, header, cl any) string {
	body := b64(header) + "." + b64(cl)
	m := hmac.New(sha256.New, key)
	m.Write([]byte(body))
	return body + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func signRS(key *rsa.PrivateKey, header, cl any) string {
	body := b64(header) + "." + b64(cl)
	sum := sha256.Sum256([]byte(body))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	return body + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func signES(key *ecdsa.PrivateKey, header, cl any) string {
	body := b64(header) + "." + b64(cl)
	sum := sha256.Sum256([]byte(body))
	r, s, _ := ecdsa.Sign(rand.Reader, key, sum[:])
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return body + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func req(headers map[string]string) *http.Request {
	r := httptest.NewRequest("POST", "/v1/f/op", nil) // RemoteAddr 192.0.2.1:1234
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	return r
}

func bearerReq(tok string) *http.Request {
	return req(map[string]string{"Authorization": "Bearer " + tok})
}

func mustChain(t testing.TB, cfg Config, opts ...Option) *Chain {
	t.Helper()
	c, err := New(cfg, append([]Option{WithClock(clock), WithLogger(quiet)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func hs256(name, issuer string) ProviderConfig {
	return ProviderConfig{Name: name, JWT: &JWTConfig{Algorithm: "HS256", Secret: secret, Issuer: issuer}}
}

// ---- config ----

func TestParseGoodConfig(t *testing.T) {
	dir := t.TempDir()
	cfg, err := Parse([]byte(`
providers:
  - name: idp
    jwt:
      algorithm: RS256
      jwks_url: https://login.example.com/jwks.json
      jwks_refresh: 30m
      issuer: https://login.example.com
      audience: kernel
      claims: {subject: email, scopes: scp}
      operator_role: staff
  - name: partners
    api_key:
      keys_file: keys.yaml
  - name: gateway
    trusted_header:
      header: X-Authenticated-User
      from_cidrs: [10.0.0.0/8, "fd00::/8"]
  - name: legacy
    bearer_token:
      token_env: KERNEL_USER_TOKEN
`), dir)
	if err != nil {
		t.Fatal(err)
	}
	p := cfg.Providers
	if len(p) != 4 || p[0].JWT.JWKSRefresh != 30*time.Minute || p[0].JWT.Claims.Subject != "email" {
		t.Fatalf("decoded %+v / %+v", p, p[0].JWT)
	}
	if p[1].APIKey.KeysFile != filepath.Join(dir, "keys.yaml") {
		t.Fatalf("keys_file must be taken from the config's directory, got %s", p[1].APIKey.KeysFile)
	}
}

func TestParseRejectsMistakes(t *testing.T) {
	cases := map[string]string{
		"unknown top field":        "providers: []\nextra: 1",
		"no providers":             "providers: []",
		"field under wrong type":   "providers:\n- name: a\n  jwt: {algorithm: HS256, secret_env: S, keys_file: x}",
		"type field":               "providers:\n- name: a\n  type: jwt",
		"two types":                "providers:\n- name: a\n  jwt: {algorithm: HS256, secret_env: S}\n  api_key: {keys_file: k}",
		"no type":                  "providers:\n- name: a",
		"bad name":                 "providers:\n- name: Bad Name\n  api_key: {keys_file: k}",
		"duplicate name":           "providers:\n- name: a\n  api_key: {keys_file: k}\n- name: a\n  api_key: {keys_file: k, header: X-Other}",
		"no algorithm":             "providers:\n- name: a\n  jwt: {secret_env: S}",
		"unsupported algorithm":    "providers:\n- name: a\n  jwt: {algorithm: HS512, secret_env: S}",
		"HS256 with jwks":          "providers:\n- name: a\n  jwt: {algorithm: HS256, secret_env: S, jwks_url: 'https://x/j'}",
		"RS256 without jwks":       "providers:\n- name: a\n  jwt: {algorithm: RS256}",
		"RS256 with secret":        "providers:\n- name: a\n  jwt: {algorithm: RS256, secret_env: S, jwks_url: 'https://x/j'}",
		"plain http jwks":          "providers:\n- name: a\n  jwt: {algorithm: RS256, jwks_url: 'http://idp.example.com/j'}",
		"short refresh":            "providers:\n- name: a\n  jwt: {algorithm: RS256, jwks_url: 'https://x/j', jwks_refresh: 10s}",
		"two jwt, one issuer":      "providers:\n- name: a\n  jwt: {algorithm: HS256, secret_env: S, issuer: x}\n- name: b\n  jwt: {algorithm: HS256, secret_env: S}",
		"two jwt, same issuer":     "providers:\n- name: a\n  jwt: {algorithm: HS256, secret_env: S, issuer: x}\n- name: b\n  jwt: {algorithm: HS256, secret_env: T, issuer: x}",
		"api key in Authorization": "providers:\n- name: a\n  api_key: {keys_file: k, header: authorization}",
		"no keys file":             "providers:\n- name: a\n  api_key: {}",
		"header shared":            "providers:\n- name: a\n  api_key: {keys_file: k, header: X-Id}\n- name: b\n  trusted_header: {header: x-id, from_cidrs: [10.0.0.0/8]}",
		"no cidrs":                 "providers:\n- name: a\n  trusted_header: {header: X-User}",
		"bad cidr":                 "providers:\n- name: a\n  trusted_header: {header: X-User, from_cidrs: [10.0.0.0]}",
		"bad header name":          "providers:\n- name: a\n  trusted_header: {header: 'X User', from_cidrs: [10.0.0.0/8]}",
		"bearer without env":       "providers:\n- name: a\n  bearer_token: {}",
		"bearer bad scope":         "providers:\n- name: a\n  bearer_token: {token_env: T, scopes: ['bad scope']}",
	}
	for name, src := range cases {
		if _, err := Parse([]byte(src), "."); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestNewChecksSecretsAndFiles(t *testing.T) {
	env := func(vals map[string]string) Option {
		return WithEnv(func(k string) (string, bool) { v, ok := vals[k]; return v, ok })
	}
	jwtEnv := Config{Providers: []ProviderConfig{{Name: "a", JWT: &JWTConfig{Algorithm: "HS256", SecretEnv: "S"}}}}
	if _, err := New(jwtEnv, env(nil)); err == nil || !strings.Contains(err.Error(), "S is not set") {
		t.Errorf("missing secret: %v", err)
	}
	if _, err := New(jwtEnv, env(map[string]string{"S": "short"})); err == nil || !strings.Contains(err.Error(), "32 bytes") {
		t.Errorf("short secret: %v", err)
	}
	if _, err := New(jwtEnv, env(map[string]string{"S": string(secret)})); err != nil {
		t.Errorf("good secret: %v", err)
	}
	if _, err := New(jwtEnv, env(nil), WithoutSecrets()); err != nil {
		t.Errorf("WithoutSecrets must not read the environment: %v", err)
	}
	bt := Config{Providers: []ProviderConfig{{Name: "b", BearerToken: &BearerTokenConfig{TokenEnv: "T"}}}}
	if _, err := New(bt, env(map[string]string{"T": "too-short"})); err == nil {
		t.Error("a bearer token under 16 characters must be refused")
	}
	missing := Config{Providers: []ProviderConfig{{Name: "k", APIKey: &APIKeyConfig{KeysFile: filepath.Join(t.TempDir(), "nope.yaml")}}}}
	if _, err := New(missing); err == nil {
		t.Error("a missing keys file must stop startup")
	}
	if c, err := New(Config{}); err != nil || c.Authenticate(req(nil)) != (sdk.Caller{}) {
		t.Errorf("an empty config means everyone is anonymous: %v", err)
	}
}

// ---- HS256 ----

func TestHS256(t *testing.T) {
	c := mustChain(t, Config{Providers: []ProviderConfig{hs256("idp", "me")}})
	hs := map[string]string{"alg": "HS256", "typ": "JWT"}
	cases := []struct {
		name string
		tok  string
		want sdk.Caller
	}{
		{"user", signHS(secret, hs, claims(map[string]any{"iss": "me"})), sdk.Caller{Kind: sdk.EndUser, Subject: "u1"}},
		{"operator by role string", signHS(secret, hs, claims(map[string]any{"iss": "me", "role": "operator"})), sdk.Caller{Kind: sdk.Operator, Subject: "u1"}},
		{"operator by role list", signHS(secret, hs, claims(map[string]any{"iss": "me", "role": []string{"x", "operator"}})), sdk.Caller{Kind: sdk.Operator, Subject: "u1"}},
		{"tenant and scopes", signHS(secret, hs, claims(map[string]any{"iss": "me", "tenant": "acme", "scope": "b:1 a:1"})), sdk.Caller{Kind: sdk.EndUser, Subject: "u1", Tenant: "acme", Scopes: "a:1 b:1"}},
		{"wrong issuer is not claimed", signHS(secret, hs, claims(map[string]any{"iss": "other"})), sdk.Caller{}},
		{"expired", signHS(secret, hs, claims(map[string]any{"iss": "me", "exp": now.Unix()})), sdk.Caller{}},
		{"no exp", signHS(secret, hs, claims(map[string]any{"iss": "me", "exp": nil})), sdk.Caller{}},
		{"not yet valid", signHS(secret, hs, claims(map[string]any{"iss": "me", "nbf": now.Add(time.Minute).Unix()})), sdk.Caller{}},
		{"no subject", signHS(secret, hs, claims(map[string]any{"iss": "me", "sub": nil})), sdk.Caller{}},
		{"bad tenant", signHS(secret, hs, claims(map[string]any{"iss": "me", "tenant": "a b"})), sdk.Caller{}},
		{"scope wrong type", signHS(secret, hs, claims(map[string]any{"iss": "me", "scope": 7})), sdk.Caller{}},
		{"role wrong type", signHS(secret, hs, claims(map[string]any{"iss": "me", "role": 7})), sdk.Caller{}},
		{"wrong secret", signHS([]byte("another-secret-another-secret-xx"), hs, claims(map[string]any{"iss": "me"})), sdk.Caller{}},
		{"alg none", b64(map[string]string{"alg": "none"}) + "." + b64(claims(map[string]any{"iss": "me"})) + ".", sdk.Caller{}},
		{"alg swapped", signHS(secret, map[string]string{"alg": "HS512"}, claims(map[string]any{"iss": "me"})), sdk.Caller{}},
		{"crit header", signHS(secret, map[string]any{"alg": "HS256", "crit": []string{"x"}}, claims(map[string]any{"iss": "me"})), sdk.Caller{}},
	}
	for _, tc := range cases {
		if got := c.Authenticate(bearerReq(tc.tok)); got != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestAudienceAndClaimNames(t *testing.T) {
	p := hs256("idp", "")
	p.JWT.Audience = "kernel"
	p.JWT.Claims = ClaimNames{Subject: "email", Tenant: "org", Scopes: "scp", Role: "roles"}
	p.JWT.OperatorRole = "staff"
	c := mustChain(t, Config{Providers: []ProviderConfig{p}})
	hs := map[string]string{"alg": "HS256"}
	base := map[string]any{"sub": nil, "email": "a@x.io", "org": "acme", "scp": []string{"r:1"}, "roles": []string{"staff"}}
	with := func(k string, v any) map[string]any {
		m := map[string]any{}
		for a, b := range base {
			m[a] = b
		}
		m[k] = v
		return claims(m)
	}
	want := sdk.Caller{Kind: sdk.Operator, Subject: "a@x.io", Tenant: "acme", Scopes: "r:1"}
	if got := c.Authenticate(bearerReq(signHS(secret, hs, with("aud", "kernel")))); got != want {
		t.Errorf("aud string: %+v", got)
	}
	if got := c.Authenticate(bearerReq(signHS(secret, hs, with("aud", []string{"other", "kernel"})))); got != want {
		t.Errorf("aud list: %+v", got)
	}
	for name, aud := range map[string]any{"wrong": "other", "missing": nil} {
		if got := c.Authenticate(bearerReq(signHS(secret, hs, with("aud", aud)))); got != (sdk.Caller{}) {
			t.Errorf("aud %s: %+v", name, got)
		}
	}
}

// ---- JWKS: RS256 and ES256 ----

type jwksServer struct {
	*httptest.Server
	hits atomic.Int32
	mu   sync.Mutex
	body string
}

func newJWKS(t *testing.T, keys ...map[string]any) *jwksServer {
	s := &jwksServer{}
	s.set(keys...)
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s.hits.Add(1)
		s.mu.Lock()
		defer s.mu.Unlock()
		io.WriteString(w, s.body)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *jwksServer) set(keys ...map[string]any) {
	raw, _ := json.Marshal(map[string]any{"keys": keys})
	s.mu.Lock()
	s.body = string(raw)
	s.mu.Unlock()
}

func rsaJWK(kid string, k *rsa.PublicKey) map[string]any {
	return map[string]any{"kty": "RSA", "kid": kid, "use": "sig", "alg": "RS256",
		"n": base64.RawURLEncoding.EncodeToString(k.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.E)).Bytes())}
}

func ecJWK(kid string, k *ecdsa.PublicKey) map[string]any {
	b, err := k.Bytes() // 0x04, then X and Y of 32 bytes each
	if err != nil {
		panic(err)
	}
	x, y := b[1:33], b[33:65]
	return map[string]any{"kty": "EC", "kid": kid, "crv": "P-256",
		"x": base64.RawURLEncoding.EncodeToString(x), "y": base64.RawURLEncoding.EncodeToString(y)}
}

func jwksChain(t *testing.T, alg, url string) *Chain {
	t.Helper()
	c := mustChain(t, Config{Providers: []ProviderConfig{{Name: "idp", JWT: &JWTConfig{
		Algorithm: alg, JWKSURL: url, JWKSMinRefresh: time.Nanosecond}}}})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c.Start(ctx)
	return c
}

func TestRS256AndES256(t *testing.T) {
	testKeys(t)
	user := sdk.Caller{Kind: sdk.EndUser, Subject: "u1"}

	rs := newJWKS(t, rsaJWK("k1", &rsaPriv.PublicKey))
	c := jwksChain(t, "RS256", rs.URL)
	if got := c.Authenticate(bearerReq(signRS(rsaPriv, map[string]string{"alg": "RS256", "kid": "k1"}, claims(nil)))); got != user {
		t.Errorf("RS256: %+v", got)
	}
	for name, tok := range map[string]string{
		"no kid":                              signRS(rsaPriv, map[string]string{"alg": "RS256"}, claims(nil)),
		"alg ES256 claimed":                   signES(ecPriv, map[string]string{"alg": "ES256", "kid": "k1"}, claims(nil)),
		"HS256 with the public key as secret": signHS(rsaPriv.N.Bytes(), map[string]string{"alg": "HS256", "kid": "k1"}, claims(nil)),
		"jku to the attacker's key":           signRS(mustRSA(t), map[string]string{"alg": "RS256", "kid": "evil", "jku": "https://evil.example/jwks"}, claims(nil)),
	} {
		if got := c.Authenticate(bearerReq(tok)); got != (sdk.Caller{}) {
			t.Errorf("%s: accepted as %+v", name, got)
		}
	}

	es := newJWKS(t, ecJWK("e1", &ecPriv.PublicKey))
	ce := jwksChain(t, "ES256", es.URL)
	if got := ce.Authenticate(bearerReq(signES(ecPriv, map[string]string{"alg": "ES256", "kid": "e1"}, claims(nil)))); got != user {
		t.Errorf("ES256: %+v", got)
	}
}

func mustRSA(t *testing.T) *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestUnknownKidRefreshesInTheBackground(t *testing.T) {
	testKeys(t)
	s := newJWKS(t, ecJWK("old", &ecPriv.PublicKey))
	c := jwksChain(t, "ES256", s.URL)
	rotated, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	s.set(ecJWK("old", &ecPriv.PublicKey), ecJWK("new", &rotated.PublicKey)) // the provider rotates keys
	tok := signES(rotated, map[string]string{"alg": "ES256", "kid": "new"}, claims(nil))

	if got := c.Authenticate(bearerReq(tok)); got != (sdk.Caller{}) {
		t.Fatalf("the first request with a new kid is rejected, not held while keys load: %+v", got)
	}
	deadline := time.Now().Add(3 * time.Second)
	for c.Authenticate(bearerReq(tok)) == (sdk.Caller{}) {
		if time.Now().After(deadline) {
			t.Fatal("the new key never arrived")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestUnknownKidRefreshIsRateLimited(t *testing.T) {
	testKeys(t)
	s := newJWKS(t, ecJWK("k", &ecPriv.PublicKey))
	c := mustChain(t, Config{Providers: []ProviderConfig{{Name: "idp", JWT: &JWTConfig{
		Algorithm: "ES256", JWKSURL: s.URL}}}}) // default minRefresh: 5m on the fixed test clock
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.Start(ctx)
	for i := range 200 {
		c.Authenticate(bearerReq(signES(ecPriv, map[string]string{"alg": "ES256", "kid": "bogus-" + string(rune('a'+i%26))}, claims(nil))))
	}
	time.Sleep(50 * time.Millisecond)
	if n := s.hits.Load(); n != 1 {
		t.Fatalf("the JWKS was fetched %d times; a flood of unknown kids must not reach the identity provider", n)
	}
}

func TestBadJWKSKeepsOldKeys(t *testing.T) {
	testKeys(t)
	s := newJWKS(t, ecJWK("k", &ecPriv.PublicKey))
	c := jwksChain(t, "ES256", s.URL)
	s.set(map[string]any{"kty": "EC", "kid": "k2", "crv": "P-256", "use": "enc", "x": "AA", "y": "AA"})     // nothing usable
	c.Authenticate(bearerReq(signES(ecPriv, map[string]string{"alg": "ES256", "kid": "zzz"}, claims(nil)))) // triggers a refresh
	time.Sleep(100 * time.Millisecond)
	tok := signES(ecPriv, map[string]string{"alg": "ES256", "kid": "k"}, claims(nil))
	if got := c.Authenticate(bearerReq(tok)); got.Subject != "u1" {
		t.Fatalf("an unusable key set must not replace good keys: %+v", got)
	}
}

func TestParseJWKSFilters(t *testing.T) {
	testKeys(t)
	weak, _ := rsa.GenerateKey(rand.Reader, 1024)
	body, _ := json.Marshal(map[string]any{"keys": []map[string]any{
		rsaJWK("good", &rsaPriv.PublicKey),
		rsaJWK("", &rsaPriv.PublicKey),  // no kid
		rsaJWK("weak", &weak.PublicKey), // under 2048 bits
		ecJWK("ec", &ecPriv.PublicKey),  // wrong type for RS256
		func() map[string]any { k := rsaJWK("enc", &rsaPriv.PublicKey); k["use"] = "enc"; return k }(),
		func() map[string]any { k := rsaJWK("ps", &rsaPriv.PublicKey); k["alg"] = "PS256"; return k }(),
	}})
	keys, err := parseJWKS(body, "RS256")
	if err != nil || len(keys) != 1 || keys["good"] == nil {
		t.Fatalf("keys = %v, %v", keys, err)
	}
	offCurve := map[string]any{"keys": []map[string]any{{"kty": "EC", "kid": "x", "crv": "P-256",
		"x": base64.RawURLEncoding.EncodeToString(make([]byte, 32)), "y": base64.RawURLEncoding.EncodeToString(make([]byte, 32))}}}
	raw, _ := json.Marshal(offCurve)
	if _, err := parseJWKS(raw, "ES256"); err == nil {
		t.Fatal("a point off the curve must be refused")
	}
}

// ---- api_key ----

func hashHex(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])
}

func writeKeys(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAPIKeyAndReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys.yaml")
	writeKeys(t, path, "keys:\n- name: acme\n  sha256: "+hashHex("key-one")+"\n  subject: partner:acme\n  tenant: acme\n  scopes: [catalog:read]\n")
	c := mustChain(t, Config{Providers: []ProviderConfig{{Name: "partners", APIKey: &APIKeyConfig{KeysFile: path}}}})
	key := func(k string) sdk.Caller { return c.Authenticate(req(map[string]string{"X-Api-Key": k})) }

	want := sdk.Caller{Kind: sdk.EndUser, Subject: "partner:acme", Tenant: "acme", Scopes: "catalog:read"}
	if got := key("key-one"); got != want {
		t.Fatalf("good key: %+v", got)
	}
	if got := key("key-two"); got != (sdk.Caller{}) {
		t.Fatalf("unknown key: %+v", got)
	}

	writeKeys(t, path, "keys:\n- name: zed\n  sha256: "+hashHex("key-two")+"\n  subject: partner:zed\n  operator: true\n")
	if err := c.Reload(); err != nil {
		t.Fatal(err)
	}
	if key("key-one") != (sdk.Caller{}) || key("key-two") != (sdk.Caller{Kind: sdk.Operator, Subject: "partner:zed"}) {
		t.Fatal("reload must swap the keys: the old key revoked, the new one working")
	}

	writeKeys(t, path, "keys:\n- name: broken\n  sha256: nothex\n  subject: x\n")
	if err := c.Reload(); err == nil || !strings.Contains(err.Error(), "partners") {
		t.Fatalf("a broken file must be reported: %v", err)
	}
	if key("key-two").Subject != "partner:zed" {
		t.Fatal("a broken file must leave the old keys in use")
	}
}

func TestKeysFileMistakes(t *testing.T) {
	h := hashHex("k")
	cases := map[string]string{
		"unknown field": "keys:\n- name: a\n  sha256: " + h + "\n  subject: s\n  secret: x\n",
		"short hash":    "keys:\n- name: a\n  sha256: abcd\n  subject: s\n",
		"no subject":    "keys:\n- name: a\n  sha256: " + h + "\n",
		"no name":       "keys:\n- sha256: " + h + "\n  subject: s\n",
		"same name":     "keys:\n- name: a\n  sha256: " + h + "\n  subject: s\n- name: a\n  sha256: " + hashHex("j") + "\n  subject: s\n",
		"same key":      "keys:\n- name: a\n  sha256: " + h + "\n  subject: s\n- name: b\n  sha256: " + h + "\n  subject: s\n",
		"bad tenant":    "keys:\n- name: a\n  sha256: " + h + "\n  subject: s\n  tenant: 'a b'\n",
		"bad scope":     "keys:\n- name: a\n  sha256: " + h + "\n  subject: s\n  scopes: ['a b']\n",
	}
	for name, body := range cases {
		path := filepath.Join(t.TempDir(), "keys.yaml")
		writeKeys(t, path, body)
		if _, err := readKeysFile(path); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// ---- trusted_header ----

func TestTrustedHeader(t *testing.T) {
	c := mustChain(t, Config{Providers: []ProviderConfig{{Name: "gw", TrustedHeader: &TrustedHeaderConfig{
		Header: "X-User", TenantHeader: "X-Tenant", ScopesHeader: "X-Scopes", FromCIDRs: []string{"10.0.0.0/8", "fd00::/8"}}}}})
	from := func(addr string, h map[string]string) (*http.Request, sdk.Caller) {
		r := req(h)
		r.RemoteAddr = addr
		return r, c.Authenticate(r)
	}
	h := map[string]string{"X-User": "alice", "X-Tenant": "acme", "X-Scopes": "orders:read"}
	want := sdk.Caller{Kind: sdk.EndUser, Subject: "alice", Tenant: "acme", Scopes: "orders:read"}
	for _, addr := range []string{"10.1.2.3:5000", "[::ffff:10.1.2.3]:5000", "[fd00::1]:5000"} {
		if _, got := from(addr, h); got != want {
			t.Errorf("from %s: %+v", addr, got)
		}
	}
	for _, addr := range []string{"192.0.2.1:5000", "11.0.0.1:1", "@", ""} {
		r, got := from(addr, map[string]string{"X-User": "alice", "X-Tenant": "acme", "X-Scopes": "orders:read", "X-Forwarded-For": "10.0.0.1"})
		if got != (sdk.Caller{}) {
			t.Errorf("from %q: must be anonymous, got %+v", addr, got)
		}
		if r.Header.Get("X-User")+r.Header.Get("X-Tenant")+r.Header.Get("X-Scopes") != "" {
			t.Errorf("from %q: identity headers must be stripped", addr)
		}
	}
	if _, got := from("10.0.0.1:1", map[string]string{"X-User": "alice", "X-Tenant": "a b"}); got != (sdk.Caller{}) {
		t.Errorf("bad tenant: %+v", got)
	}
	if _, got := from("10.0.0.1:1", map[string]string{"X-User": "al\nice"}); got != (sdk.Caller{}) {
		t.Errorf("control character in subject: %+v", got)
	}
}

// ---- bearer_token ----

func TestBearerToken(t *testing.T) {
	c := mustChain(t, Config{Providers: []ProviderConfig{
		hs256("idp", ""),
		{Name: "legacy", BearerToken: &BearerTokenConfig{Token: "tok", Scopes: []string{"a:b"}}},
	}})
	if got := c.Authenticate(bearerReq("tok")); got != (sdk.Caller{Kind: sdk.EndUser, Subject: "user", Scopes: "a:b"}) {
		t.Errorf("good token: %+v", got)
	}
	for _, tok := range []string{"nope", "tok "} {
		if got := c.Authenticate(bearerReq(tok)); got != (sdk.Caller{}) {
			t.Errorf("%q: %+v", tok, got)
		}
	}
	if got := c.Authenticate(req(map[string]string{"Authorization": "Basic dG9r"})); got != (sdk.Caller{}) {
		t.Errorf("not a bearer: %+v", got)
	}
}

// ---- the chain ----

func TestFirstClaimantDecidesWithNoFallThrough(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys.yaml")
	writeKeys(t, path, "keys:\n- name: a\n  sha256: "+hashHex("good-key")+"\n  subject: partner\n")
	apiKey := ProviderConfig{Name: "keys", APIKey: &APIKeyConfig{KeysFile: path}}
	gateway := ProviderConfig{Name: "gw", TrustedHeader: &TrustedHeaderConfig{Header: "X-User", FromCIDRs: []string{"10.0.0.0/8"}}}
	both := func(c *Chain, key string) sdk.Caller {
		r := req(map[string]string{"X-Api-Key": key, "X-User": "alice"})
		r.RemoteAddr = "10.0.0.5:1"
		return c.Authenticate(r)
	}

	keysFirst := mustChain(t, Config{Providers: []ProviderConfig{apiKey, gateway}})
	if got := both(keysFirst, "good-key"); got.Subject != "partner" {
		t.Errorf("the first provider that claims decides: %+v", got)
	}
	if got := both(keysFirst, "bad-key"); got != (sdk.Caller{}) {
		t.Errorf("a rejected key must not fall through to the gateway header: %+v", got)
	}
	gatewayFirst := mustChain(t, Config{Providers: []ProviderConfig{gateway, apiKey}})
	if got := both(gatewayFirst, "bad-key"); got.Subject != "alice" {
		t.Errorf("order is the config's: %+v", got)
	}
}

func TestMetrics(t *testing.T) {
	c := mustChain(t, Config{Providers: []ProviderConfig{hs256("idp", "")}})
	good := signHS(secret, map[string]string{"alg": "HS256"}, claims(nil))
	c.Authenticate(bearerReq(good))
	c.Authenticate(bearerReq(good))
	c.Authenticate(bearerReq(signHS([]byte("wrong-wrong-wrong-wrong-wrong-xx"), map[string]string{"alg": "HS256"}, claims(nil))))
	c.Authenticate(req(nil))
	var b strings.Builder
	c.WritePrometheus(&b)
	for _, want := range []string{
		`kernel_auth_requests_total{provider="idp",result="accepted"} 2`,
		`kernel_auth_requests_total{provider="idp",result="rejected"} 1`,
		`kernel_auth_requests_total{provider="",result="none"} 1`,
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("metrics lack %s:\n%s", want, b.String())
		}
	}
	if got := strings.Join(c.Names(), ","); got != "idp" {
		t.Errorf("Names = %s", got)
	}
}

func TestRejectionsNeverLogTheCredential(t *testing.T) {
	var logs strings.Builder
	l := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c := mustChain(t, Config{Providers: []ProviderConfig{hs256("idp", ""),
		{Name: "legacy", BearerToken: &BearerTokenConfig{Token: "the-real-token"}}}}, WithLogger(l))
	bad := signHS([]byte("wrong-wrong-wrong-wrong-wrong-xx"), map[string]string{"alg": "HS256"}, claims(nil))
	c.Authenticate(bearerReq(bad))
	c.Authenticate(bearerReq("guessed-token-value"))
	if strings.Contains(logs.String(), bad) || strings.Contains(logs.String(), "guessed-token-value") || !strings.Contains(logs.String(), "provider=idp") {
		t.Fatalf("logs: %s", logs.String())
	}
}

// ---- benchmarks: Authenticate alone, per provider ----

func BenchmarkHS256(b *testing.B) {
	c := mustChain(b, Config{Providers: []ProviderConfig{hs256("idp", "")}})
	r := bearerReq(signHS(secret, map[string]string{"alg": "HS256"}, claims(map[string]any{"scope": "a:1 b:2"})))
	for b.Loop() {
		c.Authenticate(r)
	}
}

func BenchmarkRS256(b *testing.B) {
	testKeys(b)
	c := mustChain(b, Config{Providers: []ProviderConfig{{Name: "idp", JWT: &JWTConfig{Algorithm: "RS256", JWKSURL: "https://unused.example/j"}}}})
	c.providers[0].(*jwtProvider).keys.keys = map[string]any{"k": &rsaPriv.PublicKey}
	r := bearerReq(signRS(rsaPriv, map[string]string{"alg": "RS256", "kid": "k"}, claims(nil)))
	for b.Loop() {
		c.Authenticate(r)
	}
}

func BenchmarkES256(b *testing.B) {
	testKeys(b)
	c := mustChain(b, Config{Providers: []ProviderConfig{{Name: "idp", JWT: &JWTConfig{Algorithm: "ES256", JWKSURL: "https://unused.example/j"}}}})
	c.providers[0].(*jwtProvider).keys.keys = map[string]any{"k": &ecPriv.PublicKey}
	r := bearerReq(signES(ecPriv, map[string]string{"alg": "ES256", "kid": "k"}, claims(nil)))
	for b.Loop() {
		c.Authenticate(r)
	}
}

func BenchmarkAPIKey(b *testing.B) {
	path := filepath.Join(b.TempDir(), "keys.yaml")
	os.WriteFile(path, []byte("keys:\n- name: a\n  sha256: "+hashHex("the-key")+"\n  subject: s\n"), 0o600)
	c := mustChain(b, Config{Providers: []ProviderConfig{{Name: "k", APIKey: &APIKeyConfig{KeysFile: path}}}})
	r := req(map[string]string{"X-Api-Key": "the-key"})
	for b.Loop() {
		c.Authenticate(r)
	}
}

func BenchmarkTrustedHeader(b *testing.B) {
	c := mustChain(b, Config{Providers: []ProviderConfig{{Name: "gw", TrustedHeader: &TrustedHeaderConfig{Header: "X-User", FromCIDRs: []string{"10.0.0.0/8"}}}}})
	r := req(map[string]string{"X-User": "alice"})
	r.RemoteAddr = "10.0.0.1:1"
	for b.Loop() {
		c.Authenticate(r)
	}
}

func BenchmarkNoCredential(b *testing.B) {
	c := mustChain(b, Config{Providers: []ProviderConfig{hs256("idp", ""), {Name: "gw", TrustedHeader: &TrustedHeaderConfig{Header: "X-User", FromCIDRs: []string{"10.0.0.0/8"}}}}})
	r := req(nil)
	for b.Loop() {
		c.Authenticate(r)
	}
}

// The chain uses claimVerify; Claims then Verify must give the same answers.
func TestJWTProviderInterfaceMatchesClaimVerify(t *testing.T) {
	c := mustChain(t, Config{Providers: []ProviderConfig{hs256("idp", "me")}})
	p := c.providers[0]
	hs := map[string]string{"alg": "HS256"}
	for _, tok := range []string{
		signHS(secret, hs, claims(map[string]any{"iss": "me"})),
		signHS(secret, hs, claims(map[string]any{"iss": "other"})),
		signHS(secret, hs, claims(map[string]any{"iss": "me", "exp": nil})),
		"not-a-jwt", "a.b.c.d",
	} {
		r := bearerReq(tok)
		claimed, want, wantErr := p.(claimVerifier).claimVerify(r)
		if p.Claims(r) != claimed {
			t.Errorf("%.20s: Claims disagrees", tok)
			continue
		}
		if claimed {
			got, err := p.Verify(r)
			if got != want || (err == nil) != (wantErr == nil) {
				t.Errorf("%.20s: Verify = %+v, %v; claimVerify = %+v, %v", tok, got, err, want, wantErr)
			}
		}
	}
}

// Finding 3: the chain names the headers the kernel must protect.
func TestCredentialHeaders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys.yaml")
	writeKeys(t, path, "keys: []\n")
	c := mustChain(t, Config{Providers: []ProviderConfig{
		hs256("idp", ""),
		{Name: "keys", APIKey: &APIKeyConfig{KeysFile: path, Header: "x-partner-key"}},
		{Name: "gw", TrustedHeader: &TrustedHeaderConfig{Header: "X-User", TenantHeader: "X-Tenant", FromCIDRs: []string{"10.0.0.0/8"}}},
	}})
	if got := strings.Join(c.CredentialHeaders(), ","); got != "X-Partner-Key,X-User,X-Tenant" {
		t.Fatalf("CredentialHeaders = %s", got)
	}
}

// Finding 5: a second bearer_token provider would never be reached.
func TestOnlyOneBearerToken(t *testing.T) {
	_, err := Parse([]byte("providers:\n- name: a\n  bearer_token: {token_env: A}\n- name: b\n  bearer_token: {token_env: B}\n"), ".")
	if err == nil || !strings.Contains(err.Error(), "only one bearer_token") {
		t.Fatalf("err = %v", err)
	}
}

// Finding 8: an exp or nbf outside the int64 range is refused on every CPU.
func TestHugeNumericDatesAreRefused(t *testing.T) {
	c := mustChain(t, Config{Providers: []ProviderConfig{hs256("idp", "")}})
	hs := map[string]string{"alg": "HS256"}
	for name, cl := range map[string]map[string]any{
		"huge exp":     claims(map[string]any{"exp": 1e300}),
		"exp at 2^63":  claims(map[string]any{"exp": 9.223372036854775808e18}),
		"huge nbf":     claims(map[string]any{"nbf": 1e300}),
		"negative nbf": claims(map[string]any{"nbf": -1e300}),
	} {
		if got := c.Authenticate(bearerReq(signHS(secret, hs, cl))); got != (sdk.Caller{}) {
			t.Errorf("%s: accepted as %+v", name, got)
		}
	}
}

func TestKeysShowUseAndCanBeRevoked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys.yaml")
	writeKeys(t, path, "keys:\n- name: acme\n  sha256: "+hashHex("key-one")+"\n  subject: partner:acme\n  scopes: [catalog:read]\n- name: idle\n  sha256: "+hashHex("key-two")+"\n  subject: partner:idle\n")
	c := mustChain(t, Config{Providers: []ProviderConfig{{Name: "partners", APIKey: &APIKeyConfig{KeysFile: path}}}})
	use := func(k string) sdk.Caller { return c.Authenticate(req(map[string]string{"X-Api-Key": k})) }
	use("key-one")
	use("key-one")
	byName := map[string]KeyStatus{}
	for _, k := range c.Keys() {
		byName[k.Name] = k
	}
	if byName["acme"].Requests != 2 || byName["acme"].LastUsed.IsZero() || byName["acme"].Subject != "partner:acme" {
		t.Fatalf("use must be counted: %+v", byName["acme"])
	}
	if !byName["idle"].LastUsed.IsZero() || byName["idle"].Requests != 0 {
		t.Fatalf("an unused key shows no use: %+v", byName["idle"])
	}
	// Revoke: the key stops, and a reload (the file is read again) brings it back, with its counts.
	if !c.RevokeKey("acme") || c.RevokeKey("nobody") {
		t.Fatal("revoke must find the key by name")
	}
	if use("key-one") != (sdk.Caller{}) {
		t.Fatal("a revoked key must be refused")
	}
	if !c.Keys()[0].Revoked {
		t.Fatal("the list must say that it is revoked")
	}
	if err := c.Reload(); err != nil {
		t.Fatal(err)
	}
	if use("key-one").Subject != "partner:acme" {
		t.Fatal("reading the keys file again ends a revoke")
	}
	for _, k := range c.Keys() {
		if k.Name == "acme" && k.Requests < 3 {
			t.Fatalf("the counts must survive a reload: %d", k.Requests)
		}
	}
}
