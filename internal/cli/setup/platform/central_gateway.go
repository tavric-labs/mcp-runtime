package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spiffe/go-spiffe/v2/spiffeid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	k8syaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/kubernetes"

	"mcp-runtime/pkg/k8sclient"
)

// Names fixed by the central gateway contract (issue #1006). The operator and
// the gateway service use the same literals; none of them is configurable.
const (
	centralGatewayName         = "mcp-central-gateway"
	centralGatewayManifestPath = "k8s/25-mcp-central-gateway.yaml"
	centralGatewayContainer    = "central-gateway"
	centralGatewayDataPort     = 8092

	centralGatewayRoutesConfigMap = "mcp-central-gateway-routes"
	centralGatewayRoutesKey       = "routes.json"
	centralGatewayEmptyRoutes     = `{"version":1,"routes":[]}`

	centralGatewayTLSSecret           = "mcp-central-gateway-tls"                 // #nosec G101 -- Kubernetes object name.
	centralGatewayIngressClientSecret = "mcp-central-gateway-traefik-client-mtls" // #nosec G101 -- Kubernetes object name.
	centralGatewayTLSMount            = "/etc/mcp-central-gateway/tls"
	centralGatewayTLSVolume           = "tls"
	centralGatewayVerifiedHeader      = "X-MCP-Verified-SPIFFE-ID"

	// centralGatewayIngressControllerPolicy admits a Traefik that the static
	// policy in the manifest does not name. It is owned by setup, not by the
	// release wiring, so update never replaces a discovered identity.
	centralGatewayIngressControllerPolicy = "mcp-central-gateway-ingress-controller"
)

// operatorSetupCentralGateway reports whether the current setup run deploys
// the platform stack, and therefore the central gateway. deployOperatorStepCmd
// sets it from the plan before rendering operator env. Overridable in tests.
var operatorSetupCentralGateway = func() bool { return false }

func centralGatewayNamespace() string { return workloadNamespace(centralGatewayName) }

// centralGatewayMTLSSettings is what the gateway needs for the pinned
// Traefik -> gateway -> sidecar chain.
type centralGatewayMTLSSettings struct {
	issuer          string
	gatewaySPIFFEID string
	ingressSPIFFEID string
}

// centralGatewayMTLS decides plain versus mutual-TLS rendering with exactly
// the inputs setup hands the operator: adapter certificates on, a workload
// issuer and a trust domain. The operator uses the same three to decide
// whether sidecars pin the gateway and routes use https, so both sides always
// agree. It returns enabled=false with no error in plain mode; once mTLS is
// selected an unusable trust domain or ingress identity is an error, never a
// silent fall back to plain.
func centralGatewayMTLS() (centralGatewayMTLSSettings, bool, error) {
	issuer := strings.TrimSpace(os.Getenv("MCP_MTLS_CLUSTER_ISSUER"))
	rawTrustDomain := strings.TrimSpace(os.Getenv("MCP_TRUST_DOMAIN"))
	if !adapterCertificatesEnabled() || issuer == "" || rawTrustDomain == "" {
		return centralGatewayMTLSSettings{}, false, nil
	}
	trustDomain, err := spiffeid.TrustDomainFromString(rawTrustDomain)
	if err != nil {
		return centralGatewayMTLSSettings{}, false, fmt.Errorf("central gateway mTLS: MCP_TRUST_DOMAIN is not a valid SPIFFE trust domain: %w", err)
	}
	identity := detectIngressControllerIdentity()
	if strings.TrimSpace(identity.Namespace) == "" || strings.TrimSpace(identity.ServiceAccount) == "" {
		return centralGatewayMTLSSettings{}, false, fmt.Errorf("central gateway mTLS requires the Traefik Deployment identity to pin; setup could not read its namespace and service account. Check Kubernetes access and PLATFORM_TRAEFIK_NAMESPACE, then retry")
	}
	gatewayID, err := spiffeid.FromSegments(trustDomain, "ns", centralGatewayNamespace(), "sa", centralGatewayName)
	if err != nil {
		return centralGatewayMTLSSettings{}, false, fmt.Errorf("central gateway SPIFFE ID: %w", err)
	}
	ingressID, err := spiffeid.FromSegments(trustDomain, "ns", strings.TrimSpace(identity.Namespace), "sa", strings.TrimSpace(identity.ServiceAccount))
	if err != nil {
		return centralGatewayMTLSSettings{}, false, fmt.Errorf("ingress SPIFFE ID: %w", err)
	}
	return centralGatewayMTLSSettings{issuer: issuer, gatewaySPIFFEID: gatewayID.String(), ingressSPIFFEID: ingressID.String()}, true, nil
}

// prepareCentralGatewayClientGo creates what the gateway Deployment mounts
// before the manifest is applied: the route table (only when absent) and, for
// mTLS installs, its certificates.
func prepareCentralGatewayClientGo() error {
	clients, err := platformKubernetesClients()
	if err != nil {
		return err
	}
	ctx := context.Background()
	if err := ensureCentralGatewayRouteTable(ctx, clients.Clientset); err != nil {
		return fmt.Errorf("create central gateway route table: %w", err)
	}
	return ensureCentralGatewayCertificatesClientGo(ctx)
}

// ensureCentralGatewayRouteTable creates the empty route table when it does
// not exist. The operator owns the content afterwards, so an existing table is
// never read back into a write: a setup re-run must not reset live routes.
func ensureCentralGatewayRouteTable(ctx context.Context, clientset kubernetes.Interface) error {
	namespace := centralGatewayNamespace()
	_, err := clientset.CoreV1().ConfigMaps(namespace).Get(ctx, centralGatewayRoutesConfigMap, metav1.GetOptions{})
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return err
	}
	_, err = clientset.CoreV1().ConfigMaps(namespace).Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      centralGatewayRoutesConfigMap,
			Namespace: namespace,
			Labels:    map[string]string{"app.kubernetes.io/managed-by": "mcp-runtime"},
		},
		Data: map[string]string{centralGatewayRoutesKey: centralGatewayEmptyRoutes},
	}, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		return nil // the operator created it between the read and the write
	}
	return err
}

// ensureCentralGatewayCertificatesClientGo issues the gateway's serving and
// client certificate and the certificate Traefik presents to the gateway, both
// from the workload ClusterIssuer. Plain installs issue nothing.
func ensureCentralGatewayCertificatesClientGo(ctx context.Context) error {
	settings, enabled, err := centralGatewayMTLS()
	if err != nil || !enabled {
		return err
	}
	clients, err := platformKubernetesClients()
	if err != nil {
		return err
	}
	namespace := centralGatewayNamespace()
	certificates := []centralGatewayCertificate{
		{
			name: centralGatewayTLSSecret,
			uri:  settings.gatewaySPIFFEID,
			dns: []string{
				centralGatewayName,
				centralGatewayName + "." + namespace,
				centralGatewayName + "." + namespace + ".svc",
				centralGatewayName + "." + namespace + ".svc.cluster.local",
			},
			// Server towards Traefik, client towards the sidecars.
			usages: []any{"digital signature", "key encipherment", "server auth", "client auth"},
		},
		{
			name:   centralGatewayIngressClientSecret,
			uri:    settings.ingressSPIFFEID,
			usages: []any{"digital signature", "key encipherment", "client auth"},
		},
	}
	for _, certificate := range certificates {
		if err := ensureCentralGatewayCertificate(ctx, clients, namespace, settings.issuer, certificate); err != nil {
			return fmt.Errorf("central gateway certificate %s: %w", certificate.name, err)
		}
	}
	for _, certificate := range certificates {
		if err := k8sclient.WaitForCertificateReady(ctx, clients, namespace, certificate.name, 5*time.Minute); err != nil {
			return fmt.Errorf("central gateway certificate %s is not Ready; check that ClusterIssuer %s is Ready and that its approval policy allows %s: %w", certificate.name, settings.issuer, certificate.uri, err)
		}
	}
	return nil
}

type centralGatewayCertificate struct {
	name   string
	uri    string
	dns    []string
	usages []any
}

// The lifetime matches the per-server workload certificates the operator
// issues from the same ClusterIssuer; the gateway reloads rotated files.
func ensureCentralGatewayCertificate(ctx context.Context, clients *k8sclient.Clients, namespace, issuer string, certificate centralGatewayCertificate) error {
	spec := map[string]any{
		"secretName":  certificate.name,
		"duration":    "24h",
		"renewBefore": "8h",
		"uris":        []any{certificate.uri},
		"usages":      certificate.usages,
		"issuerRef":   map[string]any{"group": "cert-manager.io", "kind": "ClusterIssuer", "name": issuer},
	}
	if len(certificate.dns) > 0 {
		names := make([]any, len(certificate.dns))
		for i, name := range certificate.dns {
			names[i] = name
		}
		spec["dnsNames"] = names
	}
	resource := clients.Dynamic.Resource(analyticsCertificateGVR).Namespace(namespace)
	current, err := resource.Get(ctx, certificate.name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = resource.Create(ctx, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "cert-manager.io/v1",
			"kind":       "Certificate",
			"metadata": map[string]any{
				"name":      certificate.name,
				"namespace": namespace,
				"labels":    map[string]any{"app.kubernetes.io/managed-by": "mcp-runtime"},
			},
			"spec": spec,
		}}, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	if current.GetLabels()["app.kubernetes.io/managed-by"] != "mcp-runtime" {
		return fmt.Errorf("Certificate %s/%s is not managed by MCP Runtime", namespace, certificate.name)
	}
	current.Object["spec"] = spec
	_, err = resource.Update(ctx, current, metav1.UpdateOptions{})
	return err
}

// renderCentralGatewayManifest adds what only the live install knows to the
// central gateway manifest: the TLS settings for mTLS installs, and an ingress
// allowance for a Traefik the static policy does not name. Any other manifest,
// and a plain install behind a supported Traefik, is returned unchanged.
func renderCentralGatewayManifest(content string) (string, error) {
	if !strings.Contains(content, centralGatewayName) {
		return content, nil
	}
	var documents []*unstructured.Unstructured
	found := false
	decoder := k8syaml.NewYAMLOrJSONDecoder(strings.NewReader(content), 4096)
	for {
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err == io.EOF {
			break
		} else if err != nil {
			return "", err
		}
		if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			continue
		}
		document := &unstructured.Unstructured{}
		if err := document.UnmarshalJSON(raw); err != nil {
			return "", err
		}
		if len(document.Object) == 0 {
			continue
		}
		if document.GetKind() == "NetworkPolicy" && document.GetName() == centralGatewayIngressControllerPolicy {
			continue // re-rendered below from the live identity
		}
		found = found || document.GetKind() == "Deployment" && document.GetName() == centralGatewayName
		documents = append(documents, document)
	}
	if !found {
		return content, nil
	}
	settings, mtls, err := centralGatewayMTLS()
	if err != nil {
		return "", err
	}
	extraPolicy := centralGatewayIngressPolicyFor(detectIngressControllerIdentity())
	if !mtls && extraPolicy == nil {
		return content, nil
	}
	if extraPolicy != nil {
		documents = append(documents, &unstructured.Unstructured{Object: extraPolicy})
	}
	var result bytes.Buffer
	for _, document := range documents {
		if mtls && document.GetKind() == "Deployment" && document.GetName() == centralGatewayName {
			if err := wireCentralGatewayTLS(document.Object, settings); err != nil {
				return "", err
			}
		}
		data, err := json.Marshal(document.Object)
		if err != nil {
			return "", err
		}
		if result.Len() > 0 {
			result.WriteString("\n---\n")
		}
		result.Write(data)
		result.WriteByte('\n')
	}
	return result.String(), nil
}

// wireCentralGatewayTLS sets every TLS setting together; the gateway refuses a
// partial set. Both CA settings read ca.crt of the gateway's own certificate
// Secret: Traefik's client certificate and every sidecar certificate are
// issued by the same workload ClusterIssuer.
func wireCentralGatewayTLS(deployment map[string]any, settings centralGatewayMTLSSettings) error {
	path := []string{"spec", "template", "spec"}
	pod, found, err := unstructured.NestedMap(deployment, path...)
	if err != nil || !found {
		return fmt.Errorf("central gateway Deployment has no pod template: %v", err)
	}
	containers, _, _ := unstructured.NestedSlice(pod, "containers")
	wired := false
	for _, raw := range containers {
		container, ok := raw.(map[string]any)
		if !ok || container["name"] != centralGatewayContainer {
			continue
		}
		setAnalyticsEnv(container, map[string]string{
			"TLS_CERT_FILE":           centralGatewayTLSMount + "/tls.crt",
			"TLS_KEY_FILE":            centralGatewayTLSMount + "/tls.key",
			"TLS_CLIENT_CA_FILE":      centralGatewayTLSMount + "/ca.crt",
			"UPSTREAM_TLS_CA_FILE":    centralGatewayTLSMount + "/ca.crt",
			"TRUSTED_PROXY_SPIFFE_ID": settings.ingressSPIFFEID,
			"VERIFIED_SPIFFE_HEADER":  centralGatewayVerifiedHeader,
		})
		addAnalyticsMount(container, centralGatewayTLSVolume, centralGatewayTLSMount)
		wired = true
	}
	if !wired {
		return fmt.Errorf("central gateway Deployment has no %s container", centralGatewayContainer)
	}
	if err := unstructured.SetNestedSlice(pod, containers, "containers"); err != nil {
		return err
	}
	addAnalyticsVolume(pod, map[string]any{"name": centralGatewayTLSVolume, "secret": map[string]any{"secretName": centralGatewayTLSSecret}})
	return unstructured.SetNestedMap(deployment, pod, path...)
}

// centralGatewayIngressPolicyFor returns an ingress NetworkPolicy for a live
// Traefik identity that the manifest's static policy does not cover (it names
// the traefik and kube-system namespaces with the bundled and Helm labels).
// It returns nil when the identity is covered or not fully known.
func centralGatewayIngressPolicyFor(identity ingressControllerIdentity) map[string]any {
	namespace := strings.TrimSpace(identity.Namespace)
	if namespace == "" || len(identity.PodLabels) == 0 {
		return nil
	}
	standardNamespace := namespace == "traefik" || namespace == "kube-system"
	standardLabels := identity.PodLabels["app"] == "traefik" || identity.PodLabels["app.kubernetes.io/name"] == "traefik"
	if standardNamespace && standardLabels {
		return nil
	}
	podLabels := map[string]any{}
	for key, value := range identity.PodLabels {
		podLabels[key] = value
	}
	return map[string]any{
		"apiVersion": "networking.k8s.io/v1",
		"kind":       "NetworkPolicy",
		"metadata": map[string]any{
			"name":      centralGatewayIngressControllerPolicy,
			"namespace": centralGatewayNamespace(),
			"labels":    map[string]any{"app.kubernetes.io/managed-by": "mcp-runtime"},
		},
		"spec": map[string]any{
			"podSelector": map[string]any{"matchLabels": map[string]any{"app": centralGatewayName}},
			"policyTypes": []any{"Ingress"},
			"ingress": []any{map[string]any{
				"from": []any{map[string]any{
					"namespaceSelector": map[string]any{"matchLabels": map[string]any{"kubernetes.io/metadata.name": namespace}},
					"podSelector":       map[string]any{"matchLabels": podLabels},
				}},
				"ports": []any{map[string]any{"protocol": "TCP", "port": int64(centralGatewayDataPort)}},
			}},
		},
	}
}
