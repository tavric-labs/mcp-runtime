package operator

import (
	"context"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
)

func containerEnv(container corev1.Container, name string) (string, bool) {
	for _, env := range container.Env {
		if env.Name == name {
			return env.Value, true
		}
	}
	return "", false
}

func TestGatewayContainerPinsCentralGatewayWhenEnabled(t *testing.T) {
	r := mtlsCentralReconciler(&MCPServerReconciler{GatewayProxyImage: "example.com/mcp-gateway:test", CentralGatewayEnabled: true})
	server := centralServer("team-a", "demo")
	server.Spec.Auth = &mcpv1alpha1.AuthConfig{}

	container, err := r.buildGatewayContainer(server)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := containerEnv(container, "TRUSTED_PROXY_SPIFFE_ID"); got != "spiffe://example.org/ns/mcp-platform/sa/mcp-central-gateway" {
		t.Fatalf("TRUSTED_PROXY_SPIFFE_ID = %q, want the central gateway identity", got)
	}
}

func TestGatewayContainerPinsTraefikWhenDisabled(t *testing.T) {
	r := mtlsCentralReconciler(&MCPServerReconciler{GatewayProxyImage: "example.com/mcp-gateway:test"})
	server := centralServer("team-a", "demo")
	server.Spec.Auth = &mcpv1alpha1.AuthConfig{}

	container, err := r.buildGatewayContainer(server)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := containerEnv(container, "TRUSTED_PROXY_SPIFFE_ID"); got != "spiffe://example.org/ns/traefik/sa/traefik" {
		t.Fatalf("TRUSTED_PROXY_SPIFFE_ID = %q, want the Traefik identity with the setting off", got)
	}
}

func TestCentralPinInvalidTrustDomainIsError(t *testing.T) {
	r := &MCPServerReconciler{CentralGatewayEnabled: true, AdapterTrustDomain: "not a trust domain"}
	if id, err := r.centralGatewaySPIFFEID(); err == nil || id != "" {
		t.Fatalf("id = %q, err = %v; an invalid trust domain must be an error, never an empty pin", id, err)
	}
	if id, err := r.trustedProxySPIFFEID(centralServer("team-a", "demo")); err == nil || id != "" {
		t.Fatalf("chooser: id = %q, err = %v", id, err)
	}
	r.AdapterTrustDomain = ""
	if id, err := r.centralGatewaySPIFFEID(); err != nil || id != "" {
		t.Fatalf("no trust domain means no pin and no error, got %q, %v", id, err)
	}
}

func ingressPolicyProxies(t *testing.T, c client.Client, server *mcpv1alpha1.MCPServer) []string {
	t.Helper()
	policy := &networkingv1.NetworkPolicy{}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: server.Namespace, Name: mtlsNetworkPolicyName(server)}, policy); err != nil {
		t.Fatal(err)
	}
	if len(policy.Spec.Ingress) == 0 || *policy.Spec.Ingress[0].Ports[0].Port != intstr.FromString("gateway") {
		t.Fatalf("first rule must be the gateway listener: %+v", policy.Spec.Ingress)
	}
	var proxies []string
	for _, peer := range policy.Spec.Ingress[0].From {
		proxies = append(proxies, peer.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"]+"/"+peer.PodSelector.MatchLabels["app"])
	}
	return proxies
}

func TestServerIngressPolicyAdmitsOnlyCentralGateway(t *testing.T) {
	ctx := context.Background()
	server := centralServer("team-a", "demo")
	server.Spec.Auth = &mcpv1alpha1.AuthConfig{}
	c := centralClient(t, server, rolledOutDeployment(server))
	r := mtlsCentralReconciler(servingCentralGateway(t, c))
	routeAndIngress(t, r, server)

	if err := r.reconcileMTLSNetworkPolicy(ctx, server); err != nil {
		t.Fatal(err)
	}
	if got := ingressPolicyProxies(t, c, server); !slices.Equal(got, []string{"mcp-platform/mcp-central-gateway"}) {
		t.Fatalf("gateway listener peers = %v, want only the central gateway once the server is routed through it", got)
	}

	// With the setting off and no central route left, only Traefik.
	off := centralServer("team-b", "direct")
	if err := c.Create(ctx, off); err != nil {
		t.Fatal(err)
	}
	r.CentralGatewayEnabled = false
	if err := r.reconcileMTLSNetworkPolicy(ctx, off); err != nil {
		t.Fatal(err)
	}
	if got := ingressPolicyProxies(t, c, off); !slices.Contains(got, "traefik/traefik") || slices.Contains(got, "mcp-platform/mcp-central-gateway") {
		t.Fatalf("peers with the setting off = %v, want Traefik and not the central gateway", got)
	}
}

func TestServerIngressPolicyAdmitsBothPeersDuringSwitch(t *testing.T) {
	ctx := context.Background()
	server := centralServer("team-a", "demo")
	server.Spec.Auth = &mcpv1alpha1.AuthConfig{}
	c := centralClient(t, server)
	r := mtlsCentralReconciler(servingCentralGateway(t, c))
	both := []string{"traefik/traefik", "mcp-platform/mcp-central-gateway"}

	// Switching on: the central route does not exist yet.
	if err := r.reconcileMTLSNetworkPolicy(ctx, server); err != nil {
		t.Fatal(err)
	}
	if got := ingressPolicyProxies(t, c, server); !slices.Equal(got, both) {
		t.Fatalf("peers before the central route exists = %v, want %v", got, both)
	}

	// Switching off: the central route still exists.
	if err := r.applyUnstructured(ctx, r.buildCentralRoute(server)); err != nil {
		t.Fatal(err)
	}
	r.CentralGatewayEnabled = false
	if err := r.reconcileMTLSNetworkPolicy(ctx, server); err != nil {
		t.Fatal(err)
	}
	if got := ingressPolicyProxies(t, c, server); !slices.Equal(got, both) {
		t.Fatalf("peers while the central route remains = %v, want %v", got, both)
	}

	// Flipped, but a direct route object is still there for Traefik.
	r.CentralGatewayEnabled = true
	if err := c.Create(ctx, &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: server.Name, Namespace: server.Namespace}}); err != nil {
		t.Fatal(err)
	}
	if err := r.reconcileMTLSNetworkPolicy(ctx, server); err != nil {
		t.Fatal(err)
	}
	if got := ingressPolicyProxies(t, c, server); !slices.Equal(got, both) {
		t.Fatalf("peers while a direct route remains = %v, want %v", got, both)
	}
}

func getCentralEgressPolicy(t *testing.T, c client.Client, server *mcpv1alpha1.MCPServer) *networkingv1.NetworkPolicy {
	t.Helper()
	policy := &networkingv1.NetworkPolicy{}
	err := c.Get(context.Background(), types.NamespacedName{Namespace: CentralGatewayNamespace, Name: centralEgressPolicyName(server.Namespace, server.Name)}, policy)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func TestCentralEgressPolicyTracksPortTransition(t *testing.T) {
	ctx := context.Background()
	server := centralServer("team-a", "demo")
	server.Spec.Gateway.Port = 8101
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: server.Name, Namespace: server.Namespace},
		Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "http", Port: 80, TargetPort: intstr.FromInt32(8091)}}},
	}
	c := centralClient(t, server, service, traefikDefaultDeny(CentralGatewayNamespace))
	r := centralReconciler(c)

	if err := r.reconcileTraefikEgress(ctx, server); err != nil {
		t.Fatal(err)
	}
	policy := getCentralEgressPolicy(t, c, server)
	if policy == nil {
		t.Fatal("central gateway egress policy not created in the platform namespace")
	}
	if got := egressPolicyPorts(policy); !slices.Equal(got, []int32{8091, 8101}) {
		t.Fatalf("transition egress ports = %v, want retained 8091 and candidate 8101", got)
	}
	if len(policy.Spec.PodSelector.MatchLabels) != 1 || policy.Spec.PodSelector.MatchLabels["app"] != "mcp-central-gateway" {
		t.Fatalf("policy must select the central gateway pods: %+v", policy.Spec.PodSelector)
	}
	if !slices.Equal(policy.Spec.PolicyTypes, []networkingv1.PolicyType{networkingv1.PolicyTypeEgress}) {
		t.Fatalf("policy types = %v, want Egress only", policy.Spec.PolicyTypes)
	}
	peer := policy.Spec.Egress[0].To[0]
	if peer.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "team-a" || peer.PodSelector.MatchLabels[LabelApp] != "demo" {
		t.Fatalf("peer = %+v, want only this server's pods", peer)
	}
	if len(policy.OwnerReferences) != 0 {
		t.Fatalf("cross-namespace owner references are invalid: %v", policy.OwnerReferences)
	}

	service.Spec.Ports[0].TargetPort = intstr.FromInt32(8101)
	if err := c.Update(ctx, service); err != nil {
		t.Fatal(err)
	}
	if err := r.reconcileTraefikEgress(ctx, server); err != nil {
		t.Fatal(err)
	}
	if got := egressPolicyPorts(getCentralEgressPolicy(t, c, server)); !slices.Equal(got, []int32{8101}) {
		t.Fatalf("promoted egress ports = %v, want [8101]", got)
	}
}

func TestCentralEgressSkipsUnrestrictedGateway(t *testing.T) {
	server := centralServer("team-a", "demo")
	c := centralClient(t, server)
	if err := centralReconciler(c).reconcileTraefikEgress(context.Background(), server); err != nil {
		t.Fatal(err)
	}
	if getCentralEgressPolicy(t, c, server) != nil {
		t.Fatal("an egress policy would cut an otherwise unrestricted central gateway off from DNS")
	}
}

func TestCentralEgressSweepRemovesOrphans(t *testing.T) {
	ctx := context.Background()
	live := centralServer("team-a", "live")
	gone := centralServer("team-a", "gone")
	managed := func(namespace string, s *mcpv1alpha1.MCPServer) *networkingv1.NetworkPolicy {
		return &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{
			Name: centralEgressPolicyName(s.Namespace, s.Name), Namespace: namespace,
			Labels: centralEgressLabels(s.Namespace, s.Name),
		}}
	}
	traefikPolicy := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{
		Name: traefikEgressPolicyName(gone.Namespace, gone.Name), Namespace: CentralGatewayNamespace,
		Labels: traefikEgressLabels(gone.Namespace, gone.Name),
	}}
	unmanaged := traefikDefaultDeny(CentralGatewayNamespace)
	c := centralClient(t, live, unmanaged, traefikPolicy,
		managed(CentralGatewayNamespace, live), managed(CentralGatewayNamespace, gone), managed("old-platform", live))
	r := centralReconciler(c)

	if err := r.sweepCentralEgressPolicies(ctx); err != nil {
		t.Fatal(err)
	}
	if getCentralEgressPolicy(t, c, live) == nil {
		t.Fatal("live server's policy must be kept")
	}
	if getCentralEgressPolicy(t, c, gone) != nil {
		t.Fatal("orphan policy of a deleted server must be removed")
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(managed("old-platform", live)), &networkingv1.NetworkPolicy{}); !apierrors.IsNotFound(err) {
		t.Fatalf("a policy outside the platform namespace must be removed, got %v", err)
	}
	for _, kept := range []*networkingv1.NetworkPolicy{unmanaged, traefikPolicy} {
		if err := c.Get(ctx, client.ObjectKeyFromObject(kept), &networkingv1.NetworkPolicy{}); err != nil {
			t.Fatalf("%s is not a central gateway egress policy and must be kept: %v", kept.Name, err)
		}
	}
}

func TestTraefikEgressPolicyDeletedWhenCentral(t *testing.T) {
	ctx := context.Background()
	server := centralServer("team-a", "demo")
	c := centralClient(t, server, traefikDefaultDeny("traefik"), traefikDefaultDeny(CentralGatewayNamespace))
	r := servingCentralGateway(t, c)

	// Before the switch Traefik still routes directly and keeps its rule.
	if err := r.reconcileTraefikEgress(ctx, server); err != nil {
		t.Fatal(err)
	}
	if _, ok := getEgressPolicy(t, c, "traefik", server); !ok {
		t.Fatal("Traefik egress policy must stay until the central route exists")
	}
	if getCentralEgressPolicy(t, c, server) == nil {
		t.Fatal("the central gateway needs its egress rule before the route moves")
	}

	routeAndIngress(t, r, server)
	if err := r.reconcileTraefikEgress(ctx, server); err != nil {
		t.Fatal(err)
	}
	if _, ok := getEgressPolicy(t, c, "traefik", server); ok {
		t.Fatal("Traefik egress policy must be deleted once the server is routed through the central gateway")
	}
	stored := &mcpv1alpha1.MCPServer{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(server), stored); err != nil {
		t.Fatal(err)
	}
	condition := meta.FindStatusCondition(stored.Status.Conditions, TraefikEgressReadyCondition)
	if condition == nil || condition.Status != metav1.ConditionTrue || condition.Reason != "RoutedThroughCentralGateway" {
		t.Fatalf("TraefikEgressReady = %+v, want True/RoutedThroughCentralGateway", condition)
	}

	// Rollback: Traefik gets its rule back before the direct route returns.
	r.CentralGatewayEnabled = false
	if err := r.reconcileTraefikEgress(ctx, server); err != nil {
		t.Fatal(err)
	}
	if _, ok := getEgressPolicy(t, c, "traefik", server); !ok {
		t.Fatal("Traefik egress policy must be restored when the setting is switched off")
	}
	if getCentralEgressPolicy(t, c, server) == nil {
		t.Fatal("the central gateway keeps its rule while its route still exists")
	}
}

func TestCentralEgressPolicyChangeEnqueuesItsServer(t *testing.T) {
	r := centralReconciler(centralClient(t, centralServer("team-a", "demo")))
	managed := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{
		Name: centralEgressPolicyName("team-a", "demo"), Namespace: CentralGatewayNamespace, Labels: centralEgressLabels("team-a", "demo"),
	}}
	requests := r.requestsForTraefikEgressPolicy(context.Background(), managed)
	if len(requests) != 1 || requests[0].Namespace != "team-a" || requests[0].Name != "demo" {
		t.Fatalf("requests = %v, want the owning server so drift is repaired", requests)
	}
	// A policy that isolates the gateway's egress can flip the restricted check.
	if got := r.requestsForTraefikEgressPolicy(context.Background(), traefikDefaultDeny(CentralGatewayNamespace)); len(got) != 1 {
		t.Fatalf("requests for a gateway-isolating policy = %v, want every server", got)
	}
	unrelated := traefikDefaultDeny(CentralGatewayNamespace)
	unrelated.Spec.PodSelector = metav1.LabelSelector{MatchLabels: map[string]string{"app": "mcp-platform-api"}}
	if got := r.requestsForTraefikEgressPolicy(context.Background(), unrelated); len(got) != 0 {
		t.Fatalf("requests for an unrelated platform policy = %v, want none", got)
	}
	if !strings.HasPrefix(managed.Name, "mcp-central-egress-team-a-demo-") {
		t.Fatalf("policy name = %q", managed.Name)
	}
}
