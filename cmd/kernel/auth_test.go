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

func callerFor(c authConfig, token string) sdk.Caller {
	r, _ := http.NewRequest("POST", "/", nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return c.authenticator()(r)
}

func TestJWT(t *testing.T) {
	secret := []byte("s3cret-s3cret-s3cret")
	cfg := authConfig{JWTSecret: secret, Issuer: "me", Now: func() time.Time { return testNow }}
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
		{"wrong secret", sign([]byte("another-secret-value"), hs, jwtClaims{Sub: "u1", Iss: "me", Exp: exp}), sdk.Caller{}},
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

func TestLegacyUserToken(t *testing.T) {
	cfg := authConfig{UserToken: "tok"}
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
