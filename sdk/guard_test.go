package sdk

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

var (
	t0   = time.Unix(1_800_000_000, 0)
	envs = map[string]string{
		"HOOK_SECRET":          "current-secret-0123456789",
		"HOOK_SECRET_PREVIOUS": "previous-secret-0123456789",
		"ONLY_SECRET":          "only-secret-0123456789",
		"SHORT":                "short",
	}
	getenv = func(k string) (string, bool) { v, ok := envs[k]; return v, ok }
)

func mac(key, msg string) []byte {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(msg))
	return m.Sum(nil)
}

func prepare(t *testing.T, g Guard) GuardFunc {
	t.Helper()
	fn, err := g.Prepare(getenv)
	if err != nil {
		t.Fatal(err)
	}
	return fn
}

func run(fn GuardFunc, h Headers, body, remote string) error {
	return fn(context.Background(), GuardRequest{Headers: h, Body: []byte(body), RemoteAddr: remote, Time: t0})
}

func TestHMACSHA256(t *testing.T) {
	fn := prepare(t, HMACSHA256("x-signature", "HOOK_SECRET", HMACOptions{}))
	body := `{"amount":10}`
	good := hex.EncodeToString(mac(envs["HOOK_SECRET"], body))
	old := hex.EncodeToString(mac(envs["HOOK_SECRET_PREVIOUS"], body))
	cases := map[string]struct {
		sig  string
		body string
		ok   bool
	}{
		"current secret":  {good, body, true},
		"previous secret": {old, body, true}, // rotation: both work
		"upper-case hex":  {strings.ToUpper(good), body, true},
		"body changed":    {good, `{"amount":1000}`, false},
		"wrong secret":    {hex.EncodeToString(mac("someone-elses-secret", body)), body, false},
		"missing":         {"", body, false},
		"not hex":         {"zz" + good[2:], body, false},
		"truncated":       {good[:40], body, false},
	}
	for name, tc := range cases {
		if err := run(fn, Headers{"X-Signature": tc.sig}, tc.body, ""); (err == nil) != tc.ok {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestHMACWithPrefixBase64AndTimestamp(t *testing.T) {
	fn := prepare(t, HMACSHA256("X-Sig", "ONLY_SECRET", HMACOptions{Prefix: "sha256=", Encoding: "base64", TimestampHeader: "X-Ts", Window: time.Minute}))
	body := "payload"
	sign := func(ts int64) Headers {
		s := strconv.FormatInt(ts, 10)
		return Headers{"X-Sig": "sha256=" + base64.StdEncoding.EncodeToString(mac(envs["ONLY_SECRET"], s+"."+body)), "X-Ts": s}
	}
	if err := run(fn, sign(t0.Unix()-30), body, ""); err != nil {
		t.Fatalf("inside the window: %v", err)
	}
	for name, h := range map[string]Headers{
		"too old (replay)":  sign(t0.Unix() - 61),
		"from the future":   sign(t0.Unix() + 61),
		"no prefix":         {"X-Sig": strings.TrimPrefix(sign(t0.Unix())["X-Sig"], "sha256="), "X-Ts": strconv.FormatInt(t0.Unix(), 10)},
		"timestamp swapped": {"X-Sig": sign(t0.Unix())["X-Sig"], "X-Ts": strconv.FormatInt(t0.Unix()-1, 10)},
		"no timestamp":      {"X-Sig": sign(t0.Unix())["X-Sig"]},
	} {
		if err := run(fn, h, body, ""); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestStaticKey(t *testing.T) {
	fn := prepare(t, StaticKey("X-Hook-Key", "HOOK_SECRET"))
	for key, ok := range map[string]bool{envs["HOOK_SECRET"]: true, envs["HOOK_SECRET_PREVIOUS"]: true, "": false, "guess": false, envs["HOOK_SECRET"] + "x": false} {
		if err := run(fn, Headers{"X-Hook-Key": key}, "", ""); (err == nil) != ok {
			t.Errorf("key %q: err = %v", key, err)
		}
	}
}

func TestAllowIPs(t *testing.T) {
	fn := prepare(t, AllowIPs("196.201.214.0/24", "2001:db8::/32"))
	for addr, ok := range map[string]bool{
		"196.201.214.200:443": true, "[::ffff:196.201.214.9]:1": true, "[2001:db8::1]:1": true,
		"196.201.215.1:443": false, "10.0.0.1:1": false, "": false, "garbage": false,
	} {
		if err := run(fn, nil, "", addr); (err == nil) != ok {
			t.Errorf("%q: err = %v", addr, err)
		}
	}
}

func TestCustomGuardAndRemote(t *testing.T) {
	boom := errors.New("no")
	g := Custom([]string{"x-token"}, func(_ context.Context, r GuardRequest) error {
		if r.Headers.Get("X-Token") != "ok" {
			return boom
		}
		return nil
	})
	fn := prepare(t, g)
	if run(fn, Headers{"X-Token": "ok"}, "", "") != nil || run(fn, Headers{"X-Token": "no"}, "", "") != boom {
		t.Fatal("custom guard must run its function")
	}
	if g.Remote() || strings.Join(g.HeaderNames(), ",") != "X-Token" {
		t.Fatalf("remote %v, headers %v", g.Remote(), g.HeaderNames())
	}
	// Sent as data, a custom guard has no function here: it runs in the
	// feature's process, so the host's own check passes it through.
	r := GuardFromSpec(g.Spec())
	if !r.Remote() || run(prepare(t, r), nil, "", "") != nil {
		t.Fatal("a remote custom guard must pass on this side")
	}
}

func TestGuardSpecRoundTrip(t *testing.T) {
	g := HMACSHA256("x-sig", "HOOK_SECRET", HMACOptions{TimestampHeader: "x-ts"})
	r := GuardFromSpec(g.Spec())
	if r.Err() != nil || r.Remote() || strings.Join(r.HeaderNames(), ",") != "X-Sig,X-Ts" {
		t.Fatalf("%+v %v", r.Spec(), r.Err())
	}
	body := "b"
	ts := strconv.FormatInt(t0.Unix(), 10)
	h := Headers{"X-Sig": hex.EncodeToString(mac(envs["HOOK_SECRET"], ts+"."+body)), "X-Ts": ts}
	if err := run(prepare(t, r), h, body, ""); err != nil {
		t.Fatalf("a rebuilt guard must verify the same: %v", err)
	}
}

func TestGuardMistakes(t *testing.T) {
	bad := map[string]Guard{
		"no header":            StaticKey("", "HOOK_SECRET"),
		"Authorization":        StaticKey("authorization", "HOOK_SECRET"),
		"Cookie":               HMACSHA256("Cookie", "HOOK_SECRET", HMACOptions{}),
		"bad header name":      StaticKey("X Key", "HOOK_SECRET"),
		"secret not a var":     StaticKey("X-Key", "not a var"),
		"empty secret name":    StaticKey("X-Key", ""),
		"bad encoding":         HMACSHA256("X-Sig", "HOOK_SECRET", HMACOptions{Encoding: "hexx"}),
		"negative window":      HMACSHA256("X-Sig", "HOOK_SECRET", HMACOptions{TimestampHeader: "X-Ts", Window: -time.Second}),
		"no networks":          AllowIPs(),
		"bad network":          AllowIPs("10.0.0.1"),
		"nil custom":           Custom(nil, nil),
		"custom credential":    Custom([]string{"Authorization"}, func(context.Context, GuardRequest) error { return nil }),
		"unknown kind as data": GuardFromSpec(GuardSpec{Kind: "magic"}),
	}
	for name, g := range bad {
		if g.Err() == nil {
			t.Errorf("%s: no error", name)
		}
		if _, err := g.Prepare(getenv); err == nil {
			t.Errorf("%s: Prepare accepted it", name)
		}
	}
	for name, s := range map[string]Secret{"unset": "NOPE", "short": "SHORT"} {
		if _, err := StaticKey("X-Key", s).Prepare(getenv); err == nil {
			t.Errorf("secret %s: accepted", name)
		}
	}
	shortPrev := func(k string) (string, bool) {
		if k == "S_PREVIOUS" {
			return "short", true
		}
		return "long-enough-secret-value", true
	}
	if _, err := StaticKey("X-Key", "S").Prepare(shortPrev); err == nil {
		t.Error("a short previous secret must be refused")
	}
}

func TestValidateHeadersAndGuards(t *testing.T) {
	ok := func(context.Context, GuardRequest) error { return nil }
	good := Op{Name: "hook", Access: Public, Headers: []string{"x-b", "X-A", "x-a"},
		Guards: []Guard{StaticKey("X-Key", "HOOK_SECRET"), Custom([]string{"x-c"}, ok)}}
	if err := good.ValidateHeadersAndGuards(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(good.CanonicalHeaders(), ","); got != "X-A,X-B" {
		t.Errorf("CanonicalHeaders = %s", got)
	}
	if got := strings.Join(good.GuardHeaders(), ","); got != "X-A,X-B,X-C,X-Key" {
		t.Errorf("GuardHeaders = %s", got)
	}
	many := make([]string, 17)
	for i := range many {
		many[i] = "X-H" + strconv.Itoa(i)
	}
	for name, op := range map[string]Op{
		"credential header": {Name: "a", Access: Public, Headers: []string{"cookie"}},
		"bad header":        {Name: "a", Access: Public, Headers: []string{"a b"}},
		"too many":          {Name: "a", Access: Public, Headers: many},
		"guard on internal": {Name: "a", Access: Internal, Guards: []Guard{AllowIPs("10.0.0.0/8")}},
		"broken guard":      {Name: "a", Access: Public, Guards: []Guard{AllowIPs("nope")}},
	} {
		if err := op.ValidateHeadersAndGuards(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if (Headers{"X-Key": "v"}).Get("x-key") != "v" {
		t.Error("Headers.Get must be case-insensitive")
	}
}

func TestGuardHeaderVisibility(t *testing.T) {
	ok := func(context.Context, GuardRequest) error { return nil }
	op := Op{Name: "hook", Access: Public, Headers: []string{"X-Event"}, Guards: []Guard{
		StaticKey("X-Hook-Key", "HOOK_SECRET"),
		HMACSHA256("X-Sig", "HOOK_SECRET", HMACOptions{TimestampHeader: "X-Ts"}),
		Custom([]string{"X-Token"}, ok),
	}}
	if err := op.ValidateHeadersAndGuards(); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"X-Hook-Key", "X-Sig,X-Ts", "X-Event,X-Token"} {
		if got := strings.Join(op.GuardSees(i), ","); got != want {
			t.Errorf("guard %d sees %s, want %s", i, got, want)
		}
	}
	if got := strings.Join(op.ForwardHeaders(), ","); got != "X-Event,X-Token" {
		t.Errorf("ForwardHeaders = %s: headers only built-in guards read must stay in the kernel", got)
	}
	for name, bad := range map[string]Op{
		"listed key":       {Name: "a", Access: Public, Headers: []string{"x-hook-key"}, Guards: []Guard{StaticKey("X-Hook-Key", "HOOK_SECRET")}},
		"custom reads key": {Name: "a", Access: Public, Guards: []Guard{StaticKey("X-Hook-Key", "HOOK_SECRET"), Custom([]string{"X-Hook-Key"}, ok)}},
	} {
		if err := bad.ValidateHeadersAndGuards(); err == nil || !strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if HMACSHA256("X-Sig", "HOOK_SECRET", HMACOptions{TimestampHeader: "X-Ts", Window: 500 * time.Millisecond}).Err() == nil {
		t.Error("a window under 1s must be refused")
	}
}
