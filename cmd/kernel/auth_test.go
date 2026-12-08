// cmd/kernel/auth_test.go

package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gopcorn/kernel/kernel/auth"
	"github.com/gopcorn/kernel/sdk"
)

var testNow = time.Unix(1_800_000_000, 0)

func b64(v any) string {
	raw, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func sign(secret []byte, header, claims any) string {
	body := b64(header) + "." + b64(claims)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(body))
	return body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// jwtClaims is the claim set these tests sign.
type jwtClaims struct {
	Sub    string `json:"sub"`
	Iss    string `json:"iss"`
	Role   string `json:"role"`
	Tenant string `json:"tenant"`
	Exp    int64  `json:"exp"`
	Nbf    int64  `json:"nbf"`
}

// authenticator builds the chain the older variables map to, with the
// test clock. These tests prove the mapping behaves as the old code did.
func (c authConfig) authenticator() func(*http.Request) sdk.Caller {
	chain, err := auth.New(c.config(), auth.WithClock(func() time.Time { return testNow }))
	if err != nil {
		panic(err)
	}
	return chain.Authenticate
}

func callerFor(c authConfig, token string) sdk.Caller {
	r, _ := http.NewRequest("POST", "/", nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return c.authenticator()(r)
}

func TestJWT(t *testing.T) {
	secret := []byte("s3cret-s3cret-s3cret-s3cret-s3cr") // the minimum is 32 bytes
	cfg := authConfig{JWTSecret: secret, Issuer: "me"}
	hs := map[string]string{"alg": "HS256", "typ": "JWT"}
	exp := testNow.Add(time.Hour).Unix()

	cases := []struct {
		name  string
		token string
		want  sdk.Caller
	}{
		{"user", sign(secret, hs, jwtClaims{Sub: "u1", Iss: "me", Exp: exp}), sdk.Caller{Kind: sdk.EndUser, Subject: "u1"}},
		{"operator", sign(secret, hs, jwtClaims{Sub: "ops", Iss: "me", Role: "operator", Exp: exp}), sdk.Caller{Kind: sdk.Operator, Subject: "ops"}},
		{"expired", sign(secret, hs, jwtClaims{Sub: "u1", Iss: "me", Exp: testNow.Add(-time.Second).Unix()}), sdk.Caller{}},
		{"no exp", sign(secret, hs, jwtClaims{Sub: "u1", Iss: "me"}), sdk.Caller{}},
		{"not yet valid", sign(secret, hs, jwtClaims{Sub: "u1", Iss: "me", Exp: exp, Nbf: exp}), sdk.Caller{}},
		{"wrong issuer", sign(secret, hs, jwtClaims{Sub: "u1", Iss: "other", Exp: exp}), sdk.Caller{}},
		{"no subject", sign(secret, hs, jwtClaims{Iss: "me", Exp: exp}), sdk.Caller{}},
		{"wrong secret", sign([]byte("another-secret-value-another-secret"), hs, jwtClaims{Sub: "u1", Iss: "me", Exp: exp}), sdk.Caller{}},
		{"alg none", b64(map[string]string{"alg": "none"}) + "." + b64(jwtClaims{Sub: "u1", Iss: "me", Exp: exp}) + ".", sdk.Caller{}},
		{"alg swapped", sign(secret, map[string]string{"alg": "HS512"}, jwtClaims{Sub: "u1", Iss: "me", Exp: exp}), sdk.Caller{}},
		{"garbage", "a.b.c", sdk.Caller{}},
		{"two parts", "a.b", sdk.Caller{}},
		{"empty", "", sdk.Caller{}},
	}
	for _, tc := range cases {
		if got := callerFor(cfg, tc.token); got != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestJWTScopes(t *testing.T) {
	secret := []byte("s3cret-s3cret-s3cret-s3cret-s3cr")
	cfg := authConfig{JWTSecret: secret}
	hs := map[string]string{"alg": "HS256", "typ": "JWT"}
	exp := testNow.Add(time.Hour).Unix()
	claims := func(scope any) map[string]any {
		c := map[string]any{"sub": "u1", "exp": exp}
		if scope != nil {
			c["scope"] = scope
		}
		return c
	}
	cases := []struct {
		name  string
		scope any
		want  sdk.ScopeSet
	}{
		{"none", nil, ""},
		{"empty string", "", ""},
		{"one", "payments:refund", "payments:refund"},
		{"several, any order, repeats", "orders:read  payments:refund orders:read", "orders:read payments:refund"},
		{"list form", []string{"payments:refund", "orders:read"}, "orders:read payments:refund"},
		{"invalid names dropped", "ok:1 bad\"name", "ok:1"},
	}
	for _, tc := range cases {
		got := callerFor(cfg, sign(secret, hs, claims(tc.scope)))
		want := sdk.Caller{Kind: sdk.EndUser, Subject: "u1", Scopes: tc.want}
		if got != want {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, want)
		}
	}
	// A scope claim of the wrong type makes the token unreadable: anonymous, never partly trusted.
	if got := callerFor(cfg, sign(secret, hs, claims(42))); got != (sdk.Caller{}) {
		t.Errorf("numeric scope: got %+v, want anonymous", got)
	}
}

func TestLegacyUserToken(t *testing.T) {
	cfg := authConfig{UserToken: "tok"} // the old variable has no minimum length; config files do
	if c := callerFor(cfg, "tok"); c.Kind != sdk.EndUser {
		t.Fatalf("good token: %+v", c)
	}
	for _, tok := range []string{"", "nope"} {
		if c := callerFor(cfg, tok); c != (sdk.Caller{}) {
			t.Fatalf("%q should be anonymous, got %+v", tok, c)
		}
	}
	if c := callerFor(authConfig{}, ""); c != (sdk.Caller{}) {
		t.Fatal("an unset token must never match")
	}
	if c := (authConfig{}).authenticator()(mustReq("Bearer ")); c != (sdk.Caller{}) {
		t.Fatal("empty bearer must be anonymous")
	}
}

func mustReq(h string) *http.Request {
	r, _ := http.NewRequest("POST", "/", nil)
	r.Header.Set("Authorization", h)
	return r
}
