package operator

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
)

// centralScheme registers everything a reconcile with the central gateway
// reads or writes, including the Traefik kinds.
func centralScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := traefikScheme(t)
	for _, add := range []func(*runtime.Scheme) error{appsv1.AddToScheme, discoveryv1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	return scheme
}

func centralClient(t *testing.T, objs ...client.Object) client.WithWatch {
	t.Helper()
	return fake.NewClientBuilder().WithScheme(centralScheme(t)).WithStatusSubresource(&mcpv1alpha1.MCPServer{}).
		WithIndex(&mcpv1alpha1.MCPAccessGrant{}, grantTargetServerIndex, grantTargetServerKeys).WithObjects(objs...).Build()
}

// servingCentralGateway returns a reconciler whose one Ready gateway pod
// always reports the route table currently stored in the ConfigMap.
func servingCentralGateway(t *testing.T, c client.Client) *MCPServerReconciler {
	t.Helper()
	if err := c.Create(context.Background(), centralGatewayPod("gw-a", "10.0.0.1", true)); err != nil {
		t.Fatal(err)
	}
	r := centralReconciler(c)
	r.CentralGatewayProbe = func(ctx context.Context, _ string) (string, error) {
		configMap := &corev1.ConfigMap{}
		if err := c.Get(ctx, centralRouteTableKey.NamespacedName, configMap); err != nil {
			return "", err
		}
		return configMap.Annotations[CentralRoutesRevisionAnnotation], nil
	}
	return r
}

func mtlsCentralReconciler(r *MCPServerReconciler) *MCPServerReconciler {
	r.AdapterCertificatesEnabled, r.AdapterTrustDomain, r.MTLSClusterIssuer = true, "example.org", "mcp-runtime-ca"
	return r
}

// routeAndIngress reconciles the table and then the server's public route, as
// one Reconcile call does.
func routeAndIngress(t *testing.T, r *MCPServerReconciler, server *mcpv1alpha1.MCPServer) {
	t.Helper()
	if err := r.reconcileCentralRouteTable(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := r.reconcileIngress(context.Background(), server); err != nil {
		t.Fatal(err)
	}
}

func centralRouteOf(t *testing.T, c client.Client, server *mcpv1alpha1.MCPServer) *unstructured.Unstructured {
	t.Helper()
	route := &unstructured.Unstructured{}
	route.SetGroupVersionKind(ingressRouteGVK)
	err := c.Get(context.Background(), types.NamespacedName{Namespace: CentralGatewayNamespace, Name: centralRouteName(server.Namespace, server.Name)}, route)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return route
}

func directIngressExists(t *testing.T, c client.Client, server *mcpv1alpha1.MCPServer) bool {
	t.Helper()
	err := c.Get(context.Background(), client.ObjectKeyFromObject(server), &networkingv1.Ingress{})
	if err != nil && !apierrors.IsNotFound(err) {
		t.Fatal(err)
	}
	return err == nil
}

func routeRules(t *testing.T, route *unstructured.Unstructured) []map[string]any {
	t.Helper()
	raw, _, err := unstructured.NestedSlice(route.Object, "spec", "routes")
	if err != nil {
		t.Fatal(err)
	}
	rules := make([]map[string]any, 0, len(raw))
	for _, rule := range raw {
		rules = append(rules, rule.(map[string]any))
	}
	return rules
}

func rolledOutDeployment(server *mcpv1alpha1.MCPServer) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: server.Name, Namespace: server.Namespace},
		Status:     appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1},
	}
}

func TestCentralRouteNameMatchesContract(t *testing.T) {
	// 8 hex of sha256("team-a/demo").
	if got := centralRouteName("team-a", "demo"); !strings.HasPrefix(got, "mcp-route-team-a-demo-") || len(got) != len("mcp-route-team-a-demo-")+8 {
		t.Fatalf("central route name = %q", got)
	}
	if centralRouteName("a-b", "c") == centralRouteName("a", "b-c") {
		t.Fatal("names must stay unique when namespace/name pairs share a dashed concatenation")
	}
	if got := centralEgressPolicyName("team-a", "demo"); !strings.HasPrefix(got, "mcp-central-egress-team-a-demo-") {
		t.Fatalf("central egress policy name = %q", got)
	}
}

func TestCentralRouteKeepsHostPathAndMetadataRoute(t *testing.T) {
	server := centralServer("team-a", "demo")
	server.Spec.IngressHost = "mcp.example.com"
	server.Spec.Auth = &mcpv1alpha1.AuthConfig{}
	server.Spec.IngressAnnotations = map[string]string{"traefik.ingress.kubernetes.io/router.entrypoints": "custom"}
	c := centralClient(t, server)
	r := servingCentralGateway(t, c)
	r.DefaultIngressEntryPoints = "websecure, internal"
	r.DefaultIngressTLS = true

	routeAndIngress(t, r, server)
	route := centralRouteOf(t, c, server)
	if route == nil {
		t.Fatal("central route not created in the platform namespace")
	}
	wantLabels := map[string]string{
		"mcpruntime.org/central-route": "true", "mcpruntime.org/server-name": "demo",
		"mcpruntime.org/server-namespace": "team-a", "mcpruntime.org/server-uid": string(server.UID),
	}
	for key, want := range wantLabels {
		if got := route.GetLabels()[key]; got != want {
			t.Fatalf("label %s = %q, want %q", key, got, want)
		}
	}
	if len(route.GetOwnerReferences()) != 0 {
		t.Fatalf("cross-namespace owner references are invalid: %v", route.GetOwnerReferences())
	}
	rules := routeRules(t, route)
	if len(rules) != 2 {
		t.Fatalf("routes = %d, want the MCP route and the protected-resource metadata route", len(rules))
	}
	if got := rules[0]["match"]; got != "Host(`mcp.example.com`) && PathPrefix(`/demo/mcp`)" {
		t.Fatalf("match = %v", got)
	}
	if got := rules[1]["match"]; got != "Host(`mcp.example.com`) && Path(`/.well-known/oauth-protected-resource/demo/mcp`)" {
		t.Fatalf("metadata match = %v", got)
	}
	for _, rule := range rules {
		services := rule["services"].([]any)
		service := services[0].(map[string]any)
		if len(services) != 1 || service["name"] != "mcp-central-gateway" || service["port"] != int64(8092) {
			t.Fatalf("backend = %v, want the central gateway Service on 8092", services)
		}
		if _, ok := service["serversTransport"]; ok || rule["middlewares"] != nil {
			t.Fatalf("a plain route needs no transport or identity middleware: %v", rule)
		}
	}
	// spec.ingressAnnotations do not apply to central routes.
	if entryPoints, _, _ := unstructured.NestedStringSlice(route.Object, "spec", "entryPoints"); !slices.Equal(entryPoints, []string{"websecure", "internal"}) {
		t.Fatalf("entryPoints = %v, want the operator's ingress entry points", entryPoints)
	}
	if _, found, _ := unstructured.NestedMap(route.Object, "spec", "tls"); !found {
		t.Fatal("the route must terminate TLS when the direct Ingress did")
	}

	plain := centralServer("team-a", "plain")
	plainRoute := centralReconciler(c).buildCentralRoute(plain)
	if entryPoints, _, _ := unstructured.NestedSlice(plainRoute.Object, "spec", "entryPoints"); len(entryPoints) != 1 || entryPoints[0] != "web" {
		t.Fatalf("default entryPoints = %v, want web like the plain Ingress", entryPoints)
	}
	if _, found, _ := unstructured.NestedMap(plainRoute.Object, "spec", "tls"); found {
		t.Fatal("no TLS on the route when the direct Ingress had none")
	}
	if rules := routeRules(t, plainRoute); len(rules) != 1 || rules[0]["match"] != "PathPrefix(`/plain/mcp`)" {
		t.Fatalf("host-less server without OAuth: routes = %v", rules)
	}
}

func TestCentralRouteMTLSKeepsMiddlewareAndEntryPoints(t *testing.T) {
	server := centralServer("team-a", "demo")
	server.Spec.Auth = &mcpv1alpha1.AuthConfig{}
	c := centralClient(t, server, rolledOutDeployment(server))
	r := mtlsCentralReconciler(servingCentralGateway(t, c))

	routeAndIngress(t, r, server)
	route := centralRouteOf(t, c, server)
	if route == nil {
		t.Fatal("central route not created")
	}
	if entryPoints, _, _ := unstructured.NestedStringSlice(route.Object, "spec", "entryPoints"); !slices.Equal(entryPoints, []string{"websecure"}) {
		t.Fatalf("entryPoints = %v, want websecure for client certificates", entryPoints)
	}
	if option, _, _ := unstructured.NestedString(route.Object, "spec", "tls", "options", "name"); option != centralGatewayTLSOption {
		t.Fatalf("tls options = %q, want the central client-certificate TLSOption without a platform default", option)
	}
	for _, rule := range routeRules(t, route) {
		middlewares := rule["middlewares"].([]any)
		if len(middlewares) != 1 || middlewares[0].(map[string]any)["name"] != "mcp-central-spiffe-identity" {
			t.Fatalf("middlewares = %v, want the shared SPIFFE identity middleware", middlewares)
		}
		service := rule["services"].([]any)[0].(map[string]any)
		if service["scheme"] != "https" || service["serversTransport"] != "mcp-central-gateway" || service["name"] != "mcp-central-gateway" {
			t.Fatalf("service = %v, want https through the shared ServersTransport", service)
		}
	}

	middleware := getCR(t, c, middlewareGVK, "mcp-central-spiffe-identity", CentralGatewayNamespace)
	if header, _, _ := unstructured.NestedString(middleware.Object, "spec", "plugin", spiffeIdentityPluginName, "verifiedHeader"); header != verifiedSPIFFEHeader {
		t.Fatalf("middleware verifiedHeader = %q", header)
	}
	if trustDomain, _, _ := unstructured.NestedString(middleware.Object, "spec", "plugin", spiffeIdentityPluginName, "trustDomain"); trustDomain != "example.org" {
		t.Fatalf("middleware trustDomain = %q", trustDomain)
	}
	transport := getCR(t, c, serversTransportGVK, "mcp-central-gateway", CentralGatewayNamespace)
	if name, _, _ := unstructured.NestedString(transport.Object, "spec", "serverName"); name != "mcp-central-gateway.mcp-platform.svc.cluster.local" {
		t.Fatalf("serverName = %q", name)
	}
	if secrets, _, _ := unstructured.NestedStringSlice(transport.Object, "spec", "certificatesSecrets"); !slices.Equal(secrets, []string{"mcp-central-gateway-traefik-client-mtls"}) {
		t.Fatalf("certificatesSecrets = %v", secrets)
	}
	if len(transport.GetOwnerReferences()) != 0 || len(middleware.GetOwnerReferences()) != 0 {
		t.Fatal("shared platform objects carry no owner reference")
	}

	// With a platform-wide default TLSOption every route uses it.
	r.DefaultIngressTLSSecretNamespace = "traefik"
	withDefault := r.buildCentralRoute(server)
	if tls, found, _ := unstructured.NestedMap(withDefault.Object, "spec", "tls"); !found || len(tls) != 0 {
		t.Fatalf("tls = %v (found %v), want an empty tls block", tls, found)
	}
}

func TestCentralRouteNotCreatedBeforeGateway(t *testing.T) {
	server := centralServer("team-a", "demo")
	c := centralClient(t, server, centralGatewayPod("gw-a", "10.0.0.1", true))
	r := centralReconciler(c)
	r.CentralGatewayProbe = probeRevisions(map[string]string{"10.0.0.1": "sha256:previous-table"})

	routeAndIngress(t, r, server)
	if route := centralRouteOf(t, c, server); route != nil {
		t.Fatal("the route must not point at a gateway that does not serve this server yet")
	}
	if !directIngressExists(t, c, server) {
		t.Fatal("the server stays reachable on its direct route while it waits")
	}

	// A route that already serves the server is kept through a table change.
	_, configMap := storedRouteTable(t, c)
	r.CentralGatewayProbe = probeRevisions(map[string]string{"10.0.0.1": configMap.Annotations[CentralRoutesRevisionAnnotation]})
	routeAndIngress(t, r, server)
	if centralRouteOf(t, c, server) == nil {
		t.Fatal("central route expected once the gateway serves the table")
	}
	r.CentralGatewayProbe = func(context.Context, string) (string, error) {
		t.Fatal("an unchanged route needs no gate")
		return "", nil
	}
	other := centralServer("team-b", "other")
	if err := c.Create(context.Background(), other); err != nil {
		t.Fatal(err)
	}
	routeAndIngress(t, r, server)
	if centralRouteOf(t, c, server) == nil || directIngressExists(t, c, server) {
		t.Fatal("another server's table change must not move an established route")
	}
}

func TestDirectIngressRemovedOnlyAfterCentralRouteExists(t *testing.T) {
	ctx := context.Background()
	server := centralServer("team-a", "demo")
	direct := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: server.Name, Namespace: server.Namespace}}
	failApply := true
	c := fake.NewClientBuilder().WithScheme(centralScheme(t)).WithStatusSubresource(&mcpv1alpha1.MCPServer{}).
		WithObjects(server, direct).
		WithInterceptorFuncs(interceptor.Funcs{
			Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
				if failApply {
					return errors.New("apply refused")
				}
				return c.Apply(ctx, obj, opts...)
			},
		}).Build()
	r := servingCentralGateway(t, c)

	if err := r.reconcileCentralRouteTable(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.reconcileIngress(ctx, server); err == nil {
		t.Fatal("expected the failed central route apply to be reported")
	}
	if !directIngressExists(t, c, server) {
		t.Fatal("the direct Ingress was removed although the central route does not exist")
	}

	failApply = false
	routeAndIngress(t, r, server)
	if centralRouteOf(t, c, server) == nil {
		t.Fatal("central route not created")
	}
	if directIngressExists(t, c, server) {
		t.Fatal("the direct Ingress must be removed once the central route exists")
	}
	if ready, err := r.checkIngressReady(ctx, server); err != nil || !ready {
		t.Fatalf("checkIngressReady = %v, %v; want true when the central route exists", ready, err)
	}
}

func TestCentralRouteRemovesAdapterCertificateDirectRoute(t *testing.T) {
	ctx := context.Background()
	server := centralServer("team-a", "demo")
	server.Spec.Auth = &mcpv1alpha1.AuthConfig{}
	directRoute := crFixture(ingressRouteGVK, server.Name, server.Namespace)
	transport := crFixture(serversTransportGVK, mtlsServersTransportName(server), server.Namespace)
	objs := append([]client.Object{server, directRoute, transport}, mtlsBackendSecretObjects(server)...)
	c := centralClient(t, objs...)
	r := mtlsCentralReconciler(servingCentralGateway(t, c))

	// The sidecars have not rolled out with the new pin: nothing moves, and
	// the Traefik client certificate the direct route needs is kept.
	if err := r.reconcileTraefikClientCertificate(ctx, server); err != nil {
		t.Fatal(err)
	}
	routeAndIngress(t, r, server)
	if centralRouteOf(t, c, server) != nil {
		t.Fatal("central route created before the sidecar rollout")
	}
	getCR(t, c, ingressRouteGVK, server.Name, server.Namespace)
	if err := c.Get(ctx, types.NamespacedName{Name: traefikClientCertSecretName(server), Namespace: server.Namespace}, &corev1.Secret{}); err != nil {
		t.Fatalf("Traefik client certificate Secret must stay while the direct route serves: %v", err)
	}

	if err := c.Create(ctx, rolledOutDeployment(server)); err != nil {
		t.Fatal(err)
	}
	routeAndIngress(t, r, server)
	if centralRouteOf(t, c, server) == nil {
		t.Fatal("central route expected after the rollout")
	}
	for _, gone := range []struct {
		kind *unstructured.Unstructured
		name string
	}{{directRoute, server.Name}, {transport, mtlsServersTransportName(server)}} {
		leftover := &unstructured.Unstructured{}
		leftover.SetGroupVersionKind(gone.kind.GroupVersionKind())
		if err := c.Get(ctx, types.NamespacedName{Name: gone.name, Namespace: server.Namespace}, leftover); !apierrors.IsNotFound(err) {
			t.Fatalf("per-server %s must be removed after the switch, got %v", gone.kind.GetKind(), err)
		}
	}
	if err := r.reconcileTraefikClientCertificate(ctx, server); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, types.NamespacedName{Name: traefikClientCertSecretName(server), Namespace: server.Namespace}, &corev1.Secret{}); !apierrors.IsNotFound(err) {
		t.Fatalf("the per-server Traefik client certificate Secret must be removed once the central route serves, got %v", err)
	}
	if ready, err := r.checkIngressReady(ctx, server); err != nil || !ready {
		t.Fatalf("checkIngressReady = %v, %v; want true without the per-server Traefik Secrets", ready, err)
	}
}

func TestSettingOffRestoresDirectIngressThenDeletesCentralRoute(t *testing.T) {
	ctx := context.Background()
	server := centralServer("team-a", "demo")
	failIngress := false
	c := fake.NewClientBuilder().WithScheme(centralScheme(t)).WithStatusSubresource(&mcpv1alpha1.MCPServer{}).
		WithObjects(server).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*networkingv1.Ingress); ok && failIngress {
					return errors.New("ingress create refused")
				}
				return c.Create(ctx, obj, opts...)
			},
		}).Build()
	r := servingCentralGateway(t, c)
	routeAndIngress(t, r, server)
	if centralRouteOf(t, c, server) == nil || directIngressExists(t, c, server) {
		t.Fatal("setup: the server should be on its central route")
	}

	// The direct route cannot be restored: the central route must stay, with
	// its table entry, so the server keeps a working route.
	r.CentralGatewayEnabled = false
	failIngress = true
	if err := r.reconcileCentralRouteTable(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.reconcileIngress(ctx, server); err == nil {
		t.Fatal("expected the failed direct Ingress to be reported")
	}
	if centralRouteOf(t, c, server) == nil {
		t.Fatal("the central route was deleted before the direct Ingress was restored")
	}
	if table, _ := storedRouteTable(t, c); len(table.Routes) != 1 {
		t.Fatalf("routes = %v, want the entry kept while the central route exists", routeNames(table))
	}

	failIngress = false
	ctx, pass := withReconcilePass(ctx)
	if err := r.reconcileCentralRouteTable(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.reconcileIngress(ctx, server); err != nil {
		t.Fatal(err)
	}
	if !directIngressExists(t, c, server) {
		t.Fatal("the direct Ingress must be restored")
	}
	if centralRouteOf(t, c, server) != nil {
		t.Fatal("the central route must be deleted once the direct Ingress is back")
	}
	if table, _ := storedRouteTable(t, c); len(table.Routes) != 0 {
		t.Fatalf("routes = %v, want an empty table with the setting off", routeNames(table))
	}
	if pass.requeueAfter != centralRouteSettleRequeue {
		t.Fatalf("requeueAfter = %s, want %s to drop the central gateway peer afterwards", pass.requeueAfter, centralRouteSettleRequeue)
	}
}

func TestCentralRouteDeletedWithServer(t *testing.T) {
	ctx := context.Background()
	server := centralServer("team-a", "demo")
	other := centralServer("team-a", "other")
	c := centralClient(t, server, other)
	r := servingCentralGateway(t, c)
	egress := func(s *mcpv1alpha1.MCPServer) *networkingv1.NetworkPolicy {
		return &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{
			Name: centralEgressPolicyName(s.Namespace, s.Name), Namespace: CentralGatewayNamespace,
			Labels: centralEgressLabels(s.Namespace, s.Name),
		}}
	}
	for _, s := range []*mcpv1alpha1.MCPServer{server, other} {
		routeAndIngress(t, r, s)
		if err := c.Create(ctx, egress(s)); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Delete(ctx, server); err != nil {
		t.Fatal(err)
	}

	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(server)}); err != nil {
		t.Fatal(err)
	}
	if centralRouteOf(t, c, server) != nil {
		t.Fatal("deleted server's central route must be removed")
	}
	if centralRouteOf(t, c, other) == nil {
		t.Fatal("another server's central route must be kept")
	}
	table, _ := storedRouteTable(t, c)
	if got := strings.Join(routeNames(table), ","); got != "team-a/other" {
		t.Fatalf("routes = %s, want only the remaining server", got)
	}
	policy := &networkingv1.NetworkPolicy{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(egress(server)), policy); !apierrors.IsNotFound(err) {
		t.Fatalf("deleted server's central egress policy must be removed, got %v", err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(egress(other)), policy); err != nil {
		t.Fatalf("another server's central egress policy must be kept: %v", err)
	}
}

func TestRouteConflictLoserHasNoCentralRoute(t *testing.T) {
	ctx := context.Background()
	owner := centralServer("team-a", "foo")
	loser := centralServer("team-b", "foo")
	loser.CreationTimestamp = metav1.NewTime(owner.CreationTimestamp.Add(time.Hour))
	c := centralClient(t, owner, loser)
	r := servingCentralGateway(t, c)
	// The loser served this route before the older claimant moved onto it.
	if err := r.applyUnstructured(ctx, r.buildCentralRoute(loser)); err != nil {
		t.Fatal(err)
	}

	if err := r.checkPublicRouteOwnership(ctx, loser); err == nil {
		t.Fatal("expected a route conflict")
	}
	if centralRouteOf(t, c, loser) != nil {
		t.Fatal("the losing server's central route must be removed")
	}
	if err := r.checkPublicRouteOwnership(ctx, owner); err != nil {
		t.Fatalf("owner refused: %v", err)
	}
	routeAndIngress(t, r, owner)
	if centralRouteOf(t, c, owner) == nil {
		t.Fatal("the owner keeps its central route")
	}
	table, _ := storedRouteTable(t, c)
	if got := strings.Join(routeNames(table), ","); got != "team-a/foo" {
		t.Fatalf("routes = %s, want only the owner", got)
	}
}

func TestSweepCentralRoutesRemovesOrphans(t *testing.T) {
	ctx := context.Background()
	live := centralServer("team-a", "live")
	recreated := centralServer("team-a", "recreated")
	gone := centralServer("team-a", "gone")
	c := centralClient(t, live, recreated)
	r := centralReconciler(c)
	stale := recreated.DeepCopy()
	stale.UID = "uid-of-the-deleted-predecessor"
	misplaced := r.buildCentralRoute(live)
	misplaced.SetNamespace("old-platform")
	for _, route := range []*unstructured.Unstructured{r.buildCentralRoute(live), r.buildCentralRoute(stale), r.buildCentralRoute(gone), misplaced} {
		if err := r.applyUnstructured(ctx, route); err != nil {
			t.Fatal(err)
		}
	}

	if err := r.sweepCentralRoutes(ctx); err != nil {
		t.Fatal(err)
	}
	if centralRouteOf(t, c, live) == nil {
		t.Fatal("live server's central route must be kept")
	}
	if centralRouteOf(t, c, recreated) != nil || centralRouteOf(t, c, gone) != nil {
		t.Fatal("routes of a deleted or recreated server must be removed")
	}
	leftover := &unstructured.Unstructured{}
	leftover.SetGroupVersionKind(ingressRouteGVK)
	if err := c.Get(ctx, types.NamespacedName{Namespace: "old-platform", Name: misplaced.GetName()}, leftover); !apierrors.IsNotFound(err) {
		t.Fatalf("a central route outside the platform namespace must be removed, got %v", err)
	}
}

func TestReconcileRoutesServerThroughCentralGateway(t *testing.T) {
	ctx := context.Background()
	server := centralServer("team-a", "demo")
	c := centralClient(t, server, traefikDefaultDeny(CentralGatewayNamespace))
	r := servingCentralGateway(t, c)
	key := client.ObjectKeyFromObject(server)

	result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
	if err != nil {
		t.Fatal(err)
	}
	if centralRouteOf(t, c, server) == nil || directIngressExists(t, c, server) {
		t.Fatal("one reconcile should put a new server on its central route only")
	}
	if result.RequeueAfter != centralRouteSettleRequeue {
		t.Fatalf("RequeueAfter = %s, want %s after the route was created", result.RequeueAfter, centralRouteSettleRequeue)
	}
	policy := &networkingv1.NetworkPolicy{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: CentralGatewayNamespace, Name: centralEgressPolicyName(server.Namespace, server.Name)}, policy); err != nil {
		t.Fatalf("central gateway egress policy: %v", err)
	}

	// With the setting off the same server returns to today's objects.
	r.CentralGatewayEnabled = false
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if centralRouteOf(t, c, server) != nil || !directIngressExists(t, c, server) {
		t.Fatal("switching the setting off must restore the direct Ingress and remove the central route")
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(policy), policy); !apierrors.IsNotFound(err) {
		t.Fatalf("central gateway egress policy must be removed after the rollback, got %v", err)
	}
}
