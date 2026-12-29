package platform

import (
	"context"
	"fmt"
	"maps"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"mcp-runtime/internal/cli/core"
)

const (
	// runtimeAPIIngressEgressPolicy is the static policy in
	// k8s/22-split-api-networkpolicy.yaml. It lets runtime-api reach the
	// supported Traefik placements on defaultIngressControllerTLSPort, and
	// `mcp-runtime update` delivers it.
	runtimeAPIIngressEgressPolicy = "mcp-runtime-api-ingress-egress"
	// runtimeAPIIngressControllerEgressPolicy admits a live Traefik that the
	// static policy does not cover. Setup owns it; update never rewrites it.
	runtimeAPIIngressControllerEgressPolicy = "mcp-runtime-api-ingress-controller-egress"
	// defaultIngressControllerTLSPort is the websecure container port of the
	// bundled Traefik (config/ingress/base) and of the k3s Helm chart.
	defaultIngressControllerTLSPort = 8443
)

// standardIngressControllerPlacement reports whether the static policies,
// which name the traefik and kube-system namespaces with the bundled and Helm
// pod labels, already select this identity's pods.
func standardIngressControllerPlacement(identity ingressControllerIdentity) bool {
	namespace := strings.TrimSpace(identity.Namespace)
	standardNamespace := namespace == "traefik" || namespace == "kube-system"
	standardLabels := identity.PodLabels["app"] == "traefik" || identity.PodLabels["app.kubernetes.io/name"] == "traefik"
	return standardNamespace && standardLabels
}

// runtimeAPIIngressControllerEgressFor returns the extra egress policy a live
// Traefik identity needs, and whether the identity is known well enough to
// decide. A known identity that the static policy covers needs none.
//
// runtime-api probes live inventory through each server's public URL. Where
// that host resolves in-cluster to the ingress controller, a CNI that
// evaluates policy after Service DNAT sees the Traefik pod and its TLS
// listener, not a public address on 443.
func runtimeAPIIngressControllerEgressFor(identity ingressControllerIdentity) (*networkingv1.NetworkPolicy, bool) {
	namespace := strings.TrimSpace(identity.Namespace)
	if namespace == "" || len(identity.PodLabels) == 0 {
		return nil, false
	}
	port := identity.TLSPort
	if port == 0 {
		port = defaultIngressControllerTLSPort
	}
	if standardIngressControllerPlacement(identity) && port == defaultIngressControllerTLSPort {
		return nil, true
	}
	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      runtimeAPIIngressControllerEgressPolicy,
			Namespace: core.ComponentNamespace("runtime-api"),
			Labels:    map[string]string{"app.kubernetes.io/managed-by": "mcp-runtime"},
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "mcp-runtime-api"}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress: []networkingv1.NetworkPolicyEgressRule{{
				To: []networkingv1.NetworkPolicyPeer{{
					NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": namespace}},
					PodSelector:       &metav1.LabelSelector{MatchLabels: maps.Clone(identity.PodLabels)},
				}},
				Ports: []networkingv1.NetworkPolicyPort{{Protocol: protocolPtr(corev1.ProtocolTCP), Port: intstrPtr(port)}},
			}},
		},
	}, true
}

// ensureRuntimeAPIIngressControllerEgressClientGo keeps the setup-owned extra
// policy in step with the live Traefik identity: present when the static
// policy does not cover it, removed when it does. An identity that could not
// be read changes nothing.
func ensureRuntimeAPIIngressControllerEgressClientGo() error {
	desired, known := runtimeAPIIngressControllerEgressFor(detectIngressControllerIdentity())
	if !known {
		return nil
	}
	clients, err := platformKubernetesClients()
	if err != nil {
		return err
	}
	ctx := context.Background()
	policies := clients.Clientset.NetworkingV1().NetworkPolicies(core.ComponentNamespace("runtime-api"))
	if desired == nil {
		if err := policies.Delete(ctx, runtimeAPIIngressControllerEgressPolicy, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("remove runtime-api ingress controller egress NetworkPolicy: %w", err)
		}
		return nil
	}
	existing, err := policies.Get(ctx, desired.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		if _, err := policies.Create(ctx, desired, metav1.CreateOptions{}); err != nil {
			return fmt.Errorf("create runtime-api ingress controller egress NetworkPolicy: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("read runtime-api ingress controller egress NetworkPolicy: %w", err)
	}
	existing.Labels = desired.Labels
	existing.Spec = desired.Spec
	if _, err := policies.Update(ctx, existing, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("update runtime-api ingress controller egress NetworkPolicy: %w", err)
	}
	return nil
}
