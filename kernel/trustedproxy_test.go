// kernel/trustedproxy_test.go

package kernel

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gopcorn/kernel/sdk"
)

func req(remote string, xff ...string) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = remote
	for _, v := range xff {
		r.Header.Add("X-Forwarded-For", v)
	}
	return r
}

func TestClientIPWithoutTrustedProxiesIgnoresTheHeader(t *testing.T) {
	k := New(WithLogger(quiet))
	if got := k.clientIP(req("10.0.0.7:5000", "203.0.113.9")); got != "10.0.0.7" {
		t.Errorf("got %q, want the connection address", got)
	}
}

func TestClientIPBehindATrustedProxy(t *testing.T) {
	nets, err := ParseTrustedProxies("10.0.0.0/8, 192.168.1.5")
	if err != nil {
		t.Fatal(err)
	}
	k := New(WithLogger(quiet), WithTrustedProxies(nets...))
	for name, c := range map[string]struct {
		r    *http.Request
		want string
	}{
		"from a proxy, one hop":            {req("10.0.0.7:1", "203.0.113.9"), "203.0.113.9"},
		"two proxies in a row":             {req("10.0.0.7:1", "203.0.113.9, 10.1.1.1"), "203.0.113.9"},
		"the client wrote a left value":    {req("10.0.0.7:1", "1.2.3.4, 203.0.113.9"), "203.0.113.9"},
		"two header lines":                 {req("10.0.0.7:1", "1.2.3.4", "203.0.113.9"), "203.0.113.9"},
		"a connection that is not a proxy": {req("198.51.100.4:1", "1.2.3.4"), "198.51.100.4"},
		"a single address of the list":     {req("192.168.1.5:1", "203.0.113.9"), "203.0.113.9"},
		"no header":                        {req("10.0.0.7:1"), "10.0.0.7"},
		"all hops are proxies":             {req("10.0.0.7:1", "10.2.2.2"), "10.0.0.7"},
		"a value that is not an address":   {req("10.0.0.7:1", "not-an-ip"), "10.0.0.7"},
		"an IPv4 address in an IPv6 form":  {req("10.0.0.7:1", "::ffff:203.0.113.9"), "203.0.113.9"},
	} {
		if got := k.clientIP(c.r); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

func TestClientAddrKeepsThePortFormat(t *testing.T) {
	nets, _ := ParseTrustedProxies("10.0.0.0/8")
	k := New(WithLogger(quiet), WithTrustedProxies(nets...))
	if got := k.clientAddr(req("10.0.0.7:5000", "203.0.113.9")); got != "203.0.113.9:5000" {
		t.Errorf("got %q", got)
	}
	if got := k.clientAddr(req("198.51.100.4:6000", "1.2.3.4")); got != "198.51.100.4:6000" {
		t.Errorf("got %q", got)
	}
}

func TestParseTrustedProxiesRejectsGarbage(t *testing.T) {
	if _, err := ParseTrustedProxies("10.0.0.0/8, banana"); err == nil {
		t.Error("want an error")
	}
	if nets, err := ParseTrustedProxies(""); err != nil || len(nets) != 0 {
		t.Errorf("empty list: %v %v", nets, err)
	}
}

// The rate limit key is the client address behind a trusted proxy, so two
// clients behind one balancer do not share a limit.
func TestRateLimitKeyUsesTheClientBehindAProxy(t *testing.T) {
	nets, _ := ParseTrustedProxies("10.0.0.0/8")
	k := New(WithLogger(quiet), WithTrustedProxies(nets...))
	a := callerKey(sdkAnon(), k.clientIP(req("10.0.0.7:1", "203.0.113.1")))
	b := callerKey(sdkAnon(), k.clientIP(req("10.0.0.7:1", "203.0.113.2")))
	if a == b {
		t.Errorf("two clients share the key %q", a)
	}
}

func sdkAnon() sdk.Caller { return sdk.Caller{} }
