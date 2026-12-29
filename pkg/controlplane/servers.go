package controlplane

import (
	"context"
	"errors"
	"fmt"
	"log"
	"mcp-runtime/pkg/access"
	"mcp-runtime/pkg/topology"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	apiruntime "k8s.io/apimachinery/pkg/runtime"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/pkg/identity"
)

const stableDeploymentSelector = "app.kubernetes.io/managed-by=mcp-runtime,mcpruntime.org/rollout-track=stable"

// MCPServerGVR is the dynamic-client resource identity for MCPServer objects.
var MCPServerGVR = mcpv1alpha1.GroupVersion.WithResource(mcpv1alpha1.MCPServerResource)

type ListServersOptions struct {
	LabelSelector        string
	SkipDeploymentStatus bool
}

// ListServers lists MCPServer resources in namespace and joins them with the
// readiness of their stable backing Deployments. If the MCPServer resource is
// unavailable, it falls back to legacy managed Deployments.
func (m *Manager) ListServers(ctx context.Context, namespace string) (ListServersResult, error) {
	return m.ListServersWithOptions(ctx, namespace, ListServersOptions{})
}

// ListServersWithOptions lists MCPServer resources in namespace using optional
// Kubernetes list filters. It falls back to legacy managed Deployments only
// when the MCPServer resource is not served (NotFound or no kind match); any
// other list error is returned.
//
// An MCPServer that cannot be decoded is neither dropped nor allowed to fail
// the list: it is logged and returned as a metadata-only entry with status
// ServerStatusInvalid, so callers that count servers (the publish quota) still
// see it and one malformed object cannot block its namespace.
func (m *Manager) ListServersWithOptions(ctx context.Context, namespace string, opts ListServersOptions) (ListServersResult, error) {
	clients, err := m.requireClients()
	if err != nil {
		return ListServersResult{}, err
	}
	namespace = strings.TrimSpace(namespace)
	opts.LabelSelector = strings.TrimSpace(opts.LabelSelector)

	serverObjects, crdErr := clients.Dynamic.Resource(MCPServerGVR).Namespace(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: opts.LabelSelector,
	})
	if crdErr == nil {
		// There is no deployment status to join when the catalog is empty. Apart
		// from avoiding an unnecessary API call, this keeps an empty catalog
		// healthy when a caller can list MCPServers but cannot list Deployments.
		if len(serverObjects.Items) == 0 {
			return ListServersResult{Servers: []ServerInfo{}}, nil
		}
		deploymentStatus := map[string]ServerDeploymentStatus{}
		if !opts.SkipDeploymentStatus {
			deployments, deployErr := clients.Clientset.AppsV1().Deployments(namespace).List(ctx, metav1.ListOptions{
				LabelSelector: combineLabelSelectors(stableDeploymentSelector, opts.LabelSelector),
			})
			if deployErr == nil {
				for _, d := range deployments.Items {
					deploymentStatus[d.Name] = StatusForDeployment(d)
				}
			}
		}

		servers := make([]ServerInfo, 0, len(serverObjects.Items))
		for _, obj := range serverObjects.Items {
			var mcpServer mcpv1alpha1.MCPServer
			if convertErr := apiruntime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &mcpServer); convertErr != nil {
				log.Printf("controlplane: MCPServer namespace %q name %q could not be decoded and is listed as %s with metadata only: %v",
					obj.GetNamespace(), obj.GetName(), ServerStatusInvalid, convertErr)
				servers = append(servers, invalidServerInfo(obj, deploymentStatus[obj.GetName()]))
				continue
			}
			servers = append(servers, ServerInfoFromMCPServer(mcpServer, deploymentStatus[mcpServer.Name]))
		}
		return ListServersResult{Servers: servers}, nil
	}
	// Only a genuinely missing MCPServer resource may use the legacy fallback.
	// Throttling, outages and denied reads must reach the caller, so quota and
	// listing code never treats a failed read as an authoritative result.
	if !apierrors.IsNotFound(crdErr) && !meta.IsNoMatchError(crdErr) {
		return ListServersResult{CRDError: crdErr}, crdErr
	}

	deployments, err := clients.Clientset.AppsV1().Deployments(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: combineLabelSelectors(stableDeploymentSelector, opts.LabelSelector),
	})
	if err != nil {
		return ListServersResult{CRDError: crdErr, UsedDeploymentFallback: true}, err
	}

	servers := make([]ServerInfo, 0, len(deployments.Items))
	for _, d := range deployments.Items {
		deploymentStatus := StatusForDeployment(d)
		servers = append(servers, ServerInfo{
			Name:      d.Name,
			Namespace: d.Namespace,
			UID:       string(d.UID),
			Ready:     deploymentStatus.Ready,
			Status:    deploymentStatus.Status,
			Labels:    d.Labels,
			CreatedAt: d.CreationTimestamp.UTC().Format(time.RFC3339),
			Prompts:   []mcpv1alpha1.InventoryItem{},
			Resources: []mcpv1alpha1.InventoryItem{},
			Tasks:     []mcpv1alpha1.InventoryItem{},
		})
	}

	return ListServersResult{
		Servers:                servers,
		CRDError:               crdErr,
		UsedDeploymentFallback: true,
	}, nil
}

// invalidServerInfo is the listing entry for an MCPServer that could not be
// decoded. It reads object metadata only, because nothing under spec or status
// can be trusted, and it never reports a ready or connectable server even when
// a Deployment from an earlier readable spec still has ready replicas.
func invalidServerInfo(obj unstructured.Unstructured, deploymentStatus ServerDeploymentStatus) ServerInfo {
	ready := deploymentStatus.Ready
	if ready == "" {
		ready = "0/0"
	}
	return ServerInfo{
		Name:       obj.GetName(),
		Namespace:  obj.GetNamespace(),
		UID:        string(obj.GetUID()),
		Ready:      ready,
		Status:     ServerStatusInvalid,
		Message:    "MCPServer spec could not be read; only object metadata is shown",
		Labels:     obj.GetLabels(),
		CreatedAt:  obj.GetCreationTimestamp().UTC().Format(time.RFC3339),
		Generation: obj.GetGeneration(),
		Prompts:    []mcpv1alpha1.InventoryItem{},
		Resources:  []mcpv1alpha1.InventoryItem{},
		Tasks:      []mcpv1alpha1.InventoryItem{},
		RuntimeStatus: ServerRuntimeStatus{
			Transport:       "unknown",
			ConnectionState: "not_ready",
			AuthSource:      "none",
		},
	}
}

func combineLabelSelectors(selectors ...string) string {
	out := make([]string, 0, len(selectors))
	for _, selector := range selectors {
		selector = strings.TrimSpace(selector)
		if selector != "" {
			out = append(out, selector)
		}
	}
	return strings.Join(out, ",")
}

// ApplyServer creates or updates an MCPServer resource.
func (m *Manager) ApplyServer(ctx context.Context, server *mcpv1alpha1.MCPServer) (*mcpv1alpha1.MCPServer, error) {
	clients, err := m.requireClients()
	if err != nil {
		return nil, err
	}
	if server == nil {
		return nil, errors.New("server cannot be nil")
	}
	if strings.TrimSpace(server.Name) == "" {
		return nil, errors.New("server name is required")
	}
	if strings.TrimSpace(server.Namespace) == "" {
		return nil, errors.New("server namespace is required")
	}

	payload, err := apiruntime.DefaultUnstructuredConverter.ToUnstructured(server)
	if err != nil {
		return nil, fmt.Errorf("encode MCPServer: %w", err)
	}
	resource := &unstructured.Unstructured{Object: payload}

	current, err := clients.Dynamic.Resource(MCPServerGVR).Namespace(server.Namespace).Get(ctx, server.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		applied, createErr := clients.Dynamic.Resource(MCPServerGVR).Namespace(server.Namespace).Create(ctx, resource, metav1.CreateOptions{})
		if createErr != nil {
			return nil, createErr
		}
		return decodeMCPServer(applied, "created")
	}
	if err != nil {
		return nil, err
	}

	resource.SetResourceVersion(current.GetResourceVersion())
	applied, err := clients.Dynamic.Resource(MCPServerGVR).Namespace(server.Namespace).Update(ctx, resource, metav1.UpdateOptions{})
	if err != nil {
		return nil, err
	}
	return decodeMCPServer(applied, "updated")
}

// GetServer retrieves one MCPServer resource.
func (m *Manager) GetServer(ctx context.Context, namespace, name string) (*mcpv1alpha1.MCPServer, error) {
	clients, err := m.requireClients()
	if err != nil {
		return nil, err
	}
	namespace = strings.TrimSpace(namespace)
	name = strings.TrimSpace(name)
	if namespace == "" {
		return nil, errors.New("server namespace is required")
	}
	if name == "" {
		return nil, errors.New("server name is required")
	}
	current, err := clients.Dynamic.Resource(MCPServerGVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	return decodeMCPServer(current, "fetched")
}

// GetServerInfo retrieves one MCPServer and joins it with its backing
// Deployment readiness when the Deployment is available.
func (m *Manager) GetServerInfo(ctx context.Context, namespace, name string) (ServerInfo, error) {
	current, err := m.GetServer(ctx, namespace, name)
	if err != nil {
		return ServerInfo{}, err
	}
	clients, err := m.requireClients()
	if err != nil {
		return ServerInfo{}, err
	}
	deploymentStatus := ServerDeploymentStatus{}
	deployment, err := clients.Clientset.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err == nil {
		deploymentStatus = StatusForDeployment(*deployment)
	}
	return ServerInfoFromMCPServer(*current, deploymentStatus), nil
}

// DeleteServer deletes one MCPServer resource.
func (m *Manager) DeleteServer(ctx context.Context, namespace, name string) error {
	clients, err := m.requireClients()
	if err != nil {
		return err
	}
	namespace = strings.TrimSpace(namespace)
	name = strings.TrimSpace(name)
	if namespace == "" {
		return errors.New("server namespace is required")
	}
	if name == "" {
		return errors.New("server name is required")
	}
	err = clients.Dynamic.Resource(MCPServerGVR).Namespace(namespace).Delete(ctx, name, metav1.DeleteOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

func decodeMCPServer(obj *unstructured.Unstructured, action string) (*mcpv1alpha1.MCPServer, error) {
	var out mcpv1alpha1.MCPServer
	if err := apiruntime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &out); err != nil {
		return nil, fmt.Errorf("decode %s MCPServer: %w", action, err)
	}
	return &out, nil
}

// StatusForDeployment summarizes Deployment readiness in the format used by
// runtime server listings.
func StatusForDeployment(d appsv1.Deployment) ServerDeploymentStatus {
	status := "NotReady"
	desiredReplicas := DeploymentDesiredReplicas(d, 0)
	ready := fmt.Sprintf("%d/%d", d.Status.ReadyReplicas, desiredReplicas)
	if d.Status.ReadyReplicas == desiredReplicas && desiredReplicas > 0 {
		status = "Ready"
	} else if d.Status.ReadyReplicas > 0 {
		status = "Degraded"
	}
	return ServerDeploymentStatus{Ready: ready, Status: status}
}

// DeploymentDesiredReplicas returns the desired replica count, using
// defaultReplicas when the Deployment does not set spec.replicas.
func DeploymentDesiredReplicas(d appsv1.Deployment, defaultReplicas int32) int32 {
	if d.Spec.Replicas != nil {
		return *d.Spec.Replicas
	}
	return defaultReplicas
}

// DeploymentReady reports whether the Deployment has the desired number of
// ready replicas.
func DeploymentReady(d appsv1.Deployment, defaultReplicas int32) bool {
	return d.Status.ReadyReplicas == DeploymentDesiredReplicas(d, defaultReplicas)
}

// ServerInfoFromMCPServer projects an MCPServer plus optional Deployment status
// into the control-plane server summary shape.
func ServerInfoFromMCPServer(mcpServer mcpv1alpha1.MCPServer, deploymentStatus ServerDeploymentStatus) ServerInfo {
	if deploymentStatus.Ready == "" {
		deploymentStatus = ServerDeploymentStatus{Ready: "0/0", Status: strings.TrimSpace(mcpServer.Status.Phase)}
		if deploymentStatus.Status == "" {
			deploymentStatus.Status = "Unknown"
		}
	}
	status := deploymentStatus.Status
	// Replica readiness alone is not enough for gateway servers: pods can be
	// Ready while Traefik mTLS Secrets/IngressRoute are still forming. Do not
	// claim Ready until the operator phase is Ready so CLI deploy waits and
	// the UI does not advertise an unusable public route.
	if status == "Ready" && mcpv1alpha1.GatewayIsEnabled(mcpServer.Spec.Gateway) {
		switch phase := strings.TrimSpace(mcpServer.Status.Phase); phase {
		case "Ready":
			// keep Ready
		case "":
			status = "Pending"
		default:
			status = phase
		}
	}
	// An operator rejection is terminal even if an older backing Deployment
	// still has ready replicas from a previous spec.
	if strings.EqualFold(strings.TrimSpace(mcpServer.Status.Phase), "Error") {
		status = "Error"
	}
	return ServerInfo{
		Name:               mcpServer.Name,
		Namespace:          mcpServer.Namespace,
		UID:                string(mcpServer.UID),
		TeamID:             strings.TrimSpace(mcpServer.Spec.TeamID),
		Image:              strings.TrimSpace(mcpServer.Spec.Image),
		ImageTag:           strings.TrimSpace(mcpServer.Spec.ImageTag),
		Description:        mcpServer.Spec.Description,
		Ready:              deploymentStatus.Ready,
		Status:             status,
		Message:            strings.TrimSpace(mcpServer.Status.Message),
		Conditions:         serverConditions(mcpServer.Status.Conditions),
		Labels:             mcpServer.Labels,
		CreatedAt:          mcpServer.CreationTimestamp.UTC().Format(time.RFC3339),
		Endpoint:           PublicMCPEndpoint(mcpServer),
		AuthMode:           serverAuthMode(mcpServer.Spec),
		AuthHeaders:        headerAuthNames(mcpServer.Spec.Auth),
		CredentialPresence: headerAuthPresence(mcpServer.Spec.Auth),
		GatewayEnabled:     mcpv1alpha1.GatewayIsEnabled(mcpServer.Spec.Gateway),
		ServicePort:        mcpServer.Spec.ServicePort,
		Generation:         mcpServer.Generation,
		Tools:              serverTools(mcpServer.Spec.Tools),
		Prompts:            inventoryItemsOrEmpty(mcpServer.Spec.Prompts),
		Resources:          inventoryItemsOrEmpty(mcpServer.Spec.MCPResources),
		Tasks:              inventoryItemsOrEmpty(mcpServer.Spec.Tasks),
		RuntimeStatus:      serverRuntimeStatus(mcpServer, status),
		Egress:             serverEgressInfo(mcpServer),
	}
}

func serverTools(tools []mcpv1alpha1.ToolConfig) []ServerTool {
	if len(tools) == 0 {
		return nil
	}
	out := make([]ServerTool, 0, len(tools))
	for _, tool := range tools {
		out = append(out, ServerTool{
			Name:          tool.Name,
			Description:   tool.Description,
			RequiredTrust: tool.RequiredTrust,
			SideEffect:    tool.SideEffect,
			RiskLevel:     tool.RiskLevel,
			Labels:        tool.Labels,
		})
	}
	return out
}

func serverConditions(conditions []metav1.Condition) []ServerCondition {
	if len(conditions) == 0 {
		return nil
	}
	out := make([]ServerCondition, 0, len(conditions))
	for _, c := range conditions {
		out = append(out, ServerCondition{
			Type:               c.Type,
			Status:             c.Status,
			ObservedGeneration: c.ObservedGeneration,
			LastTransitionTime: c.LastTransitionTime,
			Reason:             c.Reason,
			Message:            c.Message,
		})
	}
	return out
}

func serverErrorEvent(event *mcpv1alpha1.MCPServerErrorEvent) *ServerErrorEvent {
	if event == nil {
		return nil
	}
	return &ServerErrorEvent{Reason: event.Reason, Message: event.Message, ObservedAt: event.ObservedAt}
}

func serverEgressInfo(server mcpv1alpha1.MCPServer) *ServerEgressInfo {
	egress := server.Spec.Egress
	if egress == nil {
		return nil
	}
	ports := append([]int32(nil), egress.Ports...)
	if len(ports) == 0 {
		ports = []int32{access.DefaultServerEgressPort}
	}
	return &ServerEgressInfo{
		Hosts:    append([]string(nil), egress.Hosts...),
		Ports:    ports,
		Approved: server.Annotations[access.EgressApprovedAnnotation] == "true",
	}
}

func serverRuntimeStatus(server mcpv1alpha1.MCPServer, status string) ServerRuntimeStatus {
	connectionState := "not_ready"
	if strings.EqualFold(strings.TrimSpace(status), "ready") {
		connectionState = "ready"
	}
	authSource := serverAuthMode(server.Spec)
	if authSource == "" {
		authSource = "none"
	}
	transport := "streamable-http"
	if strings.TrimSpace(PublicMCPEndpoint(server)) == "" {
		transport = "unknown"
	}
	lastError := serverErrorEvent(server.Status.LastError)
	if lastError != nil && connectionState == "ready" {
		// status.lastError outlives the failure. A Ready server (which also
		// requires an operator phase other than Error) has reconciled since.
		lastError.Resolved = true
		lastError.ResolvedAt = readyTransitionAfter(server.Status.Conditions, lastError.ObservedAt)
	}
	return ServerRuntimeStatus{
		Transport:       transport,
		ConnectionState: connectionState,
		AuthSource:      authSource,
		LastError:       lastError,
	}
}

// readyTransitionAfter returns the latest time a condition became True at or
// after the given time, or nil when none is recorded. It never invents a time.
func readyTransitionAfter(conditions []metav1.Condition, after metav1.Time) *metav1.Time {
	var latest *metav1.Time
	for i := range conditions {
		transition := conditions[i].LastTransitionTime
		if conditions[i].Status != metav1.ConditionTrue || transition.IsZero() || transition.Before(&after) {
			continue
		}
		if latest == nil || latest.Before(&transition) {
			latest = &transition
		}
	}
	return latest
}

func serverAuthMode(spec mcpv1alpha1.MCPServerSpec) string {
	if mcpv1alpha1.AuthUsesHeaderMode(spec.Auth) {
		return "header"
	}
	// A declared OAuth configuration can use the operator-defaulted issuer.
	// Gateway availability alone does not imply OAuth support.
	if spec.Auth != nil {
		return "oauth"
	}
	return ""
}

func headerAuthNames(auth *mcpv1alpha1.AuthConfig) []string {
	if !mcpv1alpha1.AuthUsesHeaderMode(auth) {
		return nil
	}
	names := make([]string, 0, len(auth.Headers))
	seen := make(map[string]struct{}, len(auth.Headers))
	for _, name := range auth.Headers {
		name = strings.TrimSpace(name)
		if identity.ValidateCredentialHeaderName(name) != nil {
			continue
		}
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		names = append(names, name)
	}
	if len(names) == 0 {
		return nil
	}
	return names
}

func headerAuthPresence(auth *mcpv1alpha1.AuthConfig) string {
	if !mcpv1alpha1.AuthUsesHeaderMode(auth) {
		return ""
	}
	presence, err := identity.NormalizeCredentialPresence(auth.CredentialPresence)
	if err != nil {
		return ""
	}
	return presence
}

func inventoryItemsOrEmpty(items []mcpv1alpha1.InventoryItem) []mcpv1alpha1.InventoryItem {
	if len(items) == 0 {
		return []mcpv1alpha1.InventoryItem{}
	}
	return items
}

// PublicMCPEndpoint returns the public MCP endpoint path or URL for a server.
// The operator publishes the canonical URL in status.url, derived with the
// same scheme, host, and path rules the ingress and gateway use; that value
// wins. The fallback covers servers the operator has not reconciled yet.
func PublicMCPEndpoint(mcpServer mcpv1alpha1.MCPServer) string {
	if published := strings.TrimSpace(mcpServer.Status.URL); published != "" {
		return published
	}
	path := strings.TrimSpace(mcpServer.EffectivePublicPath())
	if path == "" {
		path = "/" + mcpServer.Name + "/mcp"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	host := strings.TrimSpace(mcpServer.Spec.IngressHost)
	if host == "" {
		host = topology.ResolveMcpIngressHost()
	}
	if host == "" {
		return path
	}
	scheme := "https"
	if strings.HasPrefix(host, "localhost") || strings.HasPrefix(host, "127.0.0.1") {
		scheme = "http"
	}
	return scheme + "://" + strings.TrimRight(host, "/") + path
}
