// kernel/trustedproxy.go

package kernel

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// WithTrustedProxies names the networks of the load balancers or proxies that
// stand in front of the kernel. A request that comes from one of them may say
// who the real client is in X-Forwarded-For, and then the kernel uses that
// address for rate limits, the audit log, the admin lockout and guards.
//
// Without it the kernel uses the address of the TCP connection and never reads
// X-Forwarded-For, because any client can write that header. Behind a balancer
// that address is the balancer, so every anonymous caller shares one
// rate-limit key and the audit log shows the balancer. List only networks that
// you control: a client that can reach the kernel directly, from a listed
// network, can write any address it likes.
//
// Entries are addresses ("10.0.0.7") or networks ("10.0.0.0/8").
func WithTrustedProxies(nets ...netip.Prefix) Option {
	return func(k *Kernel) { k.trustedProxies = append([]netip.Prefix(nil), nets...) }
}

// ParseTrustedProxies reads a comma-separated list of addresses and networks.
func ParseTrustedProxies(list string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, part := range strings.Split(list, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if p, err := netip.ParsePrefix(part); err == nil {
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(part)
		if err != nil {
			return nil, &net.ParseError{Type: "trusted proxy address or network", Text: part}
		}
		out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
	}
	return out, nil
}

func (k *Kernel) isTrustedProxy(a netip.Addr) bool {
	a = a.Unmap()
	for _, p := range k.trustedProxies {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// clientIP is the address of the caller. It is the address of the connection,
// unless that is a trusted proxy: then it is the newest address in
// X-Forwarded-For that is not itself a trusted proxy. The header is read from
// the right, because each proxy adds the address it saw at the end, and the
// left side can be written by the client.
func (k *Kernel) clientIP(r *http.Request) string {
	conn := remoteHost(r)
	if len(k.trustedProxies) == 0 {
		return conn
	}
	peer, err := netip.ParseAddr(conn)
	if err != nil || !k.isTrustedProxy(peer) {
		return conn
	}
	var hops []string
	for _, line := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(line, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return conn // a value that is not an address: do not guess
		}
		if !k.isTrustedProxy(a) {
			return a.Unmap().String()
		}
	}
	return conn
}

// clientAddr is clientIP with the port of the connection, in the form of
// http.Request.RemoteAddr, for the guards.
func (k *Kernel) clientAddr(r *http.Request) string {
	ip := k.clientIP(r)
	if ip == remoteHost(r) {
		return r.RemoteAddr
	}
	_, port, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return ip
	}
	return net.JoinHostPort(ip, port)
}
