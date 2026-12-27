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
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"mcp-runtime/pkg/spiffecert"
)

const (
	testTraefikSPIFFE = "spiffe://cluster.local/ns/traefik/sa/traefik"
	testGatewaySPIFFE = "spiffe://cluster.local/ns/mcp-runtime/sa/mcp-central-gateway"
	testOtherSPIFFE   = "spiffe://cluster.local/ns/mcp-team-finance/sa/some-workload"
	testTargetName    = "invoices.mcp-team-finance.svc.cluster.local"
)

type testCA struct {
	t    *testing.T
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	dir  string
}

func newTestCA(t *testing.T) *testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test workload CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	ca := &testCA{t: t, cert: cert, key: key, dir: t.TempDir()}
	ca.write("ca.crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	return ca
}

func (ca *testCA) write(name string, data []byte) string {
	ca.t.Helper()
	path := filepath.Join(ca.dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		ca.t.Fatal(err)
	}
	return path
}

func (ca *testCA) pool() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(ca.cert)
	return pool
}

// issue writes <name>.crt and <name>.key and returns the loaded key pair.
func (ca *testCA) issue(name, spiffeID string, dnsNames ...string) tls.Certificate {
	ca.t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		ca.t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		DNSNames:    dnsNames, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	if spiffeID != "" {
		id, _ := url.Parse(spiffeID)
		template.URIs = []*url.URL{id}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		ca.t.Fatal(err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(key)
	certFile := ca.write(name+".crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyFile := ca.write(name+".key", pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		ca.t.Fatal(err)
	}
	return pair
}

type mtlsHarness struct {
	*harness
	ca *testCA
}

func (h *mtlsHarness) client(cert *tls.Certificate) *http.Client {
	config := &tls.Config{RootCAs: h.ca.pool(), MinVersion: tls.VersionTLS12}
	if cert != nil {
		config.Certificates = []tls.Certificate{*cert}
	}
	transport := &http.Transport{TLSClientConfig: config}
	h.t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport}
}

func newMTLSHarness(t *testing.T) *mtlsHarness {
	t.Helper()
	ca := newTestCA(t)
	ca.issue("gateway", testGatewaySPIFFE, "gateway.test")
	h := &harness{
		t: t, routesPath: filepath.Join(t.TempDir(), "routes.json"), logs: &syncBuffer{},
		reg: prometheus.NewRegistry(), clock: &fakeClock{now: time.Unix(1_800_000_000, 0)},
	}
	writeRoutesFile(t, h.routesPath)
	cfg := testConfig(t, h.routesPath, h.clock)
	cfg.tlsCertFile, cfg.tlsKeyFile = filepath.Join(ca.dir, "gateway.crt"), filepath.Join(ca.dir, "gateway.key")
	cfg.tlsClientCAFile, cfg.upstreamCAFile = filepath.Join(ca.dir, "ca.crt"), filepath.Join(ca.dir, "ca.crt")
	cfg.trustedProxySPIFFE = testTraefikSPIFFE
	gw, err := newGateway(cfg, h.reg, slog.New(slog.NewJSONHandler(h.logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := gw.reloadRoutes(); err != nil {
		t.Fatal(err)
	}
	h.gw = gw
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := newHTTPServer(gw.handler(), gw.serverTLSConfig())
	go func() { _ = server.ServeTLS(listener, "", "") }()
	t.Cleanup(func() { _ = server.Close() })
	h.url = "https://" + listener.Addr().String()
	return &mtlsHarness{harness: h, ca: ca}
}

// mtlsTarget is a sidecar stand-in that requires a workload client certificate.
func (h *mtlsHarness) mtlsTarget(handler http.HandlerFunc) *httptest.Server {
	serverCert := h.ca.issue("target", "", testTargetName)
	target := httptest.NewUnstartedServer(handler)
	target.TLS = &tls.Config{
		Certificates: []tls.Certificate{serverCert}, ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs: h.ca.pool(), MinVersion: tls.VersionTLS12,
	}
	target.StartTLS()
	h.t.Cleanup(target.Close)
	return target
}

func TestMTLSModeAcceptsOnlyThePinnedProxy(t *testing.T) {
	h := newMTLSHarness(t)
	var seenHeader []string
	var seenPeer *x509.Certificate
	var calls int
	target := h.mtlsTarget(func(_ http.ResponseWriter, r *http.Request) {
		calls++
		seenHeader = r.Header.Values(defaultVerifiedSPIFFEHeader)
		seenPeer = r.TLS.PeerCertificates[0]
	})
	invoices := routeTo("invoices", "finance", "/invoices", strings.Replace(target.URL, "127.0.0.1", "localhost", 1))
	invoices.TLSServerName = testTargetName
	h.setRoutes(invoices)

	traefik := h.ca.issue("traefik", testTraefikSPIFFE)
	other := h.ca.issue("other", testOtherSPIFFE)
	noSPIFFE := h.ca.issue("plain", "")
	sessionID := "spiffe://cluster.local/ns/mcp-team-finance/session/abc"
	header := http.Header{defaultVerifiedSPIFFEHeader: {sessionID}}

	t.Run("pinned peer is forwarded with the verified identity header unchanged", func(t *testing.T) {
		res := doRequest(t, h.client(&traefik), http.MethodPost, h.url+"/invoices/mcp", header, "{}")
		expectFromSidecar(t, res, http.StatusOK)
		if len(seenHeader) != 1 || seenHeader[0] != sessionID {
			t.Fatalf("target saw %s = %v, want it unchanged", defaultVerifiedSPIFFEHeader, seenHeader)
		}
		if seenPeer == nil || !spiffecert.HasID(seenPeer, testGatewaySPIFFE) {
			t.Fatal("the gateway did not present its own certificate to the target")
		}
	})
	t.Run("the gateway never adds the verified identity header itself", func(t *testing.T) {
		res := doRequest(t, h.client(&traefik), http.MethodPost, h.url+"/invoices/mcp", nil, "{}")
		expectFromSidecar(t, res, http.StatusOK)
		if len(seenHeader) != 0 {
			t.Fatalf("target saw %s = %v on a request without it", defaultVerifiedSPIFFEHeader, seenHeader)
		}
	})
	for name, cert := range map[string]*tls.Certificate{"another workload of the same CA": &other, "a certificate without a SPIFFE ID": &noSPIFFE} {
		t.Run(name+" is rejected", func(t *testing.T) {
			before := calls
			res := doRequest(t, h.client(cert), http.MethodPost, h.url+"/invoices/mcp", header, "{}")
			expectGatewayError(t, res, http.StatusForbidden, "untrusted_proxy")
			if calls != before {
				t.Fatal("a request from an untrusted peer reached the target")
			}
			// The check comes before routing, so it does not reveal which routes exist.
			expectGatewayError(t, doRequest(t, h.client(cert), http.MethodGet, h.url+"/unknown", nil, ""), http.StatusForbidden, "untrusted_proxy")
		})
	}
	t.Run("a peer without a certificate cannot connect", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, h.url+"/invoices/mcp", nil)
		resp, err := h.client(nil).Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			t.Fatalf("request without a client certificate got %d", resp.StatusCode)
		}
	})
	t.Run("health and readiness skip the peer pin", func(t *testing.T) {
		for _, path := range []string{"/health", "/ready"} {
			if res := doRequest(t, h.client(&other), http.MethodGet, h.url+path, nil, ""); res.status != http.StatusOK {
				t.Fatalf("%s = %d", path, res.status)
			}
		}
	})
	if got := h.metricValue("mcp_central_gateway_requests_total", map[string]string{"outcome": "untrusted_proxy", "status_class": "4xx"}); got != 4 {
		t.Fatalf("untrusted_proxy counter = %v, want 4", got)
	}
}

func TestMTLSModeReloadsARotatedCertificate(t *testing.T) {
	h := newMTLSHarness(t)
	var seenSerial *big.Int
	target := h.mtlsTarget(func(_ http.ResponseWriter, r *http.Request) { seenSerial = r.TLS.PeerCertificates[0].SerialNumber })
	invoices := routeTo("invoices", "finance", "/invoices", target.URL)
	h.setRoutes(invoices)
	traefik := h.ca.issue("traefik", testTraefikSPIFFE)

	expectFromSidecar(t, doRequest(t, h.client(&traefik), http.MethodGet, h.url+"/invoices/mcp", nil, ""), http.StatusOK)
	first := seenSerial

	rotated := h.ca.issue("gateway", testGatewaySPIFFE, "gateway.test") // overwrites gateway.crt/.key
	h.gw.reloadTLS()
	expectFromSidecar(t, doRequest(t, h.client(&traefik), http.MethodGet, h.url+"/invoices/mcp", nil, ""), http.StatusOK)
	if seenSerial.Cmp(first) == 0 || seenSerial.Cmp(rotated.Leaf.SerialNumber) != 0 {
		t.Fatalf("target saw serial %v after rotation, want the rotated %v", seenSerial, rotated.Leaf.SerialNumber)
	}
}

func TestNewGatewayRejectsUnusableTLSMaterial(t *testing.T) {
	ca := newTestCA(t)
	cfg := testConfig(t, filepath.Join(t.TempDir(), "routes.json"), &fakeClock{})
	cfg.tlsCertFile, cfg.tlsKeyFile = filepath.Join(ca.dir, "missing.crt"), filepath.Join(ca.dir, "missing.key")
	cfg.tlsClientCAFile, cfg.trustedProxySPIFFE = filepath.Join(ca.dir, "ca.crt"), testTraefikSPIFFE
	if _, err := newGateway(cfg, prometheus.NewRegistry(), slog.New(slog.NewJSONHandler(io.Discard, nil))); err == nil {
		t.Fatal("a missing serving certificate must be a startup error")
	}
}
