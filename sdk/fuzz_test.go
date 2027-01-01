package sdk

import (
	"context"
	"encoding/hex"
	"net"
	"strconv"
	"strings"
	"testing"
)

// A signature header that a caller sends can be anything. The guard may refuse
// or pass, but it must never crash, and it must pass only a correct signature.
func FuzzHMACGuard(f *testing.F) {
	body := []byte(`{"amount":1}`)
	ts := strconv.FormatInt(t0.Unix(), 10)
	good := "sha256=" + hex.EncodeToString(mac("current-secret-0123456789", ts+"."+string(body)))
	f.Add(good, ts)
	f.Add("", "")
	f.Add("sha256=", "0")
	f.Add("sha256=zz", "99999999999999999999")
	f.Add(good, "-1")
	f.Add("sha256="+strings.ToUpper(strings.TrimPrefix(good, "sha256=")), ts) // correct: hex can be in capitals
	g := HMACSHA256("X-Sig", "HOOK_SECRET", HMACOptions{TimestampHeader: "X-Ts", Prefix: "sha256="})
	fn, err := g.Prepare(getenv)
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, sig, stamp string) {
		err := fn(context.Background(), GuardRequest{Headers: Headers{"X-Sig": sig, "X-Ts": stamp}, Body: body, Time: t0})
		if err == nil && (sig != good || stamp != ts) {
			// A different pair can pass only if it is also correct. Check it.
			// The prefix must be exact. The hex digits can be in upper or lower case.
			want := hex.EncodeToString(mac("current-secret-0123456789", stamp+"."+string(body)))
			if got, ok := strings.CutPrefix(sig, "sha256="); !ok || !strings.EqualFold(got, want) {
				t.Fatalf("passed with a wrong signature: sig=%q ts=%q", sig, stamp)
			}
		}
	})
}

// A remote address and a list of networks that are not valid must never crash
// the allow-list, and an address outside every network must be refused.
func FuzzAllowIPs(f *testing.F) {
	f.Add("10.1.2.3:4000", "10.0.0.0/8")
	f.Add("[::1]:80", "::1/128")
	f.Add("", "")
	f.Add("garbage", "not a cidr")
	f.Fuzz(func(t *testing.T, remote, cidr string) {
		g := AllowIPs(cidr)
		fn, err := g.Prepare(getenv)
		if err != nil {
			return // a bad list is reported at startup
		}
		err = fn(context.Background(), GuardRequest{RemoteAddr: remote})
		if err == nil {
			host, _, splitErr := net.SplitHostPort(remote)
			ip := net.ParseIP(host)
			_, n, perr := net.ParseCIDR(cidr)
			if splitErr != nil || ip == nil || perr != nil || !n.Contains(ip) {
				t.Fatalf("passed %q for %q", remote, cidr)
			}
		}
	})
}
