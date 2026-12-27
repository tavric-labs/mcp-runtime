package operator

import (
	"context"
	"strings"
	"testing"
	"time"

	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
)

func routedServer(namespace, name, prefix, host string, created time.Time) mcpv1alpha1.MCPServer {
	return mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, CreationTimestamp: metav1.NewTime(created)},
		Spec:       mcpv1alpha1.MCPServerSpec{Image: "example.com/" + name, PublicPathPrefix: prefix, IngressHost: host},
	}
}

func TestPublicRouteOwner(t *testing.T) {
	t0 := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	owner := routedServer("team-a", "foo", "foo", "", t0)
	sameNameOtherTeam := routedServer("team-b", "foo", "foo", "", t0.Add(time.Hour))
	borrowedPrefix := routedServer("team-c", "bar", "foo", "", t0.Add(2*time.Hour))
	otherHost := routedServer("team-d", "foo", "foo", "a.example.com", t0.Add(time.Hour))
	otherHost2 := routedServer("team-e", "foo", "foo", "b.example.com", t0.Add(2*time.Hour))
	distinct := routedServer("team-f", "baz", "baz", "", t0.Add(time.Hour))
	all := []mcpv1alpha1.MCPServer{owner, sameNameOtherTeam, borrowedPrefix, distinct}

	if got := publicRouteOwner(&owner, all); got != nil {
		t.Fatalf("oldest claimant should own the route, got owner %s/%s", got.Namespace, got.Name)
	}
	for _, loser := range []mcpv1alpha1.MCPServer{sameNameOtherTeam, borrowedPrefix} {
		if got := publicRouteOwner(&loser, all); got == nil || got.Namespace != "team-a" {
			t.Fatalf("%s/%s should lose the route to team-a/foo, got %v", loser.Namespace, loser.Name, got)
		}
	}
	if got := publicRouteOwner(&distinct, all); got != nil {
		t.Fatalf("a distinct path must not conflict, got %s/%s", got.Namespace, got.Name)
	}
	// Different explicit hosts do not overlap; a host-less route overlaps both.
	hosts := []mcpv1alpha1.MCPServer{otherHost, otherHost2}
	if got := publicRouteOwner(&otherHost2, hosts); got != nil {
		t.Fatalf("routes on different hosts must not conflict, got %s/%s", got.Namespace, got.Name)
	}
	if got := publicRouteOwner(&otherHost, append(hosts, owner)); got == nil || got.Namespace != "team-a" {
		t.Fatalf("a host-less route matches every host and should win, got %v", got)
	}
}

func TestCheckPublicRouteOwnershipRefusesLaterClaimant(t *testing.T) {
	scheme := bundledOAuthScheme(t)
	if err := networkingv1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	t0 := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	owner := routedServer("team-a", "foo", "foo", "", t0)
	loser := routedServer("team-b", "foo", "foo", "", t0.Add(time.Hour))
	staleIngress := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "foo", Namespace: "team-b"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&owner, &loser, staleIngress).Build()
	r := MCPServerReconciler{
		GatewayProxyImage: "example.com/mcp-gateway:test", Client: c, Scheme: scheme}

	if err := r.checkPublicRouteOwnership(context.Background(), &owner); err != nil {
		t.Fatalf("owner refused: %v", err)
	}
	err := r.checkPublicRouteOwnership(context.Background(), &loser)
	if err == nil || !strings.Contains(err.Error(), "team-a/foo") {
		t.Fatalf("err = %v, want a conflict naming the owner", err)
	}
	var ingress networkingv1.Ingress
	if err := c.Get(context.Background(), types.NamespacedName{Name: "foo", Namespace: "team-b"}, &ingress); !apierrors.IsNotFound(err) {
		t.Fatalf("the losing server's Ingress should be removed, got %v", err)
	}
}

// A server on the adapter-certificate path is routed by a Traefik IngressRoute
// (with its Middleware and ServersTransport) instead of a plain Ingress. Losing
// a route conflict must remove those too, or the refused server keeps serving.
func TestCheckPublicRouteOwnershipRemovesLosersAdapterCertificateRoute(t *testing.T) {
	scheme := traefikScheme(t)
	t0 := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	owner := routedServer("team-a", "foo", "foo", "", t0)
	loser := routedServer("team-b", "foo", "foo", "", t0.Add(time.Hour))
	type target struct {
		gvk  schema.GroupVersionKind
		name string
		ns   string
	}
	routeObjects := func(server *mcpv1alpha1.MCPServer) []target {
		return []target{
			{ingressRouteGVK, server.Name, server.Namespace},
			{middlewareGVK, mtlsMiddlewareName(server), server.Namespace},
			{serversTransportGVK, mtlsServersTransportName(server), server.Namespace},
		}
	}
	objs := []client.Object{&owner, &loser}
	for _, tg := range append(routeObjects(&owner), routeObjects(&loser)...) {
		objs = append(objs, crFixture(tg.gvk, tg.name, tg.ns))
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
	r := MCPServerReconciler{
		GatewayProxyImage: "example.com/mcp-gateway:test", Client: c, Scheme: scheme, AdapterCertificatesEnabled: true, AdapterTrustDomain: "example.org", MTLSClusterIssuer: "mcp-runtime-ca"}

	if err := r.checkPublicRouteOwnership(context.Background(), &owner); err != nil {
		t.Fatalf("owner refused: %v", err)
	}
	err := r.checkPublicRouteOwnership(context.Background(), &loser)
	if err == nil || !strings.Contains(err.Error(), "team-a/foo") {
		t.Fatalf("err = %v, want a conflict naming the owner", err)
	}
	for _, tg := range routeObjects(&loser) {
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(tg.gvk)
		if err := c.Get(context.Background(), types.NamespacedName{Name: tg.name, Namespace: tg.ns}, obj); !apierrors.IsNotFound(err) {
			t.Errorf("the losing server's %s %s/%s should be removed, got %v", tg.gvk.Kind, tg.ns, tg.name, err)
		}
	}
	for _, tg := range routeObjects(&owner) {
		getCR(t, c, tg.gvk, tg.name, tg.ns)
	}
}

// Clusters without Traefik CRDs must still report the conflict, not a cleanup
// error.
func TestCheckPublicRouteOwnershipToleratesMissingTraefikCRDs(t *testing.T) {
	scheme := bundledOAuthScheme(t)
	if err := networkingv1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	t0 := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	owner := routedServer("team-a", "foo", "foo", "", t0)
	loser := routedServer("team-b", "foo", "foo", "", t0.Add(time.Hour))
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&owner, &loser).Build()
	r := MCPServerReconciler{
		GatewayProxyImage: "example.com/mcp-gateway:test", Client: c, Scheme: scheme}

	err := r.checkPublicRouteOwnership(context.Background(), &loser)
	if err == nil || !strings.Contains(err.Error(), "already served by MCPServer team-a/foo") {
		t.Fatalf("err = %v, want the route conflict naming the owner", err)
	}
}

func TestReconcileBundledOAuthResourcesSkipsRouteConflicts(t *testing.T) {
	scheme := bundledOAuthScheme(t)
	t0 := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	owner := oauthMCPServer("foo", "")
	owner.CreationTimestamp = metav1.NewTime(t0)
	owner.Namespace = "team-a"
	loser := oauthMCPServer("foo", "")
	loser.CreationTimestamp = metav1.NewTime(t0.Add(time.Hour))
	loser.Namespace = "team-b"
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(bundledAuthDeployment(), owner, loser).Build()
	r := MCPServerReconciler{
		GatewayProxyImage: "example.com/mcp-gateway:test", Client: c, Scheme: scheme, OAuthIssuerURL: testBundledIssuer, DefaultIngressHost: "mcp.example.com", DefaultIngressTLS: true}

	if err := r.reconcileBundledOAuthResources(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if got := bundledAuthEnv(t, c)["MCP_AUTH_RESOURCES"]; got != "https://mcp.example.com/foo/mcp" {
		t.Fatalf("MCP_AUTH_RESOURCES = %q, want only the route owner's audience", got)
	}
}

// TestPublicRouteOwnerTiebreak pins which of two servers claiming the same
// public route keeps it. The result must not depend on list order, so the same
// server wins every reconcile and tokens never cross namespaces.
func TestPublicRouteOwnerTiebreak(t *testing.T) {
	t0 := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		a, b   mcpv1alpha1.MCPServer
		winner string // namespace/name expected to keep the route
	}{
		{
			name:   "equal timestamp lower namespace wins",
			a:      routedServer("team-b", "foo", "foo", "", t0),
			b:      routedServer("team-a", "zzz", "foo", "", t0),
			winner: "team-a/zzz",
		},
		{
			name:   "equal timestamp and namespace lower name wins",
			a:      routedServer("team-a", "bbb", "foo", "", t0),
			b:      routedServer("team-a", "aaa", "foo", "", t0),
			winner: "team-a/aaa",
		},
		{
			name:   "older timestamp wins despite later namespace and name",
			a:      routedServer("team-z", "zzz", "foo", "", t0),
			b:      routedServer("team-a", "aaa", "foo", "", t0.Add(time.Second)),
			winner: "team-z/zzz",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			orderings := [][]mcpv1alpha1.MCPServer{{tc.a, tc.b}, {tc.b, tc.a}}
			for i, all := range orderings {
				for _, server := range []mcpv1alpha1.MCPServer{tc.a, tc.b} {
					key := server.Namespace + "/" + server.Name
					got := publicRouteOwner(&server, all)
					if key == tc.winner {
						if got != nil {
							t.Fatalf("ordering %d: %s should own the route, got owner %s/%s", i, key, got.Namespace, got.Name)
						}
						continue
					}
					if got == nil || got.Namespace+"/"+got.Name != tc.winner {
						t.Fatalf("ordering %d: %s should lose the route to %s, got %v", i, key, tc.winner, got)
					}
				}
			}
		})
	}
}
