package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"sync/atomic"
	"time"
)

// The reloaders below re-implement the sidecar's private helpers
// (services/mcp-gateway/cert_reload.go and client_ca_reload.go). They read the
// mounted files fresh on every poll because Secret mounts rotate through a
// symlink swap, and they keep the last valid material when a read fails.

// certReloader keeps the gateway's certificate fresh. The same key pair is the
// server certificate towards the ingress proxy and the client certificate
// towards the sidecars.
type certReloader struct {
	certFile, keyFile string
	cert              atomic.Pointer[tls.Certificate]
}

func newCertReloader(certFile, keyFile string) (*certReloader, error) {
	r := &certReloader{certFile: certFile, keyFile: keyFile}
	if _, err := r.reload(); err != nil {
		return nil, err
	}
	return r, nil
}

// reload re-reads the key pair and reports whether the leaf changed.
func (r *certReloader) reload() (bool, error) {
	cert, err := tls.LoadX509KeyPair(r.certFile, r.keyFile)
	if err != nil {
		return false, errors.New("TLS key pair is unreadable or invalid")
	}
	previous := r.cert.Load()
	if previous != nil && len(previous.Certificate) > 0 && len(cert.Certificate) > 0 && bytes.Equal(previous.Certificate[0], cert.Certificate[0]) {
		return false, nil
	}
	r.cert.Store(&cert)
	return true, nil
}

func (r *certReloader) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return r.cert.Load(), nil
}

func (r *certReloader) GetClientCertificate(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
	return r.cert.Load(), nil
}

type caTrust struct {
	pool *x509.CertPool
	hash [sha256.Size]byte
}

// caBundleReloader holds a validated bundle of public signing CAs.
type caBundleReloader struct {
	file  string
	trust atomic.Pointer[caTrust]
}

func newCABundleReloader(file string) (*caBundleReloader, error) {
	r := &caBundleReloader{file: file}
	if _, err := r.reload(); err != nil {
		return nil, err
	}
	return r, nil
}

// reload swaps in a changed bundle and reports whether it changed. An invalid
// bundle is rejected as a whole and the previous trust stays active.
func (r *caBundleReloader) reload() (bool, error) {
	trust, err := readCABundle(r.file)
	if err != nil {
		return false, err
	}
	if current := r.trust.Load(); current != nil && current.hash == trust.hash {
		return false, nil
	}
	r.trust.Store(trust)
	return true, nil
}

func (r *caBundleReloader) pool() *x509.CertPool { return r.trust.Load().pool }

func readCABundle(file string) (*caTrust, error) {
	// #nosec G304 -- administrator-configured mounted public CA file; bounded and checked below, never a request path.
	source, err := os.Open(file)
	if err != nil {
		return nil, errors.New("CA bundle is unreadable")
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, errors.New("CA bundle must be a bounded regular file")
	}
	data, err := io.ReadAll(io.LimitReader(source, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return nil, errors.New("CA bundle exceeds its read bound")
	}
	pool := x509.NewCertPool()
	remaining, count, usable := bytes.TrimSpace(data), 0, 0
	now := time.Now()
	for len(remaining) > 0 {
		if !bytes.HasPrefix(remaining, []byte("-----BEGIN CERTIFICATE-----")) {
			return nil, errors.New("CA bundle must contain only public certificates")
		}
		block, rest := pem.Decode(remaining)
		if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 {
			return nil, errors.New("CA bundle must contain only public certificates")
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil || !cert.IsCA || !cert.BasicConstraintsValid || cert.KeyUsage&x509.KeyUsageCertSign == 0 {
			return nil, errors.New("CA bundle contains an invalid signing CA")
		}
		pool.AddCert(cert)
		count++
		if !now.Before(cert.NotBefore) && now.Before(cert.NotAfter) {
			usable++
		}
		remaining = bytes.TrimSpace(rest)
	}
	if count == 0 || usable == 0 {
		return nil, errors.New("CA bundle contains no currently valid signing CA")
	}
	return &caTrust{pool: pool, hash: sha256.Sum256(data)}, nil
}

// serverTLSConfig requires and verifies a client certificate against the
// current client CA bundle, including on resumed connections.
func serverTLSConfig(cert *certReloader, clientCAs *caBundleReloader) *tls.Config {
	config := &tls.Config{
		MinVersion:     tls.VersionTLS12,
		ClientAuth:     tls.RequireAndVerifyClientCert,
		ClientCAs:      clientCAs.pool(),
		GetCertificate: cert.GetCertificate,
	}
	config.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		current := config.Clone()
		current.GetConfigForClient = nil
		current.ClientCAs = clientCAs.pool()
		return current, nil
	}
	// VerifyConnection also runs on resumed TLS connections. Without this,
	// resumption can keep a removed root trusted after the overlap has ended.
	config.VerifyConnection = func(state tls.ConnectionState) error {
		if len(state.PeerCertificates) == 0 {
			return errors.New("verified client certificate is required")
		}
		intermediates := x509.NewCertPool()
		for _, cert := range state.PeerCertificates[1:] {
			intermediates.AddCert(cert)
		}
		_, err := state.PeerCertificates[0].Verify(x509.VerifyOptions{
			Roots: clientCAs.pool(), Intermediates: intermediates, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		})
		if err != nil {
			return errors.New("client certificate is not trusted by the current workload roots")
		}
		return nil
	}
	return config
}
