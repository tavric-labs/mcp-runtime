package resourcehistory

import (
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
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func rhTrustCertPEM(t *testing.T, cn string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: cn}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestResourceTrustPublicCertificates(t *testing.T) {
	one, two := rhTrustCertPEM(t, "one"), rhTrustCertPEM(t, "two")
	tests := []struct {
		name    string
		input   []byte
		want    string // exact output on success
		wantErr string
	}{
		{name: "single certificate", input: one, want: string(one)},
		{name: "bundle keeps order", input: append(append([]byte{}, one...), two...), want: string(one) + string(two)},
		{name: "too large", input: []byte(strings.Repeat("a", 256<<10+1)), wantErr: "certificate bundle too large"},
		{name: "empty", input: nil, wantErr: "certificate bundle empty"},
		{name: "whitespace only", input: []byte(" \n\t "), wantErr: "certificate bundle empty"},
		{name: "private key block", input: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("never-public")}), wantErr: "public certificate PEM required"},
		{name: "certificate with headers", input: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Headers: map[string]string{"Proc-Type": "4,ENCRYPTED"}, Bytes: []byte("x")}), wantErr: "public certificate PEM required"},
		{name: "not PEM", input: []byte("garbage"), wantErr: "public certificate PEM required"},
		{name: "invalid DER", input: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("not-der")}), wantErr: "invalid public certificate"},
		{name: "trailing junk", input: append(append([]byte{}, one...), []byte("junk")...), wantErr: "public certificate PEM required"},
		{name: "private key after certificate", input: append(append([]byte{}, one...), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("k")})...), wantErr: "public certificate PEM required"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := PublicCertificates(tc.input)
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("err=%v want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || string(got) != tc.want {
				t.Fatalf("got=%q err=%v", got, err)
			}
		})
	}
}

func TestResourceTrustDecodeTargets(t *testing.T) {
	cert := string(rhTrustCertPEM(t, "node"))
	good := func(mutate func(*Target)) Target {
		v := Target{Name: "n1", UID: "u1", Address: "10.0.0.1", ServerName: "n1.local", CertificatePEM: cert}
		if mutate != nil {
			mutate(&v)
		}
		return v
	}
	encode := func(targets ...Target) string {
		s, err := EncodeTargets(targets)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	many := make([]Target, 65)
	for i := range many {
		many[i] = good(func(v *Target) { v.Name = "n" + strconv.Itoa(i) })
	}
	manyJSON, _ := EncodeTargets(many[:64])
	tooMany := "[" + strings.Repeat(`{},`, 64) + "{}]"
	tests := []struct {
		name    string
		input   string
		wantErr string
	}{
		{name: "valid", input: encode(good(nil))},
		{name: "valid ipv6", input: encode(good(func(v *Target) { v.Address = "fd00::1" }))},
		{name: "64 targets", input: manyJSON},
		{name: "too large", input: strings.Repeat(" ", 900<<10+1), wantErr: "resource trust configuration too large"},
		{name: "invalid json", input: "{", wantErr: "invalid resource trust configuration"},
		{name: "65 targets", input: tooMany, wantErr: "invalid resource trust configuration"},
		{name: "empty name", input: encode(good(func(v *Target) { v.Name = "" })), wantErr: "invalid resource trust identity"},
		{name: "empty uid", input: encode(good(func(v *Target) { v.UID = "" })), wantErr: "invalid resource trust identity"},
		{name: "empty server name", input: encode(good(func(v *Target) { v.ServerName = "" })), wantErr: "invalid resource trust identity"},
		{name: "hostname address", input: encode(good(func(v *Target) { v.Address = "kubelet.local" })), wantErr: "invalid resource trust identity"},
		{name: "empty address", input: encode(good(func(v *Target) { v.Address = "" })), wantErr: "invalid resource trust identity"},
		{name: "duplicate name", input: encode(good(nil), good(nil)), wantErr: "duplicate resource trust identity"},
		{name: "bad certificate", input: encode(good(func(v *Target) { v.CertificatePEM = "nope" })), wantErr: "public certificate PEM required"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DecodeTargets(tc.input)
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("err=%v want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || len(got) == 0 {
				t.Fatalf("got=%v err=%v", got, err)
			}
		})
	}

	t.Run("normalizes certificate", func(t *testing.T) {
		got, err := DecodeTargets(encode(good(func(v *Target) { v.CertificatePEM = "\n\n" + cert + "\n" })))
		if err != nil || got["n1"].CertificatePEM != cert {
			t.Fatalf("pem=%q err=%v", got["n1"].CertificatePEM, err)
		}
	})
	t.Run("encode rejects 65", func(t *testing.T) {
		if _, err := EncodeTargets(many); err == nil || err.Error() != "resource history supports at most 64 nodes" {
			t.Fatalf("err=%v", err)
		}
	})
}

func TestResourceTrustMatches(t *testing.T) {
	target := Target{Name: "n1", UID: "u1", Address: "10.0.0.1"}
	node := func(name, uid string, addrs ...corev1.NodeAddress) corev1.Node {
		return corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(uid)}, Status: corev1.NodeStatus{Addresses: addrs}}
	}
	internal := corev1.NodeAddress{Type: corev1.NodeInternalIP, Address: "10.0.0.1"}
	tests := []struct {
		name string
		node corev1.Node
		want bool
	}{
		{"current", node("n1", "u1", internal), true},
		{"multiple addresses", node("n1", "u1", corev1.NodeAddress{Type: corev1.NodeHostName, Address: "n1"}, internal), true},
		{"name differs", node("n2", "u1", internal), false},
		{"uid differs", node("n1", "u2", internal), false},
		{"address differs", node("n1", "u1", corev1.NodeAddress{Type: corev1.NodeInternalIP, Address: "10.0.0.2"}), false},
		{"external ip with same value", node("n1", "u1", corev1.NodeAddress{Type: corev1.NodeExternalIP, Address: "10.0.0.1"}), false},
		{"hostname with same value", node("n1", "u1", corev1.NodeAddress{Type: corev1.NodeHostName, Address: "10.0.0.1"}), false},
		{"no addresses", node("n1", "u1"), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := target.matches(tc.node); got != tc.want {
				t.Fatalf("matches=%v want %v", got, tc.want)
			}
		})
	}
}

func TestResourceTrustHTTPClient(t *testing.T) {
	var hits atomic.Int32
	foreign := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer foreign.Close()
	redirector := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, foreign.URL, http.StatusFound)
	}))
	defer redirector.Close()
	pemOf := func(s *httptest.Server) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}))
	}

	t.Run("redirect is not followed", func(t *testing.T) {
		client := Target{ServerName: "127.0.0.1", CertificatePEM: pemOf(redirector) + pemOf(foreign)}.httpClient()
		defer client.CloseIdleConnections()
		resp, err := client.Get(redirector.URL)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusFound || hits.Load() != 0 {
			t.Fatalf("status=%d redirected hits=%d", resp.StatusCode, hits.Load())
		}
	})
	t.Run("only supplied certificate is trusted", func(t *testing.T) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "other"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		other := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		other.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
		other.StartTLS()
		defer other.Close()
		client := Target{ServerName: "127.0.0.1", CertificatePEM: pemOf(redirector)}.httpClient()
		defer client.CloseIdleConnections()
		if resp, err := client.Get(other.URL); err == nil {
			resp.Body.Close()
			t.Fatal("server with an untrusted certificate accepted")
		}
	})
}
