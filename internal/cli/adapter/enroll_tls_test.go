package adapter

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/cli/platformapi"
)

func TestEnrollAdapterCertificateSavesLocalKeyAndNeverPrintsIt(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", configDir)
	var certCalls int32
	_, client := fakeMTLSServer(t, time.Now().Add(time.Hour), &certCalls)

	var out bytes.Buffer
	flags := platformSessionFlags{server: "demo", namespace: "mcp-team-acme", agent: "agt_test"}
	if err := enrollAdapterCertificate(context.Background(), client, flags, "mcpruntime.org", &out); err != nil {
		t.Fatal(err)
	}

	dirs, err := filepath.Glob(filepath.Join(configDir, "certs", "*"))
	if err != nil || len(dirs) != 1 {
		t.Fatalf("cert dirs = %v, err = %v", dirs, err)
	}
	dir := dirs[0]
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("cert dir stat = %v, err = %v; want mode 0700", info, err)
	}
	for name, want := range map[string]os.FileMode{"client.crt": 0o600, "client.key": 0o600, "ca.crt": 0o644} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.Mode().Perm() != want {
			t.Fatalf("%s stat = %v, err = %v; want mode %04o", name, info, err, want)
		}
	}

	keyPEM, err := os.ReadFile(filepath.Join(dir, "client.key"))
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(keyPEM)
	if block == nil || block.Type != "PRIVATE KEY" {
		t.Fatal("saved key is not a PRIVATE KEY PEM")
	}
	// The key is generated locally; the saved pair must load and the leaf must
	// carry the SPIFFE identity of the session the platform created.
	certPEM, _ := os.ReadFile(filepath.Join(dir, "client.crt"))
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("saved certificate and key do not match: %v", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || len(leaf.URIs) != 1 || leaf.URIs[0].String() != "spiffe://mcpruntime.org/ns/mcp-team-acme/session/adapter-fake" {
		t.Fatalf("leaf URIs = %v, err = %v", leaf.URIs, err)
	}

	printed := out.String()
	for _, secret := range []string{"PRIVATE KEY", "BEGIN", string(block.Bytes[:16])} {
		if strings.Contains(printed, secret) {
			t.Fatalf("output leaked key material (%q): %s", secret, printed)
		}
	}
	for _, want := range []string{"issued spiffe://mcpruntime.org/ns/mcp-team-acme/session/adapter-fake", "--tls-client-cert " + filepath.Join(dir, "client.crt"), "--tls-client-key " + filepath.Join(dir, "client.key"), "--tls-ca-bundle " + filepath.Join(dir, "ca.crt")} {
		if !strings.Contains(printed, want) {
			t.Errorf("output missing %q:\n%s", want, printed)
		}
	}
}

func TestEnrollAdapterCertificateWritesNothingWhenIssuanceFails(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", configDir)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/runtime/adapter/preflight":
			_, _ = w.Write([]byte(`{"ready":false,"reason":"issuer down"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("MCP_PLATFORM_API_URL", server.URL)
	t.Setenv("MCP_PLATFORM_API_TOKEN", "test-token")
	client, err := platformapi.NewPlatformClient()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = enrollAdapterCertificate(context.Background(), client, platformSessionFlags{server: "demo", namespace: "mcp-team-acme", agent: "agt_test"}, "", &out)
	if err == nil {
		t.Fatal("expected enrollment failure")
	}
	if out.Len() != 0 {
		t.Fatalf("failed enrollment printed output: %q", out.String())
	}
	if _, statErr := os.Stat(filepath.Join(configDir, "certs")); !os.IsNotExist(statErr) {
		t.Fatalf("failed enrollment created certificate files: %v", statErr)
	}
}

func TestPinnedCABundleTrustsOnlyThatCA(t *testing.T) {
	pinned := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer pinned.Close()
	// httptest servers share one built-in certificate, so the second server
	// needs its own self-signed identity to be outside the pinned CA.
	otherKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "other"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	otherDER, err := x509.CreateCertificate(rand.Reader, otherTmpl, otherTmpl, &otherKey.PublicKey, otherKey)
	if err != nil {
		t.Fatal(err)
	}
	other := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	other.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{otherDER}, PrivateKey: otherKey}}}
	other.StartTLS()
	defer other.Close()

	caFile := filepath.Join(t.TempDir(), "ca.pem")
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pinned.Certificate().Raw})
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}

	resolved, err := identityFlags{tlsCABundle: caFile}.resolve()
	if err != nil {
		t.Fatal(err)
	}
	httpClient := &http.Client{Transport: resolved.transport.Base, Timeout: 5 * time.Second}
	defer httpClient.CloseIdleConnections()

	resp, err := httpClient.Get(pinned.URL)
	if err != nil {
		t.Fatalf("server signed by the pinned CA rejected: %v", err)
	}
	resp.Body.Close()
	if resp, err := httpClient.Get(other.URL); err == nil {
		resp.Body.Close()
		t.Fatal("server outside the pinned CA was accepted")
	} else if !strings.Contains(err.Error(), "unknown authority") {
		t.Fatalf("error = %v, want unknown authority", err)
	}

	// Without the pin the same server is not trusted.
	plain := &http.Client{Transport: newHTTPTransportWithTLS(&tls.Config{MinVersion: tls.VersionTLS12}), Timeout: 5 * time.Second}
	defer plain.CloseIdleConnections()
	if resp, err := plain.Get(pinned.URL); err == nil {
		resp.Body.Close()
		t.Fatal("self-signed server accepted without a pinned CA")
	}
}

func TestPinnedCABundleRejectsUnusableFiles(t *testing.T) {
	dir := t.TempDir()
	notPEM := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(notPEM, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"no PEM certificates": notPEM, "missing": filepath.Join(dir, "missing.pem"), "directory": dir} {
		t.Run(name, func(t *testing.T) {
			if _, err := (identityFlags{tlsCABundle: path}).resolve(); err == nil || !strings.Contains(err.Error(), "TLS config") {
				t.Fatalf("error = %v, want TLS config error", err)
			}
		})
	}
	if _, err := (identityFlags{tlsClientCert: filepath.Join(dir, "only-cert.pem")}).resolve(); err == nil || !strings.Contains(err.Error(), "TLS config") {
		t.Fatalf("cert without key: error = %v", err)
	}
}

func TestResolveAuthMTLSEnrollsUsableClientCertificate(t *testing.T) {
	var certCalls int32
	fakeMTLSServer(t, time.Now().Add(time.Hour), &certCalls)
	session := platformSessionFlags{server: "demo", agent: "ops-agent"}

	transport, stop, err := resolveAuth(context.Background(), identityFlags{trustDomain: "mcpruntime.org"}, &session, nil, nil)
	if err != nil {
		t.Fatalf("resolveAuth: %v", err)
	}
	defer stop()

	pair, err := tlsClientCert(t, transport)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(leaf.URIs) != 1 || leaf.URIs[0].String() != "spiffe://mcpruntime.org/ns/mcp-team-acme/session/adapter-fake" {
		t.Fatalf("client certificate identity = %v", leaf.URIs)
	}
	if pair.PrivateKey == nil {
		t.Fatal("client certificate has no local private key")
	}
	roots := transport.Base.(*http.Transport).TLSClientConfig.RootCAs
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Fatalf("client certificate does not chain to the enrolled CA: %v", err)
	}
}

func TestServiceSubcommandsRejectBadInputBeforeContactingDaemon(t *testing.T) {
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"client-config needs output": {[]string{"service", "profile", "client-config", "p1"}, "--output FILE is required"},
		"client-config needs id":     {[]string{"service", "profile", "client-config", "--output", filepath.Join(t.TempDir(), "c.json")}, "accepts 1 arg"},
		"remove needs id":            {[]string{"service", "profile", "remove"}, "accepts 1 arg"},
		"remove rejects extra args":  {[]string{"service", "profile", "remove", "a", "b"}, "accepts 1 arg"},
		"add needs server":           {[]string{"service", "profile", "add", "--runtime-url", "https://mcp.example.test/demo/mcp"}, `"server" not set`},
		"add needs runtime-url":      {[]string{"service", "profile", "add", "--server", "demo"}, `"runtime-url" not set`},
	} {
		t.Run(name, func(t *testing.T) {
			cmd := New(core.NewRuntime(nil))
			cmd.SetArgs(tc.args)
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})
			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want containing %q", err, tc.want)
			}
		})
	}
}
