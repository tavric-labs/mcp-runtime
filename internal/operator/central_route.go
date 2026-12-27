package operator

import (
	"context"
	"fmt"
	"strings"

	networkingv1 "k8s.io/api/networking/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/pkg/identity"
	"mcp-runtime/pkg/kubeworkload"
)

// Central routes.
//
// With the central gateway on, a server's public route is one Traefik
// IngressRoute in the platform namespace that sends the server's host and path
// to the central gateway Service. It replaces the per-server Ingress (or, with
// adapter certificates, the per-server IngressRoute) in the server namespace.
// spec.ingressAnnotations do not apply to it.
//
// The route lives outside the server namespace, so it carries no owner
// reference: labels name the server, and the reconciler and a startup sweep
// delete it.
const (
	centralRoutePrefix = "mcp-route-"

	// LabelCentralRoute marks an IngressRoute as a server's central route.
	LabelCentralRoute = "mcpruntime.org/central-route"
	// LabelCentralRouteServerName, LabelCentralRouteServerNamespace and
	// LabelCentralRouteServerUID identify the MCPServer a central route serves.
	LabelCentralRouteServerName      = "mcpruntime.org/server-name"
	LabelCentralRouteServerNamespace = labelServerNamespace
	LabelCentralRouteServerUID       = kubeworkload.ServerUIDLabel

	// CentralGatewayServersTransport and CentralGatewaySPIFFEMiddleware are
	// the shared Traefik objects of the Traefik -> central gateway hop with
	// adapter certificates.
	CentralGatewayServersTransport = CentralGatewayName
	CentralGatewaySPIFFEMiddleware = "mcp-central-spiffe-identity"
	// CentralGatewayTraefikClientSecret is the client certificate Traefik
	// presents to the central gateway. Setup issues it from the workload
	// ClusterIssuer; its ca.crt is the workload CA.
	// #nosec G101 -- This is a Kubernetes Secret resource name, not a credential.
	CentralGatewayTraefikClientSecret = "mcp-central-gateway-traefik-client-mtls"
	// centralGatewayTLSOption asks for adapter client certificates on central
	// routes when no platform-wide default TLSOption is configured.
	centralGatewayTLSOption = "mcp-central-gateway-mtls"
)

// centralRouteName is the IngressRoute name for a server:
// mcp-route-<namespace>-<name>-<8 hex of sha256(namespace/name)>.
func centralRouteName(namespace, name string) string {
	return hashedServerObjectName(centralRoutePrefix, namespace, name)
}

func centralRouteLabels(server *mcpv1alpha1.MCPServer) map[string]string {
	return map[string]string{
		LabelManagedBy:                   LabelManagedByValue,
		LabelCentralRoute:                "true",
		LabelCentralRouteServerName:      server.Name,
		LabelCentralRouteServerNamespace: server.Namespace,
		LabelCentralRouteServerUID:       string(server.UID),
	}
}

// publicRouteMatch is the Traefik rule for the server's public host and path.
func publicRouteMatch(server *mcpv1alpha1.MCPServer) string {
	return hostScopedMatch(server, fmt.Sprintf("PathPrefix(`%s`)", effectiveIngressPath(server)))
}

// protectedResourceRouteMatch is the Traefik rule for the server's RFC 9728
// metadata document, which the sidecar serves.
func protectedResourceRouteMatch(server *mcpv1alpha1.MCPServer) string {
	return hostScopedMatch(server, fmt.Sprintf("Path(`%s`)", identity.ProtectedResourceMetadataPath(effectiveIngressPath(server))))
}

func hostScopedMatch(server *mcpv1alpha1.MCPServer, match string) string {
	if host := effectiveIngressHost(server); host != "" {
		return fmt.Sprintf("Host(`%s`) && %s", host, match)
	}
	return match
}

// buildCentralRoute renders the server's central IngressRoute. Host, path
// prefix, the protected-resource metadata route, entry points and TLS follow
// the direct route they replace; only the backend changes.
func (r *MCPServerReconciler) buildCentralRoute(server *mcpv1alpha1.MCPServer) *unstructured.Unstructured {
	mtls := r.usesAdapterCertificates(server)
	service := map[string]any{"name": CentralGatewayName, "port": int64(CentralGatewayHTTPPort)}
	if mtls {
		service["scheme"] = "https"
		service["serversTransport"] = CentralGatewayServersTransport
	}
	rule := func(match string) map[string]any {
		route := map[string]any{"match": match, "kind": "Rule", "services": []any{service}}
		if mtls {
			// Only the verified adapter SPIFFE identity is forwarded; the
			// central gateway relays the header without rewriting it.
			route["middlewares"] = []any{map[string]any{"name": CentralGatewaySPIFFEMiddleware}}
		}
		return route
	}
	routes := []any{rule(publicRouteMatch(server))}
	if serverUsesOAuth(server) {
		routes = append(routes, rule(protectedResourceRouteMatch(server)))
	}
	spec := map[string]any{"entryPoints": r.centralRouteEntryPoints(mtls), "routes": routes}
	switch {
	case mtls && r.platformClientAuthNamespace() == "":
		spec["tls"] = map[string]any{"options": map[string]any{"name": centralGatewayTLSOption, "namespace": CentralGatewayNamespace}}
	case mtls || r.DefaultIngressTLS:
		spec["tls"] = map[string]any{}
	}

	route := &unstructured.Unstructured{}
	route.SetGroupVersionKind(ingressRouteGVK)
	route.SetName(centralRouteName(server.Namespace, server.Name))
	route.SetNamespace(CentralGatewayNamespace)
	route.SetLabels(centralRouteLabels(server))
	route.Object["spec"] = spec
	return route
}

// centralRouteEntryPoints follows the operator's ingress entry points. The
// plain Ingress falls back to "web"; client certificates need TLS.
func (r *MCPServerReconciler) centralRouteEntryPoints(mtls bool) []any {
	if mtls {
		return r.adapterCertificateEntryPoints()
	}
	var entryPoints []any
	for _, entryPoint := range strings.Split(r.DefaultIngressEntryPoints, ",") {
		if trimmed := strings.TrimSpace(entryPoint); trimmed != "" {
			entryPoints = append(entryPoints, trimmed)
		}
	}
	if len(entryPoints) == 0 {
		return []any{"web"}
	}
	return entryPoints
}

// getCentralRoute returns the central route of namespace/name, or nil when it
// does not exist (including when the Traefik CRDs are not installed).
func (r *MCPServerReconciler) getCentralRoute(ctx context.Context, server types.NamespacedName) (*unstructured.Unstructured, error) {
	route := &unstructured.Unstructured{}
	route.SetGroupVersionKind(ingressRouteGVK)
	key := types.NamespacedName{Namespace: CentralGatewayNamespace, Name: centralRouteName(server.Namespace, server.Name)}
	if err := r.Get(ctx, key, route); err != nil {
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			return nil, nil
		}
		return nil, err
	}
	return route, nil
}

// servedCentralRoute returns the central route that belongs to this server
// object. A route left by a deleted server of the same name has another UID
// and does not count: the central gateway has no entry for it.
func (r *MCPServerReconciler) servedCentralRoute(ctx context.Context, server *mcpv1alpha1.MCPServer) (*unstructured.Unstructured, error) {
	route, err := r.getCentralRoute(ctx, types.NamespacedName{Namespace: server.Namespace, Name: server.Name})
	if err != nil || route == nil || route.GetLabels()[LabelCentralRouteServerUID] != string(server.UID) {
		return nil, err
	}
	return route, nil
}

func (r *MCPServerReconciler) centralRouteExists(ctx context.Context, server *mcpv1alpha1.MCPServer) (bool, error) {
	route, err := r.servedCentralRoute(ctx, server)
	return route != nil, err
}

func (r *MCPServerReconciler) deleteCentralRoute(ctx context.Context, server types.NamespacedName) error {
	return r.deleteUnstructured(ctx, ingressRouteGVK, centralRouteName(server.Namespace, server.Name), CentralGatewayNamespace)
}

// listCentralRoutes lists central routes in every namespace; none when the
// Traefik CRDs are not installed.
func (r *MCPServerReconciler) listCentralRoutes(ctx context.Context, opts ...client.ListOption) ([]unstructured.Unstructured, error) {
	routes := &unstructured.UnstructuredList{}
	routes.SetGroupVersionKind(schema.GroupVersionKind{Group: ingressRouteGVK.Group, Version: ingressRouteGVK.Version, Kind: ingressRouteGVK.Kind + "List"})
	opts = append(opts, client.MatchingLabels{LabelCentralRoute: "true"})
	if err := r.List(ctx, routes, opts...); err != nil {
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			return nil, nil
		}
		return nil, err
	}
	return routes.Items, nil
}

// centralRouteServerUIDs returns the UIDs of servers that still have a
// central route in the platform namespace.
func (r *MCPServerReconciler) centralRouteServerUIDs(ctx context.Context) (map[string]bool, error) {
	routes, err := r.listCentralRoutes(ctx, client.InNamespace(CentralGatewayNamespace))
	if err != nil {
		return nil, err
	}
	uids := make(map[string]bool, len(routes))
	for i := range routes {
		if uid := routes[i].GetLabels()[LabelCentralRouteServerUID]; uid != "" {
			uids[uid] = true
		}
	}
	return uids, nil
}

// reconcileCentralRoute points the server's public route at the central
// gateway and reports whether a central route exists afterwards. A missing or
// changed route is applied only once the gateway serves the current route
// table; until then an existing route is left as it is.
func (r *MCPServerReconciler) reconcileCentralRoute(ctx context.Context, server *mcpv1alpha1.MCPServer) (bool, error) {
	desired := r.buildCentralRoute(server)
	existing, err := r.servedCentralRoute(ctx, server)
	if err != nil {
		return false, err
	}
	if existing == nil || !apiequality.Semantic.DeepEqual(existing.Object["spec"], desired.Object["spec"]) {
		state, err := r.centralRouteGate(ctx, server, existing == nil)
		if err != nil {
			return false, err
		}
		if !state.served {
			r.setCentralRouteCondition(ctx, server, state.reason, state.message)
			wait := centralRouteWaitRequeue
			if state.reason == centralRouteReasonGatewayUnavailable {
				wait = centralGatewayUnavailableRequeue
			}
			reconcilePassFrom(ctx).requeue(wait)
			return existing != nil, nil
		}
	}
	if r.usesAdapterCertificates(server) {
		if err := r.reconcileCentralMTLSObjects(ctx); err != nil {
			return false, err
		}
	}
	if err := r.applyUnstructured(ctx, desired); err != nil {
		return false, err
	}
	if existing == nil {
		log.FromContext(ctx).Info("Central route created", "name", desired.GetName(), "namespace", desired.GetNamespace())
		// The next reconcile drops the Traefik peer and egress rule the
		// direct route needed, after Traefik has stopped using that route.
		reconcilePassFrom(ctx).requeue(centralRouteSettleRequeue)
	}
	r.setCentralRouteCondition(ctx, server, centralRouteReasonServed,
		fmt.Sprintf("IngressRoute %s/%s routes this server through the central gateway", desired.GetNamespace(), desired.GetName()))
	return true, nil
}

// centralRouteGate decides whether the central route may be written now. With
// adapter certificates a first route also waits for the sidecars to roll out
// with the central gateway pin, so the flip happens after they accept it.
func (r *MCPServerReconciler) centralRouteGate(ctx context.Context, server *mcpv1alpha1.MCPServer, firstRoute bool) (centralGatewayState, error) {
	if firstRoute && r.usesAdapterCertificates(server) {
		rolledOut, err := r.checkDeploymentReady(ctx, server)
		if err != nil {
			return centralGatewayState{}, err
		}
		if !rolledOut {
			return centralGatewayState{reason: centralRouteReasonWaitingForRollout,
				message: "waiting for the server's pods to roll out with the central gateway as their trusted proxy"}, nil
		}
	}
	revision, err := r.currentRoutesRevision(ctx)
	if err != nil {
		return centralGatewayState{}, err
	}
	return r.centralGatewayServes(ctx, revision), nil
}

// reconcileCentralMTLSObjects applies the shared Traefik objects of the
// Traefik -> central gateway hop. Like the default TLSStore they belong to no
// single MCPServer and carry no owner reference. The operator cannot read
// Secrets in the platform namespace; setup issues the referenced client
// certificate before it turns the central gateway on.
func (r *MCPServerReconciler) reconcileCentralMTLSObjects(ctx context.Context) error {
	if err := r.reconcileDefaultTLSStore(ctx); err != nil {
		return err
	}
	if err := r.reconcileDefaultClientAuthTLSOption(ctx); err != nil {
		return err
	}
	objects := []*unstructured.Unstructured{
		centralSharedResource(middlewareGVK, CentralGatewaySPIFFEMiddleware, map[string]any{
			"plugin": map[string]any{
				spiffeIdentityPluginName: map[string]any{
					"verifiedHeader":           verifiedSPIFFEHeader,
					"trustDomain":              strings.TrimSpace(r.AdapterTrustDomain),
					"rejectInvalidCertificate": true,
				},
			},
		}),
		centralSharedResource(serversTransportGVK, CentralGatewayServersTransport, map[string]any{
			"serverName":          fmt.Sprintf("%s.%s.svc.cluster.local", CentralGatewayName, CentralGatewayNamespace),
			"certificatesSecrets": []any{CentralGatewayTraefikClientSecret},
			"rootCAsSecrets":      []any{CentralGatewayTraefikClientSecret},
		}),
	}
	if r.platformClientAuthNamespace() == "" {
		objects = append(objects, centralSharedResource(tlsOptionGVK, centralGatewayTLSOption, map[string]any{
			"minVersion": "VersionTLS12",
			"clientAuth": map[string]any{
				"secretNames":    []any{CentralGatewayTraefikClientSecret},
				"clientAuthType": "VerifyClientCertIfGiven",
			},
		}))
	}
	for _, object := range objects {
		if err := r.applyUnstructured(ctx, object); err != nil {
			return err
		}
	}
	return nil
}

func centralSharedResource(gvk schema.GroupVersionKind, name string, spec map[string]any) *unstructured.Unstructured {
	object := &unstructured.Unstructured{}
	object.SetGroupVersionKind(gvk)
	object.SetName(name)
	object.SetNamespace(CentralGatewayNamespace)
	object.SetLabels(map[string]string{LabelManagedBy: LabelManagedByValue, LabelApp: CentralGatewayName})
	object.Object["spec"] = spec
	return object
}

// directRouteExists reports whether Traefik still has a per-server route to
// the sidecar: the plain Ingress or the adapter-certificate IngressRoute.
func (r *MCPServerReconciler) directRouteExists(ctx context.Context, server *mcpv1alpha1.MCPServer) (bool, error) {
	key := types.NamespacedName{Name: server.Name, Namespace: server.Namespace}
	err := r.Get(ctx, key, &networkingv1.Ingress{})
	if err == nil {
		return true, nil
	}
	if !apierrors.IsNotFound(err) {
		return false, err
	}
	route := &unstructured.Unstructured{}
	route.SetGroupVersionKind(ingressRouteGVK)
	if err := r.Get(ctx, key, route); err != nil {
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// deleteDirectRoute removes the per-server route objects once the central
// route serves the server.
func (r *MCPServerReconciler) deleteDirectRoute(ctx context.Context, server *mcpv1alpha1.MCPServer) error {
	ingress := &networkingv1.Ingress{}
	err := r.Get(ctx, types.NamespacedName{Name: server.Name, Namespace: server.Namespace}, ingress)
	if err == nil {
		err = r.Delete(ctx, ingress)
	}
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return r.deleteMTLSIngress(ctx, server)
}

// retireCentralRoute removes the central route of a server that is back on
// its direct route: the setting was switched off, or the server no longer has
// a sidecar or a Traefik route. The direct route must exist first, so the
// server is never without a route.
func (r *MCPServerReconciler) retireCentralRoute(ctx context.Context, server *mcpv1alpha1.MCPServer) error {
	key := types.NamespacedName{Namespace: server.Namespace, Name: server.Name}
	route, err := r.getCentralRoute(ctx, key)
	if err != nil {
		return err
	}
	if route != nil {
		restored, err := r.directRouteExists(ctx, server)
		if err != nil {
			return err
		}
		if !restored {
			// With adapter certificates the direct route waits for its
			// Traefik client certificate to be issued again.
			reconcilePassFrom(ctx).requeue(centralRouteWaitRequeue)
			return nil
		}
		if err := r.deleteCentralRoute(ctx, key); err != nil {
			return err
		}
		log.FromContext(ctx).Info("Central route removed; the server is on its direct route", "name", route.GetName())
		if err := r.reconcileCentralRouteTable(ctx); err != nil {
			return err
		}
		reconcilePassFrom(ctx).requeue(centralRouteSettleRequeue)
	}
	r.markCentralRouteDisabled(ctx, server)
	return nil
}

// markCentralRouteDisabled records why the server is not routed centrally.
// With the setting off the condition is only corrected, never added, so an
// install that does not use the central gateway reports nothing about it.
func (r *MCPServerReconciler) markCentralRouteDisabled(ctx context.Context, server *mcpv1alpha1.MCPServer) {
	message := "the central gateway is switched off (MCP_CENTRAL_GATEWAY); the server uses its direct route"
	if r.CentralGatewayEnabled {
		message = centralRouteUnavailable(server) + "; the server uses its direct route"
	} else if meta.FindStatusCondition(server.Status.Conditions, CentralRouteReadyCondition) == nil {
		return
	}
	r.setCentralRouteCondition(ctx, server, centralRouteReasonDisabled, message)
}

// sweepCentralRoutes deletes central routes whose server no longer exists, was
// recreated under a new UID, or that sit outside the platform namespace. It
// covers servers deleted while the operator was not running.
func (r *MCPServerReconciler) sweepCentralRoutes(ctx context.Context) error {
	routes, err := r.listCentralRoutes(ctx)
	if err != nil {
		return err
	}
	for i := range routes {
		route := &routes[i]
		routeLabels := route.GetLabels()
		orphaned := route.GetNamespace() != CentralGatewayNamespace
		if !orphaned {
			server := &mcpv1alpha1.MCPServer{}
			key := types.NamespacedName{Namespace: routeLabels[LabelCentralRouteServerNamespace], Name: routeLabels[LabelCentralRouteServerName]}
			if key.Name == "" || key.Namespace == "" {
				orphaned = true
			} else if err := r.Get(ctx, key, server); err != nil {
				if !apierrors.IsNotFound(err) {
					return err
				}
				orphaned = true
			} else if !server.DeletionTimestamp.IsZero() || string(server.UID) != routeLabels[LabelCentralRouteServerUID] {
				orphaned = true
			}
		}
		if !orphaned {
			continue
		}
		if err := r.Delete(ctx, route); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}
	return nil
}
