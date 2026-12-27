package manifest_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The operator lists Pods through the manager's cached client
// (internal/operator/deployment_diagnostics.go). A cached client serves a List
// from an informer, which needs both list and watch. With list only, the Pod
// informer fails with "pods is forbidden ... cannot watch resource" and never
// syncs, so MCPServer reconciles stall and servers report ready=0/0.
func TestOperatorClusterRoleCanListAndWatchPods(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "rbac", "role.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var role struct {
		Rules []struct {
			APIGroups []string `yaml:"apiGroups"`
			Resources []string `yaml:"resources"`
			Verbs     []string `yaml:"verbs"`
		} `yaml:"rules"`
	}
	if err := yaml.Unmarshal(raw, &role); err != nil {
		t.Fatalf("parse operator ClusterRole: %v", err)
	}
	verbs := map[string]bool{}
	for _, rule := range role.Rules {
		coreGroup := false
		for _, group := range rule.APIGroups {
			coreGroup = coreGroup || group == ""
		}
		for _, resource := range rule.Resources {
			if coreGroup && resource == "pods" {
				for _, verb := range rule.Verbs {
					verbs[verb] = true
				}
			}
		}
	}
	for _, want := range []string{"list", "watch"} {
		if !verbs[want] {
			t.Errorf("operator ClusterRole must allow %q on pods (cached client informer); has %v", want, verbs)
		}
	}
}

// config/rbac/role.yaml is generated from the kubebuilder markers, so the marker
// must carry the same verbs or the next `make manifests` silently drops them.
func TestOperatorPodsRBACMarkerMatchesClusterRole(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "operator", "controller.go"))
	if err != nil {
		t.Fatal(err)
	}
	marker := regexp.MustCompile(`(?m)^//\+kubebuilder:rbac:groups="",resources=pods,verbs=([a-z;]+)$`).FindStringSubmatch(string(raw))
	if marker == nil {
		t.Fatal("pods kubebuilder:rbac marker not found in internal/operator/controller.go")
	}
	have := strings.Split(marker[1], ";")
	for _, want := range []string{"list", "watch"} {
		found := false
		for _, verb := range have {
			found = found || verb == want
		}
		if !found {
			t.Errorf("pods kubebuilder:rbac marker must include %q; has %v", want, have)
		}
	}
}

// With MCP_CENTRAL_GATEWAY on, the operator writes the route table ConfigMap in
// the platform namespace, stamps the revision on the gateway pods and applies
// the central IngressRoute with Server-Side Apply. All of that must be in the
// cluster-bound role: the platform namespace has no namespace-local binding.
func TestOperatorClusterRoleCoversCentralGateway(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "rbac", "role.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var role struct {
		Rules []struct {
			APIGroups []string `yaml:"apiGroups"`
			Resources []string `yaml:"resources"`
			Verbs     []string `yaml:"verbs"`
		} `yaml:"rules"`
	}
	if err := yaml.Unmarshal(raw, &role); err != nil {
		t.Fatalf("parse operator ClusterRole: %v", err)
	}
	granted := map[string]map[string]bool{}
	for _, rule := range role.Rules {
		for _, group := range rule.APIGroups {
			for _, resource := range rule.Resources {
				key := group + "/" + resource
				if granted[key] == nil {
					granted[key] = map[string]bool{}
				}
				for _, verb := range rule.Verbs {
					granted[key][verb] = true
				}
			}
		}
	}
	for resource, verbs := range map[string][]string{
		"/configmaps":                          {"get", "list", "watch", "create", "update"},
		"/pods":                                {"list", "patch"},
		"traefik.io/ingressroutes":             {"get", "list", "create", "patch", "delete"},
		"traefik.io/middlewares":               {"create", "patch"},
		"traefik.io/serverstransports":         {"create", "patch"},
		"traefik.io/tlsoptions":                {"create", "patch"},
		"networking.k8s.io/networkpolicies":    {"get", "list", "watch", "create", "update", "delete"},
		"networking.k8s.io/ingresses":          {"get", "delete"},
		"mcpruntime.org/mcpservers":            {"list"},
		"mcpruntime.org/mcpservers/status":     {"update"},
		"apps/deployments":                     {"get"},
		"cert-manager.io/certificates":         {"get"},
		"discovery.k8s.io/endpointslices":      {"list"},
		"networking.k8s.io/ingressclasses":     {"get"},
		"coordination.k8s.io/leases":           {"get"},
		"mcpruntime.org/mcpaccessgrants":       {"list"},
		"mcpruntime.org/mcpservers/finalizers": {"update"},
	} {
		for _, verb := range verbs {
			if !granted[resource][verb] {
				t.Errorf("operator ClusterRole must allow %q on %s; has %v", verb, resource, granted[resource])
			}
		}
	}
}

// The serving gate reads GET /routes/status from every central gateway pod.
// The operator runs under default-deny egress, so the rule must name exactly
// that peer and port.
func TestOperatorEgressReachesCentralGatewayStatusPort(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "manager", "networkpolicy.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	type peer struct {
		NamespaceSelector struct {
			MatchLabels map[string]string `yaml:"matchLabels"`
		} `yaml:"namespaceSelector"`
		PodSelector struct {
			MatchLabels map[string]string `yaml:"matchLabels"`
		} `yaml:"podSelector"`
	}
	type policy struct {
		Metadata struct {
			Name string `yaml:"name"`
		} `yaml:"metadata"`
		Spec struct {
			PodSelector struct {
				MatchLabels map[string]string `yaml:"matchLabels"`
			} `yaml:"podSelector"`
			Egress []struct {
				To    []peer `yaml:"to"`
				Ports []struct {
					Protocol string `yaml:"protocol"`
					Port     int    `yaml:"port"`
				} `yaml:"ports"`
			} `yaml:"egress"`
		} `yaml:"spec"`
	}
	found := false
	for _, document := range strings.Split(string(raw), "\n---") {
		var parsed policy
		if err := yaml.Unmarshal([]byte(document), &parsed); err != nil {
			t.Fatalf("parse operator NetworkPolicy: %v", err)
		}
		if parsed.Metadata.Name != "mcp-runtime-allow-egress" {
			continue
		}
		if parsed.Spec.PodSelector.MatchLabels["control-plane"] != "controller-manager" {
			t.Fatalf("egress policy must select the operator pods, got %v", parsed.Spec.PodSelector.MatchLabels)
		}
		for _, rule := range parsed.Spec.Egress {
			for _, port := range rule.Ports {
				if port.Port != 9104 {
					continue
				}
				if len(rule.Ports) != 1 || port.Protocol != "TCP" || len(rule.To) != 1 ||
					rule.To[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "mcp-platform" ||
					rule.To[0].PodSelector.MatchLabels["app"] != "mcp-central-gateway" {
					t.Fatalf("the 9104 rule must allow only TCP to app=mcp-central-gateway in mcp-platform, got %+v", rule)
				}
				found = true
			}
		}
	}
	if !found {
		t.Fatal("operator egress must allow TCP 9104 to the central gateway pods, or the serving gate never passes")
	}
}
