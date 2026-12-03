// cmd/kernel/auth.go

package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gopcorn/kernel/kernel"
	"github.com/gopcorn/kernel/sdk"
)

// authConfig says how the binary turns an HTTP request into a Caller.
type authConfig struct {
	// JWTSecret verifies HS256 tokens. Empty turns JWT sign-in off.
	JWTSecret []byte
	// Issuer, when set, must match the token's "iss".
	Issuer string
	// UserToken is the older single shared token ("an end user"). Empty = off.
	UserToken string
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// authenticator builds the kernel's Authenticate function. A request that
// proves nothing is anonymous; it is never an error.
func (c authConfig) authenticator() kernel.Authenticate {
	return func(r *http.Request) sdk.Caller {
		h := r.Header.Get("Authorization")
		token, ok := strings.CutPrefix(h, "Bearer ")
		if !ok || token == "" {
			return sdk.Caller{}
		}
		if len(c.JWTSecret) > 0 {
			if caller, ok := c.verifyJWT(token); ok {
				return caller
			}
		}
		if c.UserToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(c.UserToken)) == 1 {
			return sdk.Caller{Kind: sdk.EndUser, Subject: "user"}
		}
		return sdk.Caller{}
	}
}

type jwtClaims struct {
	Sub    string `json:"sub"`
	Iss    string `json:"iss"`
	Role   string `json:"role"` // "operator" or anything else (an end user)
	Tenant string `json:"tenant"`
	Exp    int64  `json:"exp"`
	Nbf    int64  `json:"nbf"`
}

// verifyJWT checks an HS256 token: the header must name HS256 (so "alg":"none"
// and algorithm swaps are refused), the signature must match, and the token
// must be inside its exp/nbf window and carry a subject.
func (c authConfig) verifyJWT(token string) (sdk.Caller, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return sdk.Caller{}, false
	}
	var header struct {
		Alg string `json:"alg"`
	}
	if !decodePart(parts[0], &header) || header.Alg != "HS256" {
		return sdk.Caller{}, false
	}
	mac := hmac.New(sha256.New, c.JWTSecret)
	mac.Write([]byte(parts[0] + "." + parts[1]))
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(sig, mac.Sum(nil)) {
		return sdk.Caller{}, false
	}
	var cl jwtClaims
	if !decodePart(parts[1], &cl) || cl.Sub == "" {
		return sdk.Caller{}, false
	}
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	t := now().Unix()
	if cl.Exp == 0 || t >= cl.Exp || (cl.Nbf != 0 && t < cl.Nbf) {
		return sdk.Caller{}, false // tokens must expire
	}
	if c.Issuer != "" && cl.Iss != c.Issuer {
		return sdk.Caller{}, false
	}
	if cl.Tenant != "" && !kernel.ValidTenant(cl.Tenant) {
		return sdk.Caller{}, false // a malformed tenant would end up in keys and logs
	}
	kind := sdk.EndUser
	if cl.Role == "operator" {
		kind = sdk.Operator
	}
	return sdk.Caller{Kind: kind, Subject: cl.Sub, Tenant: cl.Tenant}, true
}

func decodePart(s string, v any) bool {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil && json.Unmarshal(raw, v) == nil
}
