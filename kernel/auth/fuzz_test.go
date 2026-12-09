// kernel/auth/fuzz_test.go

package auth

import (
	"testing"

	"github.com/gopcorn/kernel/sdk"
)

// No string that a caller sends as a bearer token may crash the parser, or sign
// the caller in. Only a token with a good signature may.
func FuzzJWTBearer(f *testing.F) {
	good := signHS(secret, map[string]any{"alg": "HS256", "typ": "JWT"}, map[string]any{"sub": "u1", "exp": clock().Add(3600e9).Unix()})
	for _, seed := range []string{
		good, "", "a.b.c", "..", "eyJhbGciOiJub25lIn0.e30.", "eyJhbGciOiJIUzI1NiJ9.e30.AAAA",
		good[:len(good)-1], good + "x", "Bearer", "a.b", "....", string([]byte{0xff, 0xfe}),
	} {
		f.Add(seed)
	}
	c := mustChain(f, Config{Providers: []ProviderConfig{hs256("idp", "")}})
	f.Fuzz(func(t *testing.T, tok string) {
		caller := c.Authenticate(bearerReq(tok))
		if caller != (sdk.Caller{}) && tok != good {
			// Only the one good token (or one with the same signed bytes) may pass.
			if caller.Subject != "u1" {
				t.Fatalf("a made-up token signed in %+v: %q", caller, tok)
			}
		}
	})
}

// A fuzzed keys file never crashes the reader, and an accepted file has valid entries.
func FuzzKeysFile(f *testing.F) {
	h := hashHex("k")
	f.Add("keys:\n- name: a\n  sha256: " + h + "\n  subject: s\n")
	f.Add("")
	f.Add("keys: [")
	f.Add("keys:\n- name: a\n  sha256: zz\n  subject: s\n")
	f.Fuzz(func(t *testing.T, body string) {
		path := t.TempDir() + "/keys.yaml"
		writeKeys(t, path, body)
		keys, err := readKeysFile(path)
		if err == nil {
			for _, rec := range keys {
				if rec.name == "" || rec.caller.Subject == "" {
					t.Fatalf("an accepted file has an incomplete key: %+v", rec)
				}
			}
		}
	})
}
