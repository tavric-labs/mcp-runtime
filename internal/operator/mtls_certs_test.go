package operator

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
)

func mtlsServer() *mcpv1alpha1.MCPServer {
	return &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "secure-server", Namespace: "mcp-servers-org"},
		Spec: mcpv1alpha1.MCPServerSpec{
			Image:       "example.com/secure-server",
			ServicePort: 80,
			Gateway:     &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(true), Port: 8091, Image: "example.com/gw:latest"},
			Auth:        &mcpv1alpha1.AuthConfig{},
		},
	}
}

func TestTraefikProxySPIFFEID(t *testing.T) {
	r := MCPServerReconciler{
		GatewayProxyImage: "example.com/mcp-gateway:test", AdapterTrustDomain: "example.org"}
	got, err := r.traefikProxySPIFFEID(mtlsServer())
	if err != nil || got != "spiffe://example.org/ns/traefik/sa/traefik" {
		t.Fatalf("traefikProxySPIFFEID = (%q, %v)", got, err)
	}
	emptyReconciler := MCPServerReconciler{
		GatewayProxyImage: "example.com/mcp-gateway:test"}
	got, err = emptyReconciler.traefikProxySPIFFEID(mtlsServer())
	if err != nil || got != "" {
		t.Fatalf("traefikProxySPIFFEID without trust domain = (%q, %v), want empty and no error", got, err)
	}
}

// An invalid identity must be an error, never an empty string: callers treat
// "" as "no mTLS configured" and would silently drop the gateway's ingress pin.
func TestTraefikProxySPIFFEIDRejectsInvalidInputs(t *testing.T) {
	cases := map[string]MCPServerReconciler{
		"uppercase trust domain": {AdapterTrustDomain: "Example.org"},
		"trust domain with path": {AdapterTrustDomain: "example.org/evil"},
		"namespace with slash":   {AdapterTrustDomain: "example.org", IngressControllerNamespace: "traefik/x"},
		"service account space":  {AdapterTrustDomain: "example.org", IngressControllerServiceAccount: "trae fik"},
	}
	for name, r := range cases {
		t.Run(name, func(t *testing.T) {
			if got, err := r.traefikProxySPIFFEID(mtlsServer()); err == nil {
				t.Fatalf("traefikProxySPIFFEID = %q, want error", got)
			}
		})
	}
}

func TestInvalidTrustDomainFailsGatewayAndCertificateReconcile(t *testing.T) {
	r := MCPServerReconciler{
		GatewayProxyImage: "example.com/mcp-gateway:test", AdapterCertificatesEnabled: true,
		AdapterTrustDomain: "Example.org", MTLSClusterIssuer: "mcp-runtime-ca"}
	if _, err := r.buildGatewayContainer(mtlsServer()); err == nil {
		t.Fatal("buildGatewayContainer with an invalid trust domain succeeded; the ingress pin would be dropped")
	}
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	r.Client = fake.NewClientBuilder().WithScheme(scheme).Build()
	if err := r.reconcileTraefikClientCertificate(context.Background(), mtlsServer()); err == nil {
		t.Fatal("reconcileTraefikClientCertificate with an invalid trust domain succeeded")
	}
}

func TestReconcileTraefikClientCertificateRequiresIssuerAndTrustDomain(t *testing.T) {
	// Without platform PKI the reconcile only cleans up stale resources, so it
	// needs a client that reports them as already gone.
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	newClient := func() client.Client { return fake.NewClientBuilder().WithScheme(scheme).Build() }
	t.Run("missing issuer", func(t *testing.T) {
		r := MCPServerReconciler{
			GatewayProxyImage: "example.com/mcp-gateway:test", Client: newClient(), AdapterTrustDomain: "example.org"} // no MTLSClusterIssuer
		err := r.reconcileTraefikClientCertificate(context.Background(), mtlsServer())
		if err != nil {
			t.Fatalf("without configured platform PKI, expected no-op; got %v", err)
		}
	})
	t.Run("missing trust domain", func(t *testing.T) {
		r := MCPServerReconciler{
			GatewayProxyImage: "example.com/mcp-gateway:test", Client: newClient(), MTLSClusterIssuer: "mcp-runtime-ca"}
		err := r.reconcileTraefikClientCertificate(context.Background(), mtlsServer())
		if err != nil {
			t.Fatalf("without configured platform PKI, expected no-op; got %v", err)
		}
	})
}

func TestReconcileMTLSTrustBundle(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	bundleKey := types.NamespacedName{Name: "secure-server-mtls-ca", Namespace: "mcp-servers-org"}
	gatewaySecret := func() *corev1.Secret {
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "secure-server-gateway-mtls", Namespace: "mcp-servers-org"},
			Data:       map[string][]byte{"ca.crt": []byte("CA-PEM"), "tls.crt": []byte("LEAF"), "tls.key": []byte("KEY")},
		}
	}

	t.Run("materializes bundle from gateway ca.crt", func(t *testing.T) {
		server := mtlsServer()
		client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(server, gatewaySecret()).Build()
		r := MCPServerReconciler{
			GatewayProxyImage: "example.com/mcp-gateway:test", Client: client, Scheme: scheme, AdapterCertificatesEnabled: true, AdapterTrustDomain: "example.org", MTLSClusterIssuer: "mcp-runtime-ca"}
		if err := r.reconcileMTLSTrustBundle(context.Background(), server); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
		var bundle corev1.Secret
		if err := client.Get(context.Background(), bundleKey, &bundle); err != nil {
			t.Fatalf("expected bundle secret: %v", err)
		}
		if string(bundle.Data["tls.ca"]) != "CA-PEM" || string(bundle.Data["ca.crt"]) != "CA-PEM" {
			t.Fatalf("bundle data = %v, want CA-PEM under tls.ca and ca.crt", bundle.Data)
		}
	})

	t.Run("skips when gateway certificate not yet issued", func(t *testing.T) {
		server := mtlsServer()
		client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(server).Build()
		r := MCPServerReconciler{
			GatewayProxyImage: "example.com/mcp-gateway:test", Client: client, Scheme: scheme, AdapterCertificatesEnabled: true, AdapterTrustDomain: "example.org", MTLSClusterIssuer: "mcp-runtime-ca"}
		if err := r.reconcileMTLSTrustBundle(context.Background(), server); err != nil {
			t.Fatalf("reconcile should not error when gateway secret absent: %v", err)
		}
		var bundle corev1.Secret
		if err := client.Get(context.Background(), bundleKey, &bundle); !apierrors.IsNotFound(err) {
			t.Fatalf("expected no bundle yet, got %v", err)
		}
	})

}

func TestGatewaySidecarPinsTrustedProxyForMTLS(t *testing.T) {
	r := MCPServerReconciler{
		GatewayProxyImage: "example.com/mcp-gateway:test", AdapterCertificatesEnabled: true, AdapterTrustDomain: "example.org", MTLSClusterIssuer: "mcp-runtime-ca"}
	container, err := r.buildGatewayContainer(mtlsServer())
	if err != nil {
		t.Fatalf("buildGatewayContainer: %v", err)
	}
	env := map[string]string{}
	for _, e := range container.Env {
		env[e.Name] = e.Value
	}
	if env["TRUSTED_PROXY_SPIFFE_ID"] != "spiffe://example.org/ns/traefik/sa/traefik" {
		t.Fatalf("TRUSTED_PROXY_SPIFFE_ID = %q, want the traefik SPIFFE id", env["TRUSTED_PROXY_SPIFFE_ID"])
	}
	if env["TLS_CLIENT_CA_FILE"] == "" {
		t.Fatal("expected TLS_CLIENT_CA_FILE to be set for mtls gateway")
	}
}

// Adapter certificates reroute a gateway server through an IngressRoute and an
// mTLS gateway hop, so they need the explicit opt-in, Traefik, and a gateway;
// platform PKI being present (as in test mode) is not enough.
func TestUsesAdapterCertificatesRequiresOptInTraefikAndGateway(t *testing.T) {
	pki := MCPServerReconciler{
		GatewayProxyImage: "example.com/mcp-gateway:test", AdapterTrustDomain: "example.org", MTLSClusterIssuer: "mcp-runtime-ca"}
	enabled := pki
	enabled.AdapterCertificatesEnabled = true

	if pki.usesAdapterCertificates(mtlsServer()) {
		t.Fatal("platform PKI alone must not enable adapter certificates")
	}
	if !enabled.usesAdapterCertificates(mtlsServer()) {
		t.Fatal("opt-in with platform PKI should enable adapter certificates for a Traefik gateway server")
	}
	withoutOAuth := mtlsServer()
	withoutOAuth.Spec.Auth = nil
	if !enabled.usesAdapterCertificates(withoutOAuth) {
		t.Fatal("adapter certificates must remain available when OAuth is disabled")
	}
	nginx := mtlsServer()
	nginx.Spec.IngressClass = "nginx"
	if enabled.usesAdapterCertificates(nginx) {
		t.Fatal("non-Traefik ingress classes must keep their plain Ingress")
	}
	standalone := mtlsServer()
	standalone.Spec.Gateway.Enabled = mcpv1alpha1.BoolPtr(false)
	if enabled.usesAdapterCertificates(standalone) {
		t.Fatal("a server without a gateway cannot validate the certificate hop")
	}
}

func TestAdapterCertificateEntryPointsFollowOperatorDefault(t *testing.T) {
	if got := (&MCPServerReconciler{
		GatewayProxyImage: "example.com/mcp-gateway:test"}).adapterCertificateEntryPoints(); len(got) != 1 || got[0] != "websecure" {
		t.Fatalf("entryPoints = %v, want [websecure] fallback", got)
	}
	got := (&MCPServerReconciler{
		GatewayProxyImage: "example.com/mcp-gateway:test", DefaultIngressEntryPoints: "web, websecure"}).adapterCertificateEntryPoints()
	if len(got) != 2 || got[0] != "web" || got[1] != "websecure" {
		t.Fatalf("entryPoints = %v, want the operator's configured entrypoints", got)
	}
}

func TestReconcilePlatformClientAuthCA(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	key := types.NamespacedName{Name: platformClientAuthCASecret, Namespace: "traefik"}

	t.Run("nothing to publish creates no Secret", func(t *testing.T) {
		tests := []struct {
			name      string
			namespace string
			ca        []byte
		}{
			{name: "empty namespace", namespace: "", ca: []byte("ca")},
			{name: "blank namespace", namespace: "  ", ca: []byte("ca")},
			{name: "empty CA", namespace: "traefik", ca: nil},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				c := fake.NewClientBuilder().WithScheme(scheme).Build()
				r := MCPServerReconciler{Client: c, DefaultIngressTLSSecretNamespace: tc.namespace}
				if err := r.reconcilePlatformClientAuthCA(ctx, tc.ca); err != nil {
					t.Fatalf("reconcilePlatformClientAuthCA: %v", err)
				}
				var list corev1.SecretList
				if err := c.List(ctx, &list); err != nil {
					t.Fatal(err)
				}
				if len(list.Items) != 0 {
					t.Fatalf("created %d Secrets, want none", len(list.Items))
				}
			})
		}
	})

	t.Run("creates a shared unowned Secret and updates it on CA change", func(t *testing.T) {
		c := fake.NewClientBuilder().WithScheme(scheme).Build()
		r := MCPServerReconciler{Client: c, DefaultIngressTLSSecretNamespace: "traefik"}
		if err := r.reconcilePlatformClientAuthCA(ctx, []byte("ca-v1")); err != nil {
			t.Fatalf("create: %v", err)
		}
		var got corev1.Secret
		if err := c.Get(ctx, key, &got); err != nil {
			t.Fatalf("get created Secret: %v", err)
		}
		if string(got.Data["tls.ca"]) != "ca-v1" || string(got.Data["ca.crt"]) != "ca-v1" {
			t.Fatalf("data = %v, want tls.ca and ca.crt = ca-v1", got.Data)
		}
		if got.Labels["app.kubernetes.io/managed-by"] != "mcp-runtime" {
			t.Fatalf("labels = %v, want managed-by mcp-runtime", got.Labels)
		}
		if len(got.OwnerReferences) != 0 {
			t.Fatalf("ownerReferences = %v, want none (shared by all servers)", got.OwnerReferences)
		}
		if got.Type != corev1.SecretTypeOpaque {
			t.Fatalf("type = %q, want Opaque", got.Type)
		}

		if err := r.reconcilePlatformClientAuthCA(ctx, []byte("ca-v2")); err != nil {
			t.Fatalf("update: %v", err)
		}
		if err := c.Get(ctx, key, &got); err != nil {
			t.Fatal(err)
		}
		if string(got.Data["tls.ca"]) != "ca-v2" || string(got.Data["ca.crt"]) != "ca-v2" {
			t.Fatalf("data after CA change = %v, want ca-v2", got.Data)
		}
	})
}
