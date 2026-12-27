package runtimeapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"

	runtimeaccess "mcp-runtime-api/internal/runtimeapi/access"
	"mcp-runtime/pkg/k8sclient"
	"mcp-runtime/pkg/sessionstate"
	"mcp-runtime/pkg/topology"
)

var clusterIssuerGVR = schema.GroupVersionResource{Group: "cert-manager.io", Version: "v1", Resource: "clusterissuers"}

type adapterPreflightRequest struct {
	ServerName string `json:"server_name"`
	Namespace  string `json:"namespace,omitempty"`
	AgentID    string `json:"agent_id"`
}

// HandleAdapterSessionItemPath deletes only a newly-created session whose
// certificate enrollment is still pending and whose owner is the caller.
func (s *AccessService) HandleAdapterSessionItemPath(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		w.Header().Set("Allow", http.MethodDelete)
		writeAccessError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s == nil || s.accessMgr == nil {
		writeAccessError(w, http.StatusServiceUnavailable, "kubernetes not available")
		return
	}
	namespace, name, err := runtimeaccess.ExtractNamespacedResourceDelete(r, "/api/runtime/adapter/sessions/")
	if err != nil {
		writeAccessError(w, http.StatusBadRequest, err.Error())
		return
	}
	p, ok := principalFromContext(r.Context())
	if !ok {
		writeAccessError(w, http.StatusUnauthorized, "no principal on request")
		return
	}
	humanID := strings.TrimSpace(p.Subject)
	if humanID == "" {
		humanID = strings.TrimSpace(p.Email)
	}
	ctx := r.Context()
	session, err := s.accessMgr.GetSession(ctx, name, namespace)
	if err != nil || session == nil {
		writeAccessError(w, http.StatusNotFound, "pending adapter session not found")
		return
	}
	if humanID == "" || humanID != string(session.Spec.Subject.HumanID) {
		writeAccessError(w, http.StatusForbidden, "adapter session is not owned by the authenticated principal")
		return
	}
	if session.Annotations[adapterEnrollmentPendingAnnotation] != "true" {
		writeAccessError(w, http.StatusConflict, "adapter session is no longer pending certificate enrollment")
		return
	}
	if err := s.accessMgr.DeletePendingSession(ctx, name, namespace, string(session.UID), humanID); err != nil {
		if errors.Is(err, sessionstate.ErrConflict) || apierrors.IsConflict(err) {
			writeAccessError(w, http.StatusConflict, "adapter session changed or is no longer pending certificate enrollment")
			return
		}
		writeAccessError(w, http.StatusServiceUnavailable, "failed to delete pending adapter session", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "namespace": namespace, "name": name})
}

type adapterPreflightResponse struct {
	Ready               bool   `json:"ready"`
	AdapterCertificates bool   `json:"adapter_certificates_enabled"`
	Issuer              string `json:"issuer,omitempty"`
	IssuerReady         bool   `json:"issuer_ready"`
	TrustDomain         string `json:"trust_domain,omitempty"`
	RouteEligible       bool   `json:"route_eligible"`
	RouteReady          bool   `json:"route_ready"`
	Reason              string `json:"reason,omitempty"`
}

// HandleAdapterPreflight reports whether the selected server can use the
// configured adapter-certificate path. It performs reads only; enrollment
// still rechecks every condition before creating a session.
func (s *AccessService) HandleAdapterPreflight(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeAccessError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s == nil || s.accessMgr == nil || s.k8sClients == nil || s.k8sClients.Dynamic == nil {
		writeAccessError(w, http.StatusServiceUnavailable, "kubernetes not available")
		return
	}
	var req adapterPreflightRequest
	r.Body = http.MaxBytesReader(w, r.Body, adapterSessionRequestMaxBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBodyDecodeError(w, err)
		return
	}
	req.ServerName = strings.TrimSpace(req.ServerName)
	req.Namespace = strings.TrimSpace(req.Namespace)
	req.AgentID = strings.TrimSpace(req.AgentID)
	if req.ServerName == "" || req.AgentID == "" {
		writeAccessError(w, http.StatusBadRequest, "server_name and agent_id are required")
		return
	}
	p, ok := principalFromContext(r.Context())
	if !ok {
		writeAccessError(w, http.StatusUnauthorized, "no principal on request")
		return
	}
	if req.Namespace == "" {
		req.Namespace = strings.TrimSpace(p.Namespace)
	}
	if req.Namespace == "" {
		writeAccessError(w, http.StatusBadRequest, "namespace is required")
		return
	}
	humanID := strings.TrimSpace(p.Subject)
	if humanID == "" {
		humanID = strings.TrimSpace(p.Email)
	}
	if humanID == "" {
		writeAccessError(w, http.StatusUnauthorized, "principal has no subject or email")
		return
	}
	teams := adapterPrincipalTeamIDs(p)
	if s.identity == nil || !s.identity.Configured() {
		writeAccessError(w, http.StatusServiceUnavailable, "platform identity is unavailable for adapter validation")
		return
	}
	ctx := r.Context()
	agent, found, err := s.identity.GetAgent(ctx, req.AgentID)
	if err != nil {
		writeAccessError(w, http.StatusServiceUnavailable, "failed to validate adapter agent")
		return
	}
	if !found || strings.TrimSpace(agent.ID) != req.AgentID || strings.TrimSpace(agent.Status) != "active" {
		writeAccessError(w, http.StatusForbidden, "adapter agent is unknown or inactive")
		return
	}
	if !containsString(teams, strings.TrimSpace(agent.TeamID)) {
		writeAccessError(w, http.StatusForbidden, "adapter agent does not belong to a caller team")
		return
	}
	if _, _, err := s.selectAdapterGrant(ctx, req.Namespace, req.ServerName, humanID, req.AgentID, teams, defaultAdapterSessionTeamID(p, req.Namespace, teams), false); err != nil {
		writeAccessError(w, http.StatusForbidden, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.adapterCertificateReadiness(ctx, req.Namespace, req.ServerName))
}

func (s *AccessService) adapterCertificateReadiness(ctx context.Context, namespace, serverName string) adapterPreflightResponse {
	issuer := strings.TrimSpace(os.Getenv("MCP_MTLS_CLUSTER_ISSUER"))
	trustDomain := strings.TrimSpace(os.Getenv("MCP_TRUST_DOMAIN"))
	state := adapterPreflightResponse{Issuer: issuer, TrustDomain: trustDomain}
	if s == nil || s.k8sClients == nil || s.k8sClients.Dynamic == nil {
		state.Reason = "kubernetes is unavailable for adapter certificate readiness checks"
		return state
	}
	config, err := s.adapterOperatorConfig(ctx)
	if err != nil {
		state.Reason = err.Error()
		return state
	}
	enabled := false
	if raw := config["MCP_ADAPTER_CERTIFICATES"]; raw != "" {
		enabled, err = strconv.ParseBool(raw)
		if err != nil {
			state.Reason = "operator MCP_ADAPTER_CERTIFICATES is invalid"
			return state
		}
	}
	state.AdapterCertificates = enabled
	switch {
	case !enabled:
		state.Reason = "adapter certificate ingress is disabled by the operator (MCP_ADAPTER_CERTIFICATES is not true)"
		return state
	case issuer == "":
		state.Reason = "workload certificate issuer is not configured"
		return state
	case trustDomain == "":
		state.Reason = "platform SPIFFE trust domain is not configured"
		return state
	}
	if issuer != config["MCP_MTLS_CLUSTER_ISSUER"] || trustDomain != config["MCP_TRUST_DOMAIN"] {
		state.Reason = "operator/runtime API workload issuer or trust domain configuration differs"
		return state
	}
	obj, err := s.k8sClients.Dynamic.Resource(clusterIssuerGVR).Get(ctx, issuer, metav1.GetOptions{})
	if err != nil || !conditionTrue(obj, "Ready") {
		state.Reason = "configured workload issuer is not Ready"
		return state
	}
	state.IssuerReady = true
	server, err := s.k8sClients.Dynamic.Resource(adapterMCPServerGVR).Namespace(namespace).Get(ctx, serverName, metav1.GetOptions{})
	if err != nil {
		state.Reason = "selected MCP server route is unavailable"
		return state
	}
	state.RouteEligible = adapterServerRouteEligible(server)
	if !state.RouteEligible {
		state.Reason = "selected MCP server does not use a supported client-certificate gateway route"
		return state
	}
	state.RouteReady, _, _ = unstructured.NestedBool(server.Object, "status", "ingressReady")
	if server.GetGeneration() > 0 && !conditionTrue(server, "IngressReady") {
		state.RouteReady = false
	}
	if !state.RouteReady {
		state.Reason = "selected MCP server route is not Ready; wait for gateway and ingress reconciliation"
		return state
	}
	if err := s.adapterRouteClientAuthReady(ctx, server, config["MCP_DEFAULT_INGRESS_TLS_SECRET_NAMESPACE"]); err != nil {
		state.RouteReady = false
		state.Reason = err.Error()
		return state
	}
	state.Ready = true
	return state
}

func (s *AccessService) adapterOperatorConfig(ctx context.Context) (map[string]string, error) {
	resource := schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	obj, err := s.k8sClients.Dynamic.Resource(resource).Namespace(topology.OperatorNamespace).Get(ctx, "mcp-runtime-operator-controller-manager", metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("operator workload identity configuration is unavailable")
	}
	var deployment appsv1.Deployment
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &deployment); err != nil {
		return nil, fmt.Errorf("operator workload identity configuration is unreadable")
	}
	if deployment.Generation > deployment.Status.ObservedGeneration {
		return nil, fmt.Errorf("operator configuration has not finished reconciliation")
	}
	if deployment.Generation > 0 {
		desired := int32(1)
		if deployment.Spec.Replicas != nil {
			desired = *deployment.Spec.Replicas
		}
		if desired < 1 || deployment.Status.UpdatedReplicas != desired || deployment.Status.AvailableReplicas != desired || deployment.Status.Replicas != desired {
			return nil, fmt.Errorf("operator configuration rollout is not Ready")
		}
	}
	return k8sclient.DeploymentConfig(ctx, &deployment, "manager", []string{"MCP_ADAPTER_CERTIFICATES", "MCP_MTLS_CLUSTER_ISSUER", "MCP_TRUST_DOMAIN", "MCP_DEFAULT_INGRESS_TLS_SECRET_NAMESPACE"}, func(ctx context.Context, namespace, name string) (*corev1.ConfigMap, error) {
		obj, err := s.k8sClients.Dynamic.Resource(schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		var cm corev1.ConfigMap
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &cm); err != nil {
			return nil, err
		}
		return &cm, nil
	})
}

func (s *AccessService) adapterRouteClientAuthReady(ctx context.Context, server *unstructured.Unstructured, defaultNamespace string) error {
	routeGVR := schema.GroupVersionResource{Group: "traefik.io", Version: "v1alpha1", Resource: "ingressroutes"}
	// With the central gateway on, the server's route is one labelled
	// IngressRoute in the platform namespace; otherwise the per-server route.
	central, err := s.k8sClients.Dynamic.Resource(routeGVR).Namespace(topology.PlatformNamespace).Get(ctx, adapterCentralRouteName(server.GetNamespace(), server.GetName()), metav1.GetOptions{})
	if err == nil {
		return s.adapterCentralRouteClientAuthReady(ctx, server, central, defaultNamespace)
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("selected MCP server central route is unreadable")
	}
	route, err := s.k8sClients.Dynamic.Resource(routeGVR).Namespace(server.GetNamespace()).Get(ctx, server.GetName(), metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("selected MCP server has no readable client-certificate IngressRoute")
	}
	owned := false
	for _, owner := range route.GetOwnerReferences() {
		if owner.UID == server.GetUID() && owner.Kind == "MCPServer" && owner.Controller != nil && *owner.Controller {
			owned = true
		}
	}
	if !owned {
		return fmt.Errorf("selected client-certificate route does not belong to the current MCP server")
	}
	namespace, name, err := k8sclient.SelectedTLSOption(route, defaultNamespace)
	if err != nil {
		return err
	}
	optionGVR := schema.GroupVersionResource{Group: "traefik.io", Version: "v1alpha1", Resource: "tlsoptions"}
	option, err := s.k8sClients.Dynamic.Resource(optionGVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("selected route TLSOption is unavailable")
	}
	bundles, err := k8sclient.ClientAuthCASecrets(option)
	if err != nil {
		return err
	}
	expectedNamespace, expectedBundle := server.GetNamespace(), server.GetName()+"-mtls-ca"
	if defaultNamespace != "" {
		expectedNamespace, expectedBundle = defaultNamespace, "mcp-adapter-client-ca"
	}
	if namespace != expectedNamespace || !containsString(bundles, expectedBundle) {
		return fmt.Errorf("selected route TLSOption does not reference the configured workload CA bundle")
	}
	return nil
}

// Names of the central route objects the operator writes
// (internal/operator/central_route.go).
const (
	adapterCentralGatewayName         = "mcp-central-gateway"
	adapterCentralGatewayPort         = 8092
	adapterCentralSPIFFEMiddleware    = "mcp-central-spiffe-identity"
	adapterCentralTraefikClientSecret = "mcp-central-gateway-traefik-client-mtls" // #nosec G101 -- Secret name, not a credential.
)

// adapterCentralRouteName is the operator's central route name for a server:
// mcp-route-<namespace>-<name>-<8 hex of sha256(namespace/name)>. Reading the
// route by name needs no list permission on IngressRoutes.
func adapterCentralRouteName(namespace, name string) string {
	sum := sha256.Sum256([]byte(namespace + "/" + name))
	suffix := hex.EncodeToString(sum[:])[:8]
	base := "mcp-route-" + namespace + "-" + name
	if limit := 253 - len(suffix) - 1; len(base) > limit {
		base = strings.TrimRight(base[:limit], "-.")
	}
	return base + "-" + suffix
}

// adapterCentralRouteClientAuthReady validates the server's central route: it
// belongs to this server object, sends every rule to the central gateway over
// mutual TLS with the verified-identity middleware, and its TLSOption trusts
// the workload CA.
func (s *AccessService) adapterCentralRouteClientAuthReady(ctx context.Context, server, route *unstructured.Unstructured, defaultNamespace string) error {
	labels := route.GetLabels()
	if labels["mcpruntime.org/central-route"] != "true" || labels["mcpruntime.org/server-name"] != server.GetName() || labels["mcpruntime.org/server-namespace"] != server.GetNamespace() {
		return fmt.Errorf("selected route %s/%s is not labelled as the central route of the selected MCP server", route.GetNamespace(), route.GetName())
	}
	if labels["mcpruntime.org/server-uid"] != string(server.GetUID()) {
		return fmt.Errorf("selected central route belongs to a different MCP server UID than the current MCP server; wait for the operator to replace it")
	}
	rules, _, _ := unstructured.NestedSlice(route.Object, "spec", "routes")
	if len(rules) == 0 {
		return fmt.Errorf("selected central route has no rules")
	}
	for _, item := range rules {
		rule, _ := item.(map[string]any)
		services, _, _ := unstructured.NestedSlice(rule, "services")
		if len(services) == 0 {
			return fmt.Errorf("selected central route does not send traffic to the central gateway over mutual TLS")
		}
		for _, item := range services {
			service, _ := item.(map[string]any)
			name, _, _ := unstructured.NestedString(service, "name")
			port, _, _ := unstructured.NestedInt64(service, "port")
			scheme, _, _ := unstructured.NestedString(service, "scheme")
			transport, _, _ := unstructured.NestedString(service, "serversTransport")
			if name != adapterCentralGatewayName || port != adapterCentralGatewayPort || scheme != "https" || transport != adapterCentralGatewayName {
				return fmt.Errorf("selected central route does not send traffic to the central gateway over mutual TLS")
			}
		}
		middlewares, _, _ := unstructured.NestedSlice(rule, "middlewares")
		verified := false
		for _, item := range middlewares {
			middleware, _ := item.(map[string]any)
			if name, _, _ := unstructured.NestedString(middleware, "name"); name == adapterCentralSPIFFEMiddleware {
				verified = true
			}
		}
		if !verified {
			return fmt.Errorf("selected central route does not use the %s middleware", adapterCentralSPIFFEMiddleware)
		}
	}
	namespace, name, err := k8sclient.SelectedTLSOption(route, defaultNamespace)
	if err != nil {
		return err
	}
	optionGVR := schema.GroupVersionResource{Group: "traefik.io", Version: "v1alpha1", Resource: "tlsoptions"}
	option, err := s.k8sClients.Dynamic.Resource(optionGVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("selected route TLSOption is unavailable")
	}
	bundles, err := k8sclient.ClientAuthCASecrets(option)
	if err != nil {
		return err
	}
	expectedNamespace, expectedBundle := topology.PlatformNamespace, adapterCentralTraefikClientSecret
	if defaultNamespace != "" {
		expectedNamespace, expectedBundle = defaultNamespace, "mcp-adapter-client-ca"
	}
	if namespace != expectedNamespace || !containsString(bundles, expectedBundle) {
		return fmt.Errorf("selected route TLSOption does not reference the configured workload CA bundle")
	}
	return nil
}

func adapterServerRouteEligible(server *unstructured.Unstructured) bool {
	if server == nil {
		return false
	}
	gatewayEnabled, found, _ := unstructured.NestedBool(server.Object, "spec", "gateway", "enabled")
	if !found {
		gatewayEnabled = true
	}
	if !gatewayEnabled {
		return false
	}
	mode, _, _ := unstructured.NestedString(server.Object, "spec", "auth", "mode")
	if strings.EqualFold(strings.TrimSpace(mode), "header") {
		return false
	}
	ingressClass, _, _ := unstructured.NestedString(server.Object, "spec", "ingressClass")
	return strings.TrimSpace(ingressClass) == "" || strings.TrimSpace(ingressClass) == "traefik"
}

func conditionTrue(object *unstructured.Unstructured, conditionType string) bool {
	if object == nil {
		return false
	}
	conditions, _, _ := unstructured.NestedSlice(object.Object, "status", "conditions")
	for _, item := range conditions {
		condition, ok := item.(map[string]any)
		if !ok {
			continue
		}
		typ, _, _ := unstructured.NestedString(condition, "type")
		status, _, _ := unstructured.NestedString(condition, "status")
		if typ == conditionType && status == "True" {
			if object.GetGeneration() > 0 {
				observed, found, _ := unstructured.NestedInt64(condition, "observedGeneration")
				if !found || observed < object.GetGeneration() {
					return false
				}
			}
			return true
		}
	}
	return false
}
