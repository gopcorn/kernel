// cmd/kernel/tls_test.go

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newTestCA(t *testing.T) *testCA {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test ca"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	return &testCA{c, key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

// issue makes a certificate for 127.0.0.1 and returns it as PEM files.
func (ca *testCA) issue(t *testing.T, dir, name string, serial int64, client bool) (certFile, keyFile string) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	usage := x509.ExtKeyUsageServerAuth
	if client {
		usage = x509.ExtKeyUsageClientAuth
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	certFile, keyFile = filepath.Join(dir, name+".crt"), filepath.Join(dir, name+".key")
	os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600)
	return
}

func startTLS(t *testing.T, cfg *tls.Config) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }),
		ErrorLog: log.New(io.Discard, "", 0)}
	go srv.Serve(tls.NewListener(l, cfg))
	t.Cleanup(func() { srv.Close() })
	return l.Addr().String()
}

func serial(t *testing.T, addr string, pool *x509.CertPool, client *tls.Certificate) (int64, error) {
	t.Helper()
	cfg := &tls.Config{RootCAs: pool}
	if client != nil {
		cfg.Certificates = []tls.Certificate{*client}
	}
	conn, err := tls.Dial("tcp", addr, cfg)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	// With TLS 1.3 a client certificate is checked after the handshake, so read once.
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = conn.Write([]byte("GET / HTTP/1.0\r\n\r\n"))
	if _, err := io.ReadAll(conn); err != nil && !strings.Contains(err.Error(), "EOF") {
		return 0, err
	}
	return conn.ConnectionState().PeerCertificates[0].SerialNumber.Int64(), nil
}

func TestCertificateIsServedAndReloaded(t *testing.T) {
	dir, ca := t.TempDir(), newTestCA(t)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca.pem)
	crt, key := ca.issue(t, dir, "server", 10, false)
	r, err := newCertReloader(crt, key)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := serverTLS(r, "")
	addr := startTLS(t, cfg)
	if n, err := serial(t, addr, pool, nil); err != nil || n != 10 {
		t.Fatalf("first certificate: serial %d, err %v", n, err)
	}
	// A renewed certificate replaces the old one on reload, with the listener running.
	ca.issue(t, dir, "server", 11, false)
	hup := make(chan os.Signal, 1)
	go reloadOnHUP(r, hup, slog.New(slog.NewTextHandler(io.Discard, nil)))
	hup <- syscall.SIGHUP
	deadline := time.Now().Add(3 * time.Second)
	for {
		if n, err := serial(t, addr, pool, nil); err == nil && n == 11 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the renewed certificate was not served after the reload")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// A broken file keeps the old certificate.
	os.WriteFile(crt, []byte("not a certificate"), 0o600)
	hup <- syscall.SIGHUP
	time.Sleep(200 * time.Millisecond)
	if n, err := serial(t, addr, pool, nil); err != nil || n != 11 {
		t.Fatalf("after a failed reload: serial %d, err %v", n, err)
	}
}

func TestPlainHTTPIsNotServedOnATLSPort(t *testing.T) {
	dir, ca := t.TempDir(), newTestCA(t)
	crt, key := ca.issue(t, dir, "server", 1, false)
	r, _ := newCertReloader(crt, key)
	cfg, _ := serverTLS(r, "")
	addr := startTLS(t, cfg)
	resp, err := http.Get("http://" + addr + "/")
	if err == nil {
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode == 200 || strings.Contains(string(b), "ok") {
			t.Fatalf("plain HTTP was served: %d %s", resp.StatusCode, b)
		}
	}
}

func TestClientCertificateIsRequiredWithAClientCA(t *testing.T) {
	dir, ca := t.TempDir(), newTestCA(t)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca.pem)
	crt, key := ca.issue(t, dir, "server", 1, false)
	caFile := filepath.Join(dir, "ca.pem")
	os.WriteFile(caFile, ca.pem, 0o600)
	r, _ := newCertReloader(crt, key)
	cfg, err := serverTLS(r, caFile)
	if err != nil {
		t.Fatal(err)
	}
	addr := startTLS(t, cfg)
	if _, err := serial(t, addr, pool, nil); err == nil {
		t.Fatal("a client with no certificate must be refused")
	}
	other := newTestCA(t) // a certificate from another CA
	oc, ok := other.issue(t, dir, "intruder", 5, true)
	_, _ = oc, ok
	cc, ck := ca.issue(t, dir, "ops", 7, true)
	pair, err := tls.LoadX509KeyPair(cc, ck)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := serial(t, addr, pool, &pair); err != nil || n != 1 {
		t.Fatalf("a client with a certificate from the CA must be served: serial %d, err %v", n, err)
	}
	ic, ik := other.issue(t, dir, "intruder2", 6, true)
	bad, _ := tls.LoadX509KeyPair(ic, ik)
	if _, err := serial(t, addr, pool, &bad); err == nil {
		t.Fatal("a client certificate from another CA must be refused")
	}
}

func TestTLSSettingsRefuseHalfSettings(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	for name, c := range map[string]struct {
		env   map[string]string
		admin string
	}{
		"cert only":               {map[string]string{"KERNEL_TLS_CERT": "a"}, ""},
		"key only":                {map[string]string{"KERNEL_TLS_KEY": "a"}, ""},
		"client CA without TLS":   {map[string]string{"KERNEL_TLS_CLIENT_CA": "a"}, "127.0.0.1:1"},
		"client CA without admin": {map[string]string{"KERNEL_TLS_CERT": "a", "KERNEL_TLS_KEY": "b", "KERNEL_TLS_CLIENT_CA": "c"}, ""},
		"missing files":           {map[string]string{"KERNEL_TLS_CERT": "/nope.crt", "KERNEL_TLS_KEY": "/nope.key"}, ""},
	} {
		if _, _, err := tlsSettings(env(c.env), c.admin); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	if r, _, err := tlsSettings(env(nil), ""); err != nil || r != nil {
		t.Errorf("no settings means no TLS: %v %v", r, err)
	}
	// A key that does not match the certificate stops startup.
	dir, ca := t.TempDir(), newTestCA(t)
	c1, _ := ca.issue(t, dir, "one", 1, false)
	_, k2 := ca.issue(t, dir, "two", 2, false)
	if _, _, err := tlsSettings(env(map[string]string{"KERNEL_TLS_CERT": c1, "KERNEL_TLS_KEY": k2}), ""); err == nil {
		t.Error("a key that does not match the certificate must be refused")
	}
}
