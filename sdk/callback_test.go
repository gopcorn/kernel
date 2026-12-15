package sdk_test

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gopcorn/kernel/sdk"
)

const cbSecret = "a-callback-secret-0123456789"

func cbEnv(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func cbGuard(t *testing.T, env map[string]string) sdk.GuardFunc {
	t.Helper()
	fn, err := sdk.SignedURL("CB_SECRET").Prepare(cbEnv(env))
	if err != nil {
		t.Fatal(err)
	}
	return fn
}

// check runs the guard on a signed URL as the kernel would: the path and the
// raw query of the request, and the time it arrived.
func check(fn sdk.GuardFunc, rawURL string, at time.Time) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	return fn(context.Background(), sdk.GuardRequest{Path: u.Path, Query: u.RawQuery, Time: at})
}

func TestSignedURLAcceptsAValidURLOnce(t *testing.T) {
	fn := cbGuard(t, map[string]string{"CB_SECRET": cbSecret})
	exp := time.Now().Add(time.Hour)
	u, err := sdk.SignCallbackURL([]byte(cbSecret), "https://api.example.com/", "/v1/pay/result", "p-1", exp)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(u, "https://api.example.com/v1/pay/result?") {
		t.Fatalf("url %s", u)
	}
	if err := check(fn, u, time.Now()); err != nil {
		t.Fatalf("a valid URL: %v", err)
	}
	id, e, err := sdk.ParseCallbackQuery(strings.SplitN(u, "?", 2)[1])
	if err != nil || id != "p-1" || e.Unix() != exp.Unix() {
		t.Fatalf("parsed %q %v %v", id, e, err)
	}
}

func TestSignedURLRefusesForgeriesAndExpiry(t *testing.T) {
	fn := cbGuard(t, map[string]string{"CB_SECRET": cbSecret})
	exp := time.Now().Add(time.Hour)
	good, _ := sdk.SignCallbackURL([]byte(cbSecret), "", "/v1/pay/result", "p-1", exp)
	other, _ := sdk.SignCallbackURL([]byte("another-secret-0123456789"), "", "/v1/pay/result", "p-1", exp)
	wrongOp, _ := sdk.SignCallbackURL([]byte(cbSecret), "", "/v1/pay/refund", "p-1", exp)
	cases := map[string]string{
		"a signature from another secret":  other,
		"a URL made for another operation": strings.Replace(wrongOp, "/refund", "/result", 1),
		"another ID":                       strings.Replace(good, "cb_id=p-1", "cb_id=p-2", 1),
		"a later expiry":                   strings.Replace(good, "cb_exp="+itoa(exp.Unix()), "cb_exp="+itoa(exp.Unix()+3600), 1),
		"no signature":                     strings.Split(good, "&cb_sig")[0],
		"a short signature":                good[:len(good)-4],
		"nothing at all":                   "/v1/pay/result",
		"a repeated ID":                    good + "&cb_id=p-9",
	}
	for name, u := range cases {
		if err := check(fn, u, time.Now()); err == nil {
			t.Errorf("%s was accepted: %s", name, u)
		}
	}
	// Expired.
	if err := check(fn, good, exp.Add(time.Second)); err == nil {
		t.Error("an expired URL was accepted")
	}
	// A URL for another operation is also refused on its own path.
	if err := check(fn, wrongOp, time.Now()); err != nil {
		t.Errorf("the URL on its own path: %v", err)
	}
	u, _ := url.Parse(good)
	if err := fn(context.Background(), sdk.GuardRequest{Path: "/v1/pay/refund", Query: u.RawQuery, Time: time.Now()}); err == nil {
		t.Error("the signature of /result worked on /refund")
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestSignedURLSecretRotation(t *testing.T) {
	const next = "the-next-callback-secret-0123456789"
	old, _ := sdk.SignCallbackURL([]byte(cbSecret), "", "/v1/pay/result", "p-1", time.Now().Add(time.Hour))
	both := cbGuard(t, map[string]string{"CB_SECRET": next, "CB_SECRET_PREVIOUS": cbSecret})
	if err := check(both, old, time.Now()); err != nil {
		t.Fatalf("a URL made with the previous secret during rotation: %v", err)
	}
	only := cbGuard(t, map[string]string{"CB_SECRET": next})
	if err := check(only, old, time.Now()); err == nil {
		t.Fatal("after rotation the old secret must not work")
	}
}

func TestSignCallbackURLRefusesBadInput(t *testing.T) {
	key := []byte(cbSecret)
	exp := time.Now().Add(time.Hour)
	for name, f := range map[string]func() error{
		"short key":     func() error { _, err := sdk.SignCallbackURL([]byte("short"), "", "/v1/a/b", "x", exp); return err },
		"no slash":      func() error { _, err := sdk.SignCallbackURL(key, "", "v1/a/b", "x", exp); return err },
		"query in path": func() error { _, err := sdk.SignCallbackURL(key, "", "/v1/a/b?x=1", "x", exp); return err },
		"empty ID":      func() error { _, err := sdk.SignCallbackURL(key, "", "/v1/a/b", "", exp); return err },
		"ID with a &":   func() error { _, err := sdk.SignCallbackURL(key, "", "/v1/a/b", "a&b", exp); return err },
		"in the past": func() error {
			_, err := sdk.SignCallbackURL(key, "", "/v1/a/b", "x", time.Now().Add(-time.Minute))
			return err
		},
		"too long": func() error {
			_, err := sdk.SignCallbackURL(key, "", "/v1/a/b", "x", time.Now().Add(30*24*time.Hour))
			return err
		},
	} {
		if f() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestSignedURLNeedsAShortEnoughSecretName(t *testing.T) {
	if _, err := sdk.SignedURL("CB_SECRET").Prepare(cbEnv(map[string]string{"CB_SECRET": "short"})); err == nil {
		t.Fatal("a short secret must stop startup")
	}
	if _, err := sdk.SignedURL("CB_SECRET").Prepare(cbEnv(nil)); err == nil {
		t.Fatal("a missing secret must stop startup")
	}
	if sdk.SignedURL("not a name").Err() == nil {
		t.Fatal("a bad secret name must be a mistake at build time")
	}
}

func TestCallbackNeedsAnAuthenticatingGuard(t *testing.T) {
	ok := func(context.Context, sdk.Request) sdk.Response { return sdk.Response{} }
	custom := sdk.Custom(nil, func(context.Context, sdk.GuardRequest) error { return nil })
	cases := []struct {
		name string
		op   sdk.Op
		fail bool
	}{
		{"no guard", sdk.Op{Name: "cb", Access: sdk.Public, Callback: true, Handle: ok}, true},
		{"only an address list", sdk.Op{Name: "cb", Access: sdk.Public, Callback: true, Guards: []sdk.Guard{sdk.AllowIPs("10.0.0.0/8")}, Handle: ok}, true},
		{"only a static key", sdk.Op{Name: "cb", Access: sdk.Public, Callback: true, Guards: []sdk.Guard{sdk.StaticKey("X-Key", "K_SECRET")}, Handle: ok}, true},
		{"internal", sdk.Op{Name: "cb", Access: sdk.Internal, Callback: true, Handle: ok}, true},
		{"a signed URL", sdk.Op{Name: "cb", Access: sdk.Public, Callback: true, Guards: []sdk.Guard{sdk.SignedURL("CB_SECRET")}, Handle: ok}, false},
		{"an HMAC", sdk.Op{Name: "cb", Access: sdk.Public, Callback: true, Guards: []sdk.Guard{sdk.HMACSHA256("X-Sig", "CB_SECRET", sdk.HMACOptions{})}, Handle: ok}, false},
		{"a custom guard", sdk.Op{Name: "cb", Access: sdk.Public, Callback: true, Guards: []sdk.Guard{custom}, Handle: ok}, false},
		{"not marked, no guard (unchanged)", sdk.Op{Name: "cb", Access: sdk.Public, Handle: ok}, false},
	}
	for _, c := range cases {
		err := c.op.ValidateHeadersAndGuards()
		if (err != nil) != c.fail {
			t.Errorf("%s: err = %v, want failure = %v", c.name, err, c.fail)
		}
	}
}
