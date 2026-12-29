package doctor

import (
	"encoding/json"
	"fmt"

	"mcp-runtime/internal/cli/core"
)

const runtimeAPIIngressEgressCheckName = "runtime API ingress controller egress"

// runtimeAPIIngressEgressPolicies are the release-delivered policy for the
// supported Traefik placements and the setup-owned one for any other identity.
var runtimeAPIIngressEgressPolicies = []string{"mcp-runtime-api-ingress-egress", "mcp-runtime-api-ingress-controller-egress"}

// checkRuntimeAPIIngressControllerEgress catches an install whose runtime-api
// egress predates the ingress controller rule. Live inventory is read through
// each server's public URL; where that host resolves in-cluster to the ingress
// controller, a CNI that applies policy after Service DNAT drops the probe and
// every server reports live_inventory_reason "unreachable". It checks that a
// rule exists, not that it selects the live Traefik pods.
func checkRuntimeAPIIngressControllerEgress(kubectl core.KubectlRunner) DoctorCheck {
	namespace := componentNamespace("runtime-api")
	if _, err := readKubectlOutput(kubectl, []string{"get", "namespace", namespace, "-o", "jsonpath={.metadata.name}"}); err != nil {
		return DoctorCheck{Name: runtimeAPIIngressEgressCheckName, OK: true, Detail: fmt.Sprintf("namespace %s not found; skipping runtime API ingress controller egress check", namespace)}
	}
	for _, name := range runtimeAPIIngressEgressPolicies {
		raw, err := readNetworkPolicyJSON(kubectl, namespace, name)
		if isKubectlNotFound(err) {
			continue
		}
		if err != nil {
			return DoctorCheck{Name: runtimeAPIIngressEgressCheckName, OK: false, Detail: fmt.Sprintf("failed reading networkpolicy %s/%s: %v", namespace, name, err), Remedy: "check Kubernetes API access and RBAC for reading NetworkPolicies in " + namespace}
		}
		if egressPolicyAllowsPods(raw) {
			return DoctorCheck{Name: runtimeAPIIngressEgressCheckName, OK: true, Detail: fmt.Sprintf("networkpolicy %s/%s allows runtime API live inventory probes to reach ingress controller pods", namespace, name)}
		}
	}
	return DoctorCheck{
		Name:   runtimeAPIIngressEgressCheckName,
		OK:     false,
		Detail: "no runtime API NetworkPolicy allows egress to the ingress controller pods; where the MCP host resolves in-cluster to the ingress controller, live inventory probes are dropped and servers report live_inventory_reason \"unreachable\"",
		Remedy: "run `mcp-runtime update` to a release that ships mcp-runtime-api-ingress-egress, or rerun `mcp-runtime setup` with the install's existing options if Traefik runs outside the traefik and kube-system namespaces or serves TLS on a port other than 8443",
	}
}

func egressPolicyAllowsPods(raw string) bool {
	var policy struct {
		Spec struct {
			Egress []struct {
				To []struct {
					PodSelector *json.RawMessage `json:"podSelector"`
				} `json:"to"`
				Ports []json.RawMessage `json:"ports"`
			} `json:"egress"`
		} `json:"spec"`
	}
	if err := json.Unmarshal([]byte(raw), &policy); err != nil {
		return false
	}
	for _, rule := range policy.Spec.Egress {
		for _, peer := range rule.To {
			if peer.PodSelector != nil && len(rule.Ports) > 0 {
				return true
			}
		}
	}
	return false
}
