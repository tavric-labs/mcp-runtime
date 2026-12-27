package operator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
)

// centralServer is a gateway-enabled, Traefik-routed server: the only kind the
// central gateway carries.
func centralServer(namespace, name string) *mcpv1alpha1.MCPServer {
	return &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace, Name: name, UID: types.UID("uid-" + namespace + "-" + name),
			CreationTimestamp: metav1.NewTime(time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)),
		},
		Spec: mcpv1alpha1.MCPServerSpec{
			Image: "example.com/" + name, Port: 8088, ServicePort: 80, PublicPathPrefix: name,
			Gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(true), Port: 8091, Image: "example.com/gw:latest"},
		},
	}
}

func centralReconciler(c client.Client) *MCPServerReconciler {
	return &MCPServerReconciler{Client: c, Scheme: c.Scheme(), GatewayProxyImage: "example.com/mcp-gateway:test", CentralGatewayEnabled: true}
}

func storedRouteTable(t *testing.T, c client.Client) (centralRouteTable, *corev1.ConfigMap) {
	t.Helper()
	configMap := &corev1.ConfigMap{}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: CentralGatewayNamespace, Name: CentralRouteTableConfigMap}, configMap); err != nil {
		t.Fatalf("route table ConfigMap: %v", err)
	}
	var table centralRouteTable
	if err := json.Unmarshal([]byte(configMap.Data[CentralRouteTableKey]), &table); err != nil {
		t.Fatalf("route table is not valid JSON: %v", err)
	}
	return table, configMap
}

func routeNames(table centralRouteTable) []string {
	names := make([]string, 0, len(table.Routes))
	for _, route := range table.Routes {
		names = append(names, route.Namespace+"/"+route.Name)
	}
	return names
}

func TestCentralRouteEntryTenantFallsBackToNamespace(t *testing.T) {
	r := &MCPServerReconciler{CentralGatewayEnabled: true}
	server := centralServer("team-a", "demo")

	entry, ok := r.centralRouteEntry(server)
	if !ok {
		t.Fatal("a gateway-enabled Traefik server must have a route entry")
	}
	if entry.Tenant != "team-a" {
		t.Fatalf("tenant = %q, want the server namespace when spec.teamID is empty", entry.Tenant)
	}
	if entry.UID != string(server.UID) || entry.Namespace != "team-a" || entry.Name != "demo" {
		t.Fatalf("entry identity = %+v", entry)
	}
	if entry.PathPrefix != "/demo/mcp" || entry.Host != "" {
		t.Fatalf("entry route = host %q path %q", entry.Host, entry.PathPrefix)
	}
	if entry.Target != "http://demo.team-a.svc.cluster.local:80" || entry.TLSServerName != "" {
		t.Fatalf("plain target = %q serverName %q", entry.Target, entry.TLSServerName)
	}

	server.Spec.TeamID = "team-id-42"
	server.Spec.IngressHost = "MCP.Example.com"
	entry, _ = r.centralRouteEntry(server)
	if entry.Tenant != "team-id-42" {
		t.Fatalf("tenant = %q, want spec.teamID", entry.Tenant)
	}
	if entry.Host != "mcp.example.com" {
		t.Fatalf("host = %q, want the lower-cased ingress host", entry.Host)
	}
}

func TestCentralRouteEntryMTLSTargetAndServerName(t *testing.T) {
	r := &MCPServerReconciler{CentralGatewayEnabled: true, AdapterCertificatesEnabled: true, AdapterTrustDomain: "example.org", MTLSClusterIssuer: "mcp-runtime-ca"}
	server := centralServer("team-a", "demo")
	server.Spec.Auth = &mcpv1alpha1.AuthConfig{}
	server.Spec.ServicePort = 8443

	entry, ok := r.centralRouteEntry(server)
	if !ok {
		t.Fatal("expected a route entry")
	}
	if entry.Target != "https://demo.team-a.svc.cluster.local:8443" {
		t.Fatalf("target = %q, want the https Service URL on spec.servicePort", entry.Target)
	}
	if entry.TLSServerName != "demo.team-a.svc.cluster.local" {
		t.Fatalf("tlsServerName = %q, want the gateway certificate DNS name", entry.TLSServerName)
	}
}

func TestCentralRouteEntryRejectsPathsTheGatewayRefuses(t *testing.T) {
	r := &MCPServerReconciler{CentralGatewayEnabled: true}
	for _, ingressPath := range []string{"", "/", "/health", "/ready/mcp", "/.well-known/thing"} {
		server := centralServer("team-a", "demo")
		server.Spec.PublicPathPrefix = ""
		server.Spec.IngressPath = ingressPath
		// One invalid entry rejects the whole table in the gateway, so such a
		// server must stay on its direct route.
		if _, ok := r.centralRouteEntry(server); ok {
			t.Fatalf("path %q must not produce a route entry", ingressPath)
		}
	}
}

func TestRouteTableDropsDeletedDisabledAndNonTraefikServers(t *testing.T) {
	ctx := context.Background()
	kept := centralServer("team-a", "kept")
	other := centralServer("team-b", "other")
	noSidecar := centralServer("team-a", "no-sidecar")
	noSidecar.Spec.Gateway = &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(false)}
	nginx := centralServer("team-a", "nginx")
	nginx.Spec.IngressClass = "nginx"
	terminating := centralServer("team-a", "terminating")
	now := metav1.Now()
	terminating.DeletionTimestamp = &now
	terminating.Finalizers = []string{"test/keep"}
	c := fake.NewClientBuilder().WithScheme(centralScheme(t)).WithObjects(kept, other, noSidecar, nginx, terminating).Build()
	r := centralReconciler(c)

	if err := r.reconcileCentralRouteTable(ctx); err != nil {
		t.Fatal(err)
	}
	table, configMap := storedRouteTable(t, c)
	if got := strings.Join(routeNames(table), ","); got != "team-a/kept,team-b/other" {
		t.Fatalf("routes = %s, want only gateway-enabled Traefik servers that are not being deleted", got)
	}
	if table.Version != 1 {
		t.Fatalf("version = %d, want 1", table.Version)
	}
	wantRevision := CentralRouteTableRevision([]byte(configMap.Data[CentralRouteTableKey]))
	if got := configMap.Annotations[CentralRoutesRevisionAnnotation]; got != wantRevision || !strings.HasPrefix(got, "sha256:") {
		t.Fatalf("revision annotation = %q, want %q", got, wantRevision)
	}

	// A deleted server leaves the table on the next rebuild.
	if err := c.Delete(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := r.reconcileCentralRouteTable(ctx); err != nil {
		t.Fatal(err)
	}
	table, _ = storedRouteTable(t, c)
	if got := strings.Join(routeNames(table), ","); got != "team-a/kept" {
		t.Fatalf("routes after delete = %s, want team-a/kept", got)
	}
}

func TestRouteTableStableBytesForSameInput(t *testing.T) {
	r := &MCPServerReconciler{CentralGatewayEnabled: true}
	a, b, c := *centralServer("team-b", "b"), *centralServer("team-a", "z"), *centralServer("team-a", "a")

	first := RenderCentralRouteTable(r.centralRouteEntries([]mcpv1alpha1.MCPServer{a, b, c}, nil))
	second := RenderCentralRouteTable(r.centralRouteEntries([]mcpv1alpha1.MCPServer{c, a, b}, nil))
	if string(first) != string(second) {
		t.Fatalf("list order changed the rendered bytes:\n%s\n%s", first, second)
	}
	var table centralRouteTable
	if err := json.Unmarshal(first, &table); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(routeNames(table), ","); got != "team-a/a,team-a/z,team-b/b" {
		t.Fatalf("routes = %s, want namespace/name order", got)
	}
	if CentralRouteTableRevision(first) != CentralRouteTableRevision(second) {
		t.Fatal("same input must give the same revision")
	}
	// Setup seeds exactly these bytes; an empty rebuild must not change them.
	if got := string(RenderCentralRouteTable(nil)); got != `{"version":1,"routes":[]}` {
		t.Fatalf("empty table = %s", got)
	}
}

func TestRouteTableEmptyWhenSettingOff(t *testing.T) {
	ctx := context.Background()
	server := centralServer("team-a", "demo")
	c := fake.NewClientBuilder().WithScheme(centralScheme(t)).WithObjects(server).Build()
	r := centralReconciler(c)
	if err := r.reconcileCentralRouteTable(ctx); err != nil {
		t.Fatal(err)
	}
	if table, _ := storedRouteTable(t, c); len(table.Routes) != 1 {
		t.Fatalf("routes = %v, want the server while the setting is on", routeNames(table))
	}

	r.CentralGatewayEnabled = false
	if err := r.reconcileCentralRouteTable(ctx); err != nil {
		t.Fatal(err)
	}
	table, configMap := storedRouteTable(t, c)
	if len(table.Routes) != 0 || configMap.Data[CentralRouteTableKey] != `{"version":1,"routes":[]}` {
		t.Fatalf("table with the setting off = %s, want empty", configMap.Data[CentralRouteTableKey])
	}
	if got := configMap.Annotations[CentralRoutesRevisionAnnotation]; got != CentralRouteTableRevision([]byte(`{"version":1,"routes":[]}`)) {
		t.Fatalf("revision annotation = %q, want the empty table's", got)
	}
}

func TestRouteTableNotCreatedWhenSettingOff(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithScheme(centralScheme(t)).WithObjects(centralServer("team-a", "demo")).Build()
	r := centralReconciler(c)
	r.CentralGatewayEnabled = false

	if err := r.reconcileCentralRouteTable(ctx); err != nil {
		t.Fatal(err)
	}
	err := c.Get(ctx, types.NamespacedName{Namespace: CentralGatewayNamespace, Name: CentralRouteTableConfigMap}, &corev1.ConfigMap{})
	if !apierrors.IsNotFound(err) {
		t.Fatalf("an install without the central gateway must not get a route table, got %v", err)
	}
}

func TestRouteTableKeepsEntryWhileCentralRouteRemainsAfterSwitchOff(t *testing.T) {
	ctx := context.Background()
	served := centralServer("team-a", "served")
	retired := centralServer("team-a", "retired")
	c := fake.NewClientBuilder().WithScheme(centralScheme(t)).WithObjects(served, retired).Build()
	r := centralReconciler(c)
	if err := r.reconcileCentralRouteTable(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.applyUnstructured(ctx, r.buildCentralRoute(served)); err != nil {
		t.Fatal(err)
	}

	// Traefik still sends "served" to the central gateway until its direct
	// route is restored, so dropping the entry early would answer 404.
	r.CentralGatewayEnabled = false
	if err := r.reconcileCentralRouteTable(ctx); err != nil {
		t.Fatal(err)
	}
	table, _ := storedRouteTable(t, c)
	if got := strings.Join(routeNames(table), ","); got != "team-a/served" {
		t.Fatalf("routes = %s, want only the server whose central route still exists", got)
	}
}

func TestRouteTableExcludesRouteConflictLoser(t *testing.T) {
	ctx := context.Background()
	owner := centralServer("team-a", "foo")
	loser := centralServer("team-b", "foo")
	loser.CreationTimestamp = metav1.NewTime(owner.CreationTimestamp.Add(time.Hour))
	c := fake.NewClientBuilder().WithScheme(centralScheme(t)).WithObjects(owner, loser).Build()
	r := centralReconciler(c)

	if err := r.reconcileCentralRouteTable(ctx); err != nil {
		t.Fatal(err)
	}
	table, _ := storedRouteTable(t, c)
	if got := strings.Join(routeNames(table), ","); got != "team-a/foo" {
		t.Fatalf("routes = %s, want only the oldest claimant of /foo/mcp", got)
	}
}

func TestRouteTableRepairedWhenOverwritten(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithScheme(centralScheme(t)).WithObjects(centralServer("team-a", "demo")).Build()
	r := centralReconciler(c)
	if err := r.reconcileCentralRouteTable(ctx); err != nil {
		t.Fatal(err)
	}
	_, configMap := storedRouteTable(t, c)
	want := configMap.Data[CentralRouteTableKey]
	wantRevision := configMap.Annotations[CentralRoutesRevisionAnnotation]

	configMap.Data[CentralRouteTableKey] = `{"version":1,"routes":[]}`
	delete(configMap.Annotations, CentralRoutesRevisionAnnotation)
	if err := c.Update(ctx, configMap); err != nil {
		t.Fatal(err)
	}
	if _, err := (centralRouteTableReconciler{r}).Reconcile(ctx, centralRouteTableKey); err != nil {
		t.Fatal(err)
	}
	_, configMap = storedRouteTable(t, c)
	if configMap.Data[CentralRouteTableKey] != want || configMap.Annotations[CentralRoutesRevisionAnnotation] != wantRevision {
		t.Fatalf("overwritten table was not repaired: %s (%s)", configMap.Data[CentralRouteTableKey], configMap.Annotations[CentralRoutesRevisionAnnotation])
	}
}
