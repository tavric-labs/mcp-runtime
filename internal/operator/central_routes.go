package operator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/pkg/topology"
)

// Central MCP gateway (issue #1006, docs/internals/central-gateway-design.md).
//
// With MCP_CENTRAL_GATEWAY on, every Traefik-routed server that has the gateway
// sidecar is reached through one shared Deployment: Traefik -> central gateway
// -> sidecar. The central gateway has no Kubernetes API access, so the operator
// renders its route table into a ConfigMap. Servers on another ingress class or
// without the sidecar keep their direct route and get no table entry.
const (
	// CentralGatewayName names the central gateway Deployment, Service,
	// ServiceAccount and the value of its pods' "app" label.
	CentralGatewayName = "mcp-central-gateway"
	// CentralGatewayNamespace is the platform namespace the central gateway,
	// its route table and the central routes live in.
	CentralGatewayNamespace = topology.PlatformNamespace
	// CentralGatewayHTTPPort is the data port Traefik routes to.
	CentralGatewayHTTPPort = 8092
	// CentralGatewayStatusPort serves metrics and GET /routes/status.
	CentralGatewayStatusPort = 9104

	// CentralRouteTableConfigMap holds the rendered route table.
	CentralRouteTableConfigMap = "mcp-central-gateway-routes"
	// CentralRouteTableKey is the ConfigMap key of the route table document.
	CentralRouteTableKey = "routes.json"
	// CentralRoutesRevisionAnnotation carries "sha256:<hex>" of the exact
	// routes.json bytes on the ConfigMap, and on gateway pods once the
	// operator has asked the kubelet to resync that revision.
	CentralRoutesRevisionAnnotation = "mcpruntime.org/routes-revision"

	centralRouteTableVersion = 1
)

// CentralRouteEntry is one server of the route table. The JSON form is the
// contract with services/mcp-central-gateway, which rejects unknown fields.
type CentralRouteEntry struct {
	Namespace     string `json:"namespace"`
	Name          string `json:"name"`
	UID           string `json:"uid"`
	Tenant        string `json:"tenant"`
	Host          string `json:"host,omitempty"`
	PathPrefix    string `json:"pathPrefix"`
	Target        string `json:"target"`
	TLSServerName string `json:"tlsServerName,omitempty"`
}

type centralRouteTable struct {
	Version int                 `json:"version"`
	Routes  []CentralRouteEntry `json:"routes"`
}

// centralGatewayReservedPaths are served by the central gateway itself.
var centralGatewayReservedPaths = []string{"/health", "/ready", "/.well-known"}

// centralRouteUnavailable explains why a server keeps its direct route, or
// returns "" when the central gateway can carry it. The path and host rules
// mirror the gateway's own validation: one entry it refuses makes it reject
// the whole table, so such a server must never be rendered.
func centralRouteUnavailable(server *mcpv1alpha1.MCPServer) string {
	if !gatewayEnabled(server) {
		return "the server has no gateway sidecar"
	}
	if !routesThroughTraefik(server) {
		return fmt.Sprintf("ingress class %q does not route through Traefik", server.Spec.IngressClass)
	}
	if server.UID == "" {
		return "the server has no UID yet"
	}
	prefix := publicRouteOf(server).path
	if prefix == "" || prefix == "/" {
		return "the server has no public path below the root"
	}
	for _, reserved := range centralGatewayReservedPaths {
		if prefix == reserved || strings.HasPrefix(prefix, reserved+"/") {
			return fmt.Sprintf("public path %q is reserved by the central gateway", prefix)
		}
	}
	if host := effectiveIngressHost(server); strings.ContainsAny(host, "/:@?# \t") || strings.HasSuffix(host, ".") {
		return fmt.Sprintf("ingress host %q is not a bare host name", host)
	}
	return ""
}

// centralRouteEntry renders the route table entry of a defaulted server. The
// target is the server's existing Service, which selects the sidecar port, so
// the central gateway never reaches the application container.
func (r *MCPServerReconciler) centralRouteEntry(server *mcpv1alpha1.MCPServer) (CentralRouteEntry, bool) {
	if centralRouteUnavailable(server) != "" {
		return CentralRouteEntry{}, false
	}
	tenant := strings.TrimSpace(server.Spec.TeamID)
	if tenant == "" {
		tenant = server.Namespace
	}
	entry := CentralRouteEntry{
		Namespace:  server.Namespace,
		Name:       server.Name,
		UID:        string(server.UID),
		Tenant:     tenant,
		Host:       strings.ToLower(effectiveIngressHost(server)),
		PathPrefix: publicRouteOf(server).path,
		Target:     fmt.Sprintf("http://%s:%d", gatewayServerName(server), server.Spec.ServicePort),
	}
	if r.usesAdapterCertificates(server) {
		entry.Target = fmt.Sprintf("https://%s:%d", gatewayServerName(server), server.Spec.ServicePort)
		entry.TLSServerName = gatewayServerName(server)
	}
	return entry, true
}

// wantsCentralRoute reports whether the server's public route should point at
// the central gateway.
func (r *MCPServerReconciler) wantsCentralRoute(server *mcpv1alpha1.MCPServer) bool {
	return r.CentralGatewayEnabled && centralRouteUnavailable(server) == ""
}

// centralRouteEntries selects the servers of the table from defaulted
// MCPServers. A server that lost a public route conflict is left out, as is
// one being deleted. With the setting off only servers named in retained
// (UIDs whose central route still exists) stay, so a rollback never empties
// the table under a route Traefik still sends to the central gateway.
func (r *MCPServerReconciler) centralRouteEntries(servers []mcpv1alpha1.MCPServer, retained map[string]bool) []CentralRouteEntry {
	byPath := map[string][]mcpv1alpha1.MCPServer{}
	for i := range servers {
		routePath := publicRouteOf(&servers[i]).path
		byPath[routePath] = append(byPath[routePath], servers[i])
	}
	entries := []CentralRouteEntry{}
	for i := range servers {
		server := &servers[i]
		if !server.DeletionTimestamp.IsZero() {
			continue
		}
		if !r.CentralGatewayEnabled && !retained[string(server.UID)] {
			continue
		}
		entry, ok := r.centralRouteEntry(server)
		if !ok || publicRouteOwner(server, byPath[entry.PathPrefix]) != nil {
			continue
		}
		entries = append(entries, entry)
	}
	return entries
}

// RenderCentralRouteTable serializes the table. Entries are ordered by
// namespace and name, so the same servers always give the same bytes and the
// same revision.
func RenderCentralRouteTable(entries []CentralRouteEntry) []byte {
	routes := append([]CentralRouteEntry{}, entries...)
	sort.Slice(routes, func(i, j int) bool {
		if routes[i].Namespace != routes[j].Namespace {
			return routes[i].Namespace < routes[j].Namespace
		}
		return routes[i].Name < routes[j].Name
	})
	data, err := json.Marshal(centralRouteTable{Version: centralRouteTableVersion, Routes: routes})
	if err != nil {
		// Only strings and an int are marshalled; this cannot fail.
		panic(err)
	}
	return data
}

// CentralRouteTableRevision is the revision the central gateway reports for
// the same bytes on GET /routes/status.
func CentralRouteTableRevision(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// reconcileCentralRouteTable rebuilds the whole table from a List of
// MCPServers, so a deleted or no longer eligible server drops out without any
// per-server bookkeeping. With the setting off the table is emptied but never
// created: an install without the central gateway has no such ConfigMap.
func (r *MCPServerReconciler) reconcileCentralRouteTable(ctx context.Context) error {
	key := types.NamespacedName{Namespace: CentralGatewayNamespace, Name: CentralRouteTableConfigMap}
	configMap := &corev1.ConfigMap{}
	err := r.Get(ctx, key, configMap)
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	found := err == nil
	emptyTable := RenderCentralRouteTable(nil)
	if !r.CentralGatewayEnabled {
		if !found || centralRouteTableCurrent(configMap, emptyTable) {
			return nil
		}
	}

	data, err := r.renderCentralRouteTable(ctx)
	if err != nil {
		return err
	}
	revision := CentralRouteTableRevision(data)
	reconcilePassFrom(ctx).setRoutesRevision(revision)
	if found && centralRouteTableCurrent(configMap, data) {
		return nil
	}
	written, err := r.writeCentralRouteTable(ctx, key, data, revision)
	if err != nil {
		return fmt.Errorf("write central gateway route table: %w", err)
	}
	if written {
		// The kubelet projects the new table only when it next syncs the pods.
		r.nudgeCentralGatewayPods(ctx, revision)
	}
	return nil
}

// writeCentralRouteTable stores the table and reports whether it changed
// anything. Every server reconcile may write the one shared ConfigMap, and the
// cached copy can trail the previous write, so the write starts from an
// uncached read and retries on a conflict instead of failing the reconcile.
func (r *MCPServerReconciler) writeCentralRouteTable(ctx context.Context, key types.NamespacedName, data []byte, revision string) (bool, error) {
	reader := r.APIReader
	if reader == nil {
		reader = r.Client
	}
	written := false
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		configMap := &corev1.ConfigMap{}
		err := reader.Get(ctx, key, configMap)
		if apierrors.IsNotFound(err) {
			configMap = &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name: key.Name, Namespace: key.Namespace,
					Labels:      map[string]string{LabelManagedBy: LabelManagedByValue, LabelApp: CentralGatewayName},
					Annotations: map[string]string{CentralRoutesRevisionAnnotation: revision},
				},
				Data: map[string]string{CentralRouteTableKey: string(data)},
			}
			if err := r.Create(ctx, configMap); err != nil {
				if apierrors.IsAlreadyExists(err) {
					// Created since the read; take the update path.
					return apierrors.NewConflict(corev1.Resource("configmaps"), key.Name, err)
				}
				return err
			}
			written = true
			return nil
		}
		if err != nil {
			return err
		}
		if centralRouteTableCurrent(configMap, data) {
			return nil
		}
		if configMap.Annotations == nil {
			configMap.Annotations = map[string]string{}
		}
		configMap.Annotations[CentralRoutesRevisionAnnotation] = revision
		if configMap.Data == nil {
			configMap.Data = map[string]string{}
		}
		configMap.Data[CentralRouteTableKey] = string(data)
		if err := r.Update(ctx, configMap); err != nil {
			return err
		}
		written = true
		return nil
	})
	return written, err
}

func centralRouteTableCurrent(configMap *corev1.ConfigMap, data []byte) bool {
	return configMap.Data[CentralRouteTableKey] == string(data) &&
		configMap.Annotations[CentralRoutesRevisionAnnotation] == CentralRouteTableRevision(data)
}

func (r *MCPServerReconciler) renderCentralRouteTable(ctx context.Context) ([]byte, error) {
	var servers mcpv1alpha1.MCPServerList
	if err := r.List(ctx, &servers); err != nil {
		return nil, err
	}
	defaulted := make([]mcpv1alpha1.MCPServer, 0, len(servers.Items))
	for i := range servers.Items {
		defaulted = append(defaulted, *r.defaultedMCPServerForReconcile(&servers.Items[i]))
	}
	var retained map[string]bool
	if !r.CentralGatewayEnabled {
		var err error
		if retained, err = r.centralRouteServerUIDs(ctx); err != nil {
			return nil, err
		}
	}
	return RenderCentralRouteTable(r.centralRouteEntries(defaulted, retained)), nil
}

// centralRouteTableKey is the single work item of the route table controller.
var centralRouteTableKey = ctrl.Request{NamespacedName: types.NamespacedName{Namespace: CentralGatewayNamespace, Name: CentralRouteTableConfigMap}}

// centralRouteTableReconciler repairs the route table when something other
// than a server reconcile changes it, such as setup re-applying the seed
// ConfigMap or a manual edit.
type centralRouteTableReconciler struct {
	*MCPServerReconciler
}

func (c centralRouteTableReconciler) Reconcile(ctx context.Context, _ ctrl.Request) (ctrl.Result, error) {
	return ctrl.Result{}, c.reconcileCentralRouteTable(ctx)
}

func (r *MCPServerReconciler) setupCentralRouteTableController(mgr ctrl.Manager) error {
	isRouteTable := predicate.NewPredicateFuncs(func(obj client.Object) bool {
		return obj.GetNamespace() == centralRouteTableKey.Namespace && obj.GetName() == centralRouteTableKey.Name
	})
	toKey := handler.EnqueueRequestsFromMapFunc(func(context.Context, client.Object) []ctrl.Request {
		return []ctrl.Request{centralRouteTableKey}
	})
	return ctrl.NewControllerManagedBy(mgr).
		Named("central-route-table").
		Watches(&corev1.ConfigMap{}, toKey, builder.WithPredicates(isRouteTable)).
		Complete(centralRouteTableReconciler{r})
}
