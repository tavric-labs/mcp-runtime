package platform

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"io"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"mcp-runtime/internal/cli/core"
	"strings"
	"testing"
	"time"
)

func TestGenerateOperatorWebhookCertificate(t *testing.T) {
	caPEM, caKeyPEM, certPEM, keyPEM, err := generateOperatorWebhookCertificate(time.Date(2026, 5, 15, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("generateOperatorWebhookCertificate failed: %v", err)
	}

	caBlock, _ := pem.Decode(caPEM)
	if caBlock == nil {
		t.Fatal("expected CA certificate PEM block")
	}
	caCert, err := x509.ParseCertificate(caBlock.Bytes)
	if err != nil {
		t.Fatalf("parse CA certificate: %v", err)
	}
	if !caCert.IsCA {
		t.Fatal("expected CA certificate to be a CA")
	}
	caKeyBlock, _ := pem.Decode(caKeyPEM)
	if caKeyBlock == nil {
		t.Fatal("expected CA private key PEM block")
	}

	certBlock, _ := pem.Decode(certPEM)
	if certBlock == nil {
		t.Fatal("expected serving certificate PEM block")
	}
	servingCert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		t.Fatalf("parse serving certificate: %v", err)
	}
	if servingCert.IsCA {
		t.Fatal("serving certificate should not be a CA")
	}
	keyBlock, _ := pem.Decode(keyPEM)
	if keyBlock == nil {
		t.Fatal("expected serving private key PEM block")
	}

	roots := x509.NewCertPool()
	roots.AddCert(caCert)
	serviceDNS := operatorWebhookServiceName + "." + core.NamespaceMCPRuntime + ".svc"
	if _, err := servingCert.Verify(x509.VerifyOptions{DNSName: serviceDNS, Roots: roots}); err != nil {
		t.Fatalf("serving certificate did not verify for %s: %v", serviceDNS, err)
	}
	if !caCert.NotAfter.After(servingCert.NotAfter) {
		t.Fatalf("CA expiry %s must outlive serving certificate expiry %s", caCert.NotAfter, servingCert.NotAfter)
	}
}

func TestReusableOperatorWebhookServingCert(t *testing.T) {
	issued := time.Date(2026, 5, 15, 0, 0, 0, 0, time.UTC)
	caPEM, _, certPEM, keyPEM, err := generateOperatorWebhookCertificate(issued)
	if err != nil {
		t.Fatalf("generateOperatorWebhookCertificate failed: %v", err)
	}

	if !reusableOperatorWebhookServingCert(caPEM, certPEM, keyPEM, issued) {
		t.Fatal("expected freshly generated certificate to be reusable")
	}
	insideRenewalWindow := issued.AddDate(1, 0, 0).Add(-29 * 24 * time.Hour)
	if reusableOperatorWebhookServingCert(caPEM, certPEM, keyPEM, insideRenewalWindow) {
		t.Fatal("expected certificate inside the renewal window to be rotated")
	}
	if reusableOperatorWebhookServingCert(nil, certPEM, keyPEM, issued) {
		t.Fatal("expected secret without ca.crt to be rotated")
	}

	_, _, _, otherKeyPEM, err := generateOperatorWebhookCertificate(issued)
	if err != nil {
		t.Fatalf("generateOperatorWebhookCertificate failed: %v", err)
	}
	if reusableOperatorWebhookServingCert(caPEM, certPEM, otherKeyPEM, issued) {
		t.Fatal("expected mismatched private key to be rotated")
	}
}

func operatorWebhookSecretJSON(caPEM, caKeyPEM, certPEM, keyPEM []byte) []byte {
	return []byte(fmt.Sprintf(`{"data":{"ca.crt":%q,"ca.key":%q,"tls.crt":%q,"tls.key":%q}}`,
		base64.StdEncoding.EncodeToString(caPEM),
		base64.StdEncoding.EncodeToString(caKeyPEM),
		base64.StdEncoding.EncodeToString(certPEM),
		base64.StdEncoding.EncodeToString(keyPEM)))
}

func TestEnsureOperatorWebhookTLSSecretReusesValidSecret(t *testing.T) {
	caPEM, caKeyPEM, certPEM, keyPEM, err := generateOperatorWebhookCertificate(time.Now().UTC())
	if err != nil {
		t.Fatalf("generateOperatorWebhookCertificate failed: %v", err)
	}
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			if commandHasArgs(spec, "get", "secret", operatorWebhookSecretName) {
				return &core.MockCommand{Args: spec.Args, OutputData: operatorWebhookSecretJSON(caPEM, caKeyPEM, certPEM, keyPEM)}
			}
			if commandHasArgs(spec, "apply") {
				t.Errorf("expected no apply while reusing webhook secret, got %#v", spec.Args)
			}
			return &core.MockCommand{Args: spec.Args}
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	got, err := ensureOperatorWebhookTLSSecret(kubectl)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(got) != string(caPEM) {
		t.Fatal("expected existing CA bundle to be returned without rotation")
	}
}

func TestEnsureOperatorWebhookTLSSecretRenewsExpiringServingCert(t *testing.T) {
	// Issued ~11.5 months ago, the serving certificate expires inside the
	// 30-day renewal window and must be re-signed with the stored CA.
	caPEM, caKeyPEM, certPEM, keyPEM, err := generateOperatorWebhookCertificate(time.Now().UTC().AddDate(0, -11, -15))
	if err != nil {
		t.Fatalf("generateOperatorWebhookCertificate failed: %v", err)
	}
	applied := 0
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "get", "secret", operatorWebhookSecretName) {
				cmd.OutputData = operatorWebhookSecretJSON(caPEM, caKeyPEM, certPEM, keyPEM)
			}
			if commandHasArgs(spec, "apply") {
				applied++
				cmd.RunFunc = func() error {
					_, err := io.ReadAll(cmd.StdinR)
					return err
				}
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	got, err := ensureOperatorWebhookTLSSecret(kubectl)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if applied == 0 {
		t.Fatal("expected expiring webhook secret to be re-applied")
	}
	if string(got) != string(caPEM) {
		t.Fatal("expected serving-certificate renewal to keep the existing CA bundle")
	}
}

func TestEnsureOperatorWebhookTLSSecretRotatesLegacySecretWithoutCAKey(t *testing.T) {
	caPEM, _, certPEM, keyPEM, err := generateOperatorWebhookCertificate(time.Now().UTC().AddDate(0, -11, -15))
	if err != nil {
		t.Fatalf("generateOperatorWebhookCertificate failed: %v", err)
	}
	applied := 0
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if commandHasArgs(spec, "get", "secret", operatorWebhookSecretName) {
				cmd.OutputData = []byte(fmt.Sprintf(`{"data":{"ca.crt":%q,"tls.crt":%q,"tls.key":%q}}`,
					base64.StdEncoding.EncodeToString(caPEM),
					base64.StdEncoding.EncodeToString(certPEM),
					base64.StdEncoding.EncodeToString(keyPEM)))
			}
			if commandHasArgs(spec, "apply") {
				applied++
				cmd.RunFunc = func() error {
					_, err := io.ReadAll(cmd.StdinR)
					return err
				}
			}
			return cmd
		},
	}
	kubectl := core.NewTestKubectlClient(mock)

	got, err := ensureOperatorWebhookTLSSecret(kubectl)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if applied == 0 {
		t.Fatal("expected legacy webhook secret without ca.key to be re-applied")
	}
	if string(got) == string(caPEM) {
		t.Fatal("expected legacy secret without ca.key to rotate the CA bundle")
	}
}

func TestEnsureOperatorWebhookTLSSecretClientGoReusesValidSecret(t *testing.T) {
	caPEM, caKeyPEM, certPEM, keyPEM, err := generateOperatorWebhookCertificate(time.Now().UTC())
	if err != nil {
		t.Fatalf("generateOperatorWebhookCertificate failed: %v", err)
	}
	resetPlatformKubeconfig(t)
	swapKubernetesClientsForTest(t, newPlatformKubernetesTestClients([]runtime.Object{&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: operatorWebhookSecretName, Namespace: core.NamespaceMCPRuntime},
		Type:       corev1.SecretTypeTLS,
		Data: map[string][]byte{
			"ca.crt":  caPEM,
			"ca.key":  caKeyPEM,
			"tls.crt": certPEM,
			"tls.key": keyPEM,
		},
	}}, nil))

	got, err := ensureOperatorWebhookTLSSecretClientGo()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(got) != string(caPEM) {
		t.Fatal("expected existing CA bundle to be returned without rotation")
	}
}

func TestInjectOperatorWebhookCABundleQualifiesConfigurationNames(t *testing.T) {
	rendered, err := injectOperatorWebhookCABundle([]byte(`
apiVersion: admissionregistration.k8s.io/v1
kind: MutatingWebhookConfiguration
metadata:
  name: mutating-webhook-configuration
webhooks:
- name: example
  clientConfig: {}
---
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingWebhookConfiguration
metadata:
  name: validating-webhook-configuration
webhooks:
- name: example
  clientConfig: {}
`), []byte("test-ca"))
	if err != nil {
		t.Fatalf("injectOperatorWebhookCABundle failed: %v", err)
	}
	body := string(rendered)
	for _, expected := range []string{
		"name: mcp-runtime-mutating-webhook-configuration",
		"name: mcp-runtime-validating-webhook-configuration",
		"caBundle:",
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("rendered webhook manifest missing %q:\n%s", expected, body)
		}
	}
}
