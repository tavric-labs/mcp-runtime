package doctor

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"

	"mcp-runtime/internal/cli/core"
	"mcp-runtime/pkg/topology"
)

// Central routes.
//
// With the operator's MCP_CENTRAL_GATEWAY setting on, a server has no Ingress
// or IngressRoute in its own namespace. Its public route is one labelled
// Traefik IngressRoute in the platform namespace that points at the central
// gateway Service (internal/operator/central_route.go). Every check that looks
// for a server's route reads that object first and falls back to the
// per-server objects, which an install with the setting off still uses.
const (
	centralRouteResource             = "ingressroute.traefik.io"
	centralRouteLabel                = "mcpruntime.org/central-route"
	centralRouteServerNameLabel      = "mcpruntime.org/server-name"
	centralRouteServerNamespaceLabel = "mcpruntime.org/server-namespace"
	centralRouteServerUIDLabel       = "mcpruntime.org/server-uid"
	centralRouteReadyCondition       = "CentralRouteReady"
	centralRouteReasonDisabled       = "Disabled"

	centralGatewayHTTPPort     = 8092
	centralSPIFFEMiddleware    = "mcp-central-spiffe-identity"
	centralTraefikClientSecret = "mcp-central-gateway-traefik-client-mtls" // #nosec G101 -- Secret name, not a credential.

	// Labels of the operator's mcp-central-egress-<ns>-<name>-<hash> policies.
	centralEgressComponentLabel = "mcpruntime.org/component"
	centralEgressComponent      = "central-gateway-egress"
	traefikEgressComponent      = "traefik-egress"
	centralEgressServerLabel    = "mcpruntime.org/server"

	centralRoutesCheckName = "MCPServer central routes"
)

var (
	centralRouteHostPattern = regexp.MustCompile("Host\\(`([^`]+)`\\)")
	centralRoutePathPattern = regexp.MustCompile("PathPrefix\\(`([^`]+)`\\)")
)

// listDoctorCentralRoutes reads the central routes in the platform namespace
// that carry the given extra labels.
func listDoctorCentralRoutes(kubectl core.KubectlRunner, selectors ...string) ([]unstructured.Unstructured, error) {
	selector := strings.Join(append([]string{centralRouteLabel + "=true"}, selectors...), ",")
	return listDoctorObjects(kubectl, []string{"get", centralRouteResource, "-n", topology.PlatformNamespace, "-l", selector, "-o", "json"})
}

func listDoctorObjects(kubectl core.KubectlRunner, args []string) ([]unstructured.Unstructured, error) {
	raw, err := readKubectlOutput(kubectl, args)
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil, err
	}
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil, fmt.Errorf("cannot decode `kubectl %s` output", strings.Join(args[:2], " "))
	}
	objects := make([]unstructured.Unstructured, 0, len(list.Items))
	for _, item := range list.Items {
		objects = append(objects, unstructured.Unstructured{Object: item})
	}
	return objects, nil
}

// findDoctorCentralRoute returns the central route of namespace/name, or nil
// when the server has none (the central gateway is off, or the Traefik CRDs
// are not installed) and the caller should look for the per-server route. A
// central route whose server UID label differs from the live MCPServer was
// left by a deleted server of the same name: the central gateway has no entry
// for it, so it is an error, never a healthy route.
func findDoctorCentralRoute(kubectl core.KubectlRunner, namespace, name string) (*unstructured.Unstructured, error) {
	routes, err := listDoctorCentralRoutes(kubectl, centralRouteServerNameLabel+"="+name, centralRouteServerNamespaceLabel+"="+namespace)
	if err != nil || len(routes) == 0 {
		return nil, nil
	}
	uid, err := readKubectlOutput(kubectl, []string{"get", "mcpserver", name, "-n", namespace, "-o", "jsonpath={.metadata.uid}"})
	uid = strings.TrimSpace(uid)
	if err != nil || uid == "" {
		return nil, fmt.Errorf("central route %s/%s exists but the UID of MCPServer %s/%s cannot be read to confirm it serves this server", topology.PlatformNamespace, routes[0].GetName(), namespace, name)
	}
	for i := range routes {
		if routes[i].GetLabels()[centralRouteServerUIDLabel] == uid {
			return &routes[i], nil
		}
	}
	return nil, centralRouteUIDMismatch(&routes[0], namespace, name, uid)
}

func centralRouteUIDMismatch(route *unstructured.Unstructured, namespace, name, uid string) error {
	return fmt.Errorf("central route %s/%s serves MCPServer UID %s, but %s/%s now has UID %s: the route was left by a deleted server of the same name and the central gateway does not serve it",
		route.GetNamespace(), route.GetName(), displayUnset(route.GetLabels()[centralRouteServerUIDLabel]), namespace, name, uid)
}

// centralRouteBackendProblem reports why a central route does not send every
// rule to the central gateway Service, or "" when it does. With mtls it also
// requires the HTTPS hop through the shared ServersTransport and the shared
// verified-identity middleware.
func centralRouteBackendProblem(route *unstructured.Unstructured, mtls bool) string {
	rules, _, _ := unstructured.NestedSlice(route.Object, "spec", "routes")
	if len(rules) == 0 {
		return "has no rules"
	}
	for _, item := range rules {
		rule, _ := item.(map[string]any)
		services, _, _ := unstructured.NestedSlice(rule, "services")
		if len(services) == 0 {
			return fmt.Sprintf("does not point at Service %s:%d", centralGatewayDeployment, centralGatewayHTTPPort)
		}
		for _, item := range services {
			service, _ := item.(map[string]any)
			name, _ := service["name"].(string)
			// kubectl JSON decodes numbers as float64.
			if name != centralGatewayDeployment || fmt.Sprint(service["port"]) != fmt.Sprint(centralGatewayHTTPPort) {
				return fmt.Sprintf("does not point at Service %s:%d", centralGatewayDeployment, centralGatewayHTTPPort)
			}
			if !mtls {
				continue
			}
			if scheme, _ := service["scheme"].(string); scheme != "https" {
				return "does not reach the central gateway over HTTPS"
			}
			if transport, _ := service["serversTransport"].(string); transport != centralGatewayDeployment {
				return fmt.Sprintf("does not use ServersTransport %s", centralGatewayDeployment)
			}
		}
		if mtls && !centralRuleUsesIdentityMiddleware(rule) {
			return fmt.Sprintf("does not use Middleware %s", centralSPIFFEMiddleware)
		}
	}
	return ""
}

func centralRuleUsesIdentityMiddleware(rule map[string]any) bool {
	middlewares, _, _ := unstructured.NestedSlice(rule, "middlewares")
	for _, item := range middlewares {
		middleware, _ := item.(map[string]any)
		if name, _ := middleware["name"].(string); name == centralSPIFFEMiddleware {
			return true
		}
	}
	return false
}

// centralRouteUsesClientCertificates reports whether the route is the
// adapter-certificate shape (HTTPS hop to the gateway).
func centralRouteUsesClientCertificates(route *unstructured.Unstructured) bool {
	rules, _, _ := unstructured.NestedSlice(route.Object, "spec", "routes")
	for _, item := range rules {
		rule, _ := item.(map[string]any)
		if centralRuleUsesIdentityMiddleware(rule) {
			return true
		}
		services, _, _ := unstructured.NestedSlice(rule, "services")
		for _, item := range services {
			service, _ := item.(map[string]any)
			if scheme, _ := service["scheme"].(string); scheme == "https" {
				return true
			}
		}
	}
	return false
}

// resolveCentralRouteProbeTarget picks a central route of a server in
// namespace for the live route probe. Like the per-server lookup it skips
// doctor smoke servers; client-certificate routes are skipped as the
// per-server IngressRoutes are, because the probe has no client certificate.
// It returns an error for a route that belongs to another server UID.
func resolveCentralRouteProbeTarget(kubectl core.KubectlRunner, namespace string) (doctorIngressRoute, error) {
	routes, err := listDoctorCentralRoutes(kubectl, centralRouteServerNamespaceLabel+"="+namespace)
	if err != nil {
		return doctorIngressRoute{}, nil
	}
	for i := range routes {
		route := &routes[i]
		server := route.GetLabels()[centralRouteServerNameLabel]
		if server == "" || strings.HasPrefix(server, "doctor-smoke-") || centralRouteUsesClientCertificates(route) {
			continue
		}
		uid, err := readKubectlOutput(kubectl, []string{"get", "mcpserver", server, "-n", namespace, "-o", "jsonpath={.metadata.uid}"})
		uid = strings.TrimSpace(uid)
		if err != nil || uid == "" {
			return doctorIngressRoute{}, fmt.Errorf("central route %s/%s exists but MCPServer %s/%s cannot be read to confirm it serves this server", route.GetNamespace(), route.GetName(), namespace, server)
		}
		if route.GetLabels()[centralRouteServerUIDLabel] != uid {
			return doctorIngressRoute{}, centralRouteUIDMismatch(route, namespace, server, uid)
		}
		target := doctorIngressRoute{Name: route.GetName()}
		rules, _, _ := unstructured.NestedSlice(route.Object, "spec", "routes")
		if len(rules) > 0 {
			rule, _ := rules[0].(map[string]any)
			match, _ := rule["match"].(string)
			if found := centralRouteHostPattern.FindStringSubmatch(match); found != nil {
				target.Host = found[1]
			}
			if found := centralRoutePathPattern.FindStringSubmatch(match); found != nil {
				target.Path = found[1]
			}
		}
		_, target.TLS, _ = unstructured.NestedMap(route.Object, "spec", "tls")
		return target, nil
	}
	return doctorIngressRoute{}, nil
}

// checkMCPServerCentralRoutes inspects the routes of servers that go through
// the central gateway: the operator's CentralRouteReady condition, that each
// labelled route in the platform namespace belongs to a live server with the
// same UID and points at the central gateway, and that the gateway's egress
// to each such server is allowed where its egress is restricted. It replaces
// nothing for direct routing, which the Traefik egress check still covers.
func checkMCPServerCentralRoutes(kubectl core.KubectlRunner) DoctorCheck {
	raw, err := readKubectlOutput(kubectl, []string{"get", "mcpservers", "-A", "-o", "json"})
	if err != nil {
		return DoctorCheck{Name: centralRoutesCheckName, OK: true, Detail: "MCPServer CRD is not installed yet; no servers to check"}
	}
	var servers struct {
		Items []struct {
			Metadata struct {
				Namespace string `json:"namespace"`
				Name      string `json:"name"`
				UID       string `json:"uid"`
			} `json:"metadata"`
			Status struct {
				Conditions []struct {
					Type    string `json:"type"`
					Status  string `json:"status"`
					Reason  string `json:"reason"`
					Message string `json:"message"`
				} `json:"conditions"`
			} `json:"status"`
		} `json:"items"`
	}
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &servers); err != nil {
			return DoctorCheck{Name: centralRoutesCheckName, OK: false, Detail: fmt.Sprintf("failed parsing MCPServers: %v", err), Remedy: "rerun Doctor and inspect MCPServer JSON"}
		}
	}
	var failing []string
	uids := make(map[string]string, len(servers.Items))
	for _, server := range servers.Items {
		key := server.Metadata.Namespace + "/" + server.Metadata.Name
		uids[key] = server.Metadata.UID
		for _, condition := range server.Status.Conditions {
			if condition.Type == centralRouteReadyCondition && condition.Status == "False" && condition.Reason != centralRouteReasonDisabled {
				failing = append(failing, fmt.Sprintf("%s %s: %s", key, condition.Reason, condition.Message))
			}
		}
	}

	// A read error means the Traefik CRDs are absent: no central routes.
	routes, _ := listDoctorCentralRoutes(kubectl)
	var served []string
	for i := range routes {
		route := &routes[i]
		routeLabels := route.GetLabels()
		key := routeLabels[centralRouteServerNamespaceLabel] + "/" + routeLabels[centralRouteServerNameLabel]
		uid, exists := uids[key]
		switch {
		case !exists:
			failing = append(failing, fmt.Sprintf("central route %s/%s serves MCPServer %s, but %s no longer exists", route.GetNamespace(), route.GetName(), key, key))
		case uid != routeLabels[centralRouteServerUIDLabel]:
			failing = append(failing, centralRouteUIDMismatch(route, routeLabels[centralRouteServerNamespaceLabel], routeLabels[centralRouteServerNameLabel], uid).Error())
		default:
			if problem := centralRouteBackendProblem(route, centralRouteUsesClientCertificates(route)); problem != "" {
				failing = append(failing, fmt.Sprintf("central route %s/%s for %s %s", route.GetNamespace(), route.GetName(), key, problem))
				continue
			}
			served = append(served, key)
		}
	}
	if len(served) > 0 {
		missing, err := centralEgressMissing(kubectl, served)
		if err != nil {
			return DoctorCheck{Name: centralRoutesCheckName, OK: false, Detail: fmt.Sprintf("failed reading NetworkPolicies in %s: %v", topology.PlatformNamespace, err), Remedy: "check read access to NetworkPolicies in the platform namespace"}
		}
		for _, key := range missing {
			failing = append(failing, fmt.Sprintf("%s is routed through the central gateway, whose egress is restricted, but no mcp-central-egress-* NetworkPolicy in %s allows the gateway to reach it", key, topology.PlatformNamespace))
		}
	}
	if len(failing) > 0 {
		return DoctorCheck{
			Name:   centralRoutesCheckName,
			OK:     false,
			Detail: strings.Join(limitStrings(failing, 5), "; "),
			Remedy: fmt.Sprintf("inspect the operator logs and `kubectl -n %s get %s -l %s=true`; the operator rewrites central routes and their egress rules on reconcile and removes stale ones at startup. Check the central gateway with `kubectl -n %s get deploy/%s`", topology.PlatformNamespace, centralRouteResource, centralRouteLabel, topology.PlatformNamespace, centralGatewayDeployment),
		}
	}
	if len(routes) == 0 {
		return DoctorCheck{Name: centralRoutesCheckName, OK: true, Detail: fmt.Sprintf("%d MCPServer(s); no MCPServer is routed through the central gateway", len(servers.Items))}
	}
	return DoctorCheck{Name: centralRoutesCheckName, OK: true, Detail: fmt.Sprintf("%d MCPServer(s); %d central route(s) belong to live servers and point at the central gateway", len(servers.Items), len(routes))}
}

// centralEgressMissing returns the servers (namespace/name) without a central
// egress policy. As in the operator, no policy is expected while nothing else
// restricts the gateway's egress.
func centralEgressMissing(kubectl core.KubectlRunner, servers []string) ([]string, error) {
	policies, err := listDoctorObjects(kubectl, []string{"get", "networkpolicy", "-n", topology.PlatformNamespace, "-o", "json"})
	if err != nil {
		return nil, err
	}
	restricted := false
	allowed := map[string]bool{}
	gatewayPod := labels.Set{"app": centralGatewayDeployment}
	for i := range policies {
		policy := &policies[i]
		policyLabels := policy.GetLabels()
		switch policyLabels[centralEgressComponentLabel] {
		case centralEgressComponent:
			allowed[policyLabels[centralRouteServerNamespaceLabel]+"/"+policyLabels[centralEgressServerLabel]] = true
			continue
		case traefikEgressComponent:
			continue
		}
		if networkPolicyIsolatesEgressOf(policy, gatewayPod) {
			restricted = true
		}
	}
	if !restricted {
		return nil, nil
	}
	var missing []string
	for _, server := range servers {
		if !allowed[server] {
			missing = append(missing, server)
		}
	}
	return missing, nil
}

func networkPolicyIsolatesEgressOf(policy *unstructured.Unstructured, pod labels.Set) bool {
	policyTypes, _, _ := unstructured.NestedStringSlice(policy.Object, "spec", "policyTypes")
	if len(policyTypes) == 0 {
		// The API server defaults policyTypes; Egress is implied only when
		// egress rules are present.
		egress, _, _ := unstructured.NestedSlice(policy.Object, "spec", "egress")
		if len(egress) == 0 {
			return false
		}
	} else if !slices.Contains(policyTypes, "Egress") {
		return false
	}
	raw, _, _ := unstructured.NestedMap(policy.Object, "spec", "podSelector")
	data, err := json.Marshal(raw)
	if err != nil {
		return false
	}
	var podSelector metav1.LabelSelector
	if err := json.Unmarshal(data, &podSelector); err != nil {
		return false
	}
	selector, err := metav1.LabelSelectorAsSelector(&podSelector)
	return err == nil && selector.Matches(pod)
}
