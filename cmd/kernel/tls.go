// cmd/kernel/tls.go

package main

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
)

// certReloader serves a certificate that SIGHUP can replace. A certificate or
// key that does not load keeps the old one in use.
type certReloader struct {
	certFile, keyFile string

	mu   sync.RWMutex
	cert *tls.Certificate
}

// newCertReloader loads the pair now, so a missing file or a key that does not
// match the certificate stops the kernel at startup.
func newCertReloader(certFile, keyFile string) (*certReloader, error) {
	r := &certReloader{certFile: certFile, keyFile: keyFile}
	if err := r.reload(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *certReloader) reload() error {
	c, err := tls.LoadX509KeyPair(r.certFile, r.keyFile)
	if err != nil {
		return fmt.Errorf("tls: %w", err)
	}
	r.mu.Lock()
	r.cert = &c
	r.mu.Unlock()
	return nil
}

func (r *certReloader) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.cert, nil
}

// tlsSettings reads KERNEL_TLS_CERT, KERNEL_TLS_KEY and KERNEL_TLS_CLIENT_CA.
// It returns nil when TLS is off. It refuses half a setting, and a client CA
// without TLS or without a separate admin address: a client certificate is for
// the admin routes only.
func tlsSettings(getenv func(string) string, adminAddr string) (cert *certReloader, clientCA string, err error) {
	certFile, keyFile, ca := getenv("KERNEL_TLS_CERT"), getenv("KERNEL_TLS_KEY"), getenv("KERNEL_TLS_CLIENT_CA")
	if certFile == "" && keyFile == "" {
		if ca != "" {
			return nil, "", errors.New("KERNEL_TLS_CLIENT_CA needs KERNEL_TLS_CERT and KERNEL_TLS_KEY")
		}
		return nil, "", nil
	}
	if certFile == "" || keyFile == "" {
		return nil, "", errors.New("set both KERNEL_TLS_CERT and KERNEL_TLS_KEY, or neither")
	}
	if ca != "" && adminAddr == "" {
		return nil, "", errors.New("KERNEL_TLS_CLIENT_CA applies to the admin routes only: set -admin-addr (KERNEL_ADMIN_ADDR) too")
	}
	cert, err = newCertReloader(certFile, keyFile)
	return cert, ca, err
}

// serverTLS is the TLS configuration of a listener. With a client CA, every
// connection must present a certificate that the CA signed.
func serverTLS(r *certReloader, clientCA string) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: r.get}
	if clientCA != "" {
		pem, err := os.ReadFile(clientCA) // #nosec G304 -- the operator names this file
		if err != nil {
			return nil, fmt.Errorf("tls client CA: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("tls client CA %s has no certificate", clientCA)
		}
		cfg.ClientCAs = pool
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
	}
	return cfg, nil
}

// reloadOnHUP re-reads the certificate each time hup fires.
func reloadOnHUP(r *certReloader, hup <-chan os.Signal, log *slog.Logger) {
	for range hup {
		if err := r.reload(); err != nil {
			log.Error("certificate reload failed; the old certificate stays in use", "err", err)
			continue
		}
		log.Info("certificate reloaded")
	}
}
