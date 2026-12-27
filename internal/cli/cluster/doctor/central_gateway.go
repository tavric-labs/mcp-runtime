package doctor

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"mcp-runtime/internal/cli/core"
)

const (
	centralGatewayDeployment = "mcp-central-gateway"
	centralGatewayContainer  = "central-gateway"
)

// checkPlatformCentralGatewayReadiness reports on the Deployment every
// MCPServer route passes through. It reads the Deployment only: the gateway's
// NetworkPolicy admits Traefik, Prometheus and the operator, so a doctor probe
// pod cannot reach /ready, which the kubelet readiness probe already reflects.
func checkPlatformCentralGatewayReadiness(kubectl core.KubectlRunner) DoctorCheck {
	const checkName = "central MCP gateway readiness"
	namespace := componentNamespace(centralGatewayDeployment)
	if _, err := readKubectlOutput(kubectl, []string{"get", "namespace", namespace, "-o", "jsonpath={.metadata.name}"}); err != nil {
		return DoctorCheck{Name: checkName, OK: true, Detail: fmt.Sprintf("namespace %s not found; skipping central gateway check", namespace)}
	}
	raw, err := readKubectlOutput(kubectl, []string{"get", "deployment", centralGatewayDeployment, "-n", namespace, "-o", "json"})
	if err != nil || strings.TrimSpace(raw) == "" {
		return DoctorCheck{
			Name:   checkName,
			OK:     false,
			Detail: fmt.Sprintf("deployment %s not found in %s", centralGatewayDeployment, namespace),
			Remedy: "run `mcp-runtime setup` from this release to deploy the central MCP gateway; `mcp-runtime update` does not create it",
		}
	}
	var deployment struct {
		Spec struct {
			Replicas *int `json:"replicas"`
			Template struct {
				Spec struct {
					Containers []doctorContainer `json:"containers"`
				} `json:"spec"`
			} `json:"template"`
		} `json:"spec"`
		Status struct {
			ReadyReplicas int `json:"readyReplicas"`
		} `json:"status"`
	}
	if err := json.Unmarshal([]byte(raw), &deployment); err != nil {
		return DoctorCheck{Name: checkName, OK: false, Detail: fmt.Sprintf("failed parsing %s deployment: %v", centralGatewayDeployment, err), Remedy: fmt.Sprintf("inspect `kubectl -n %s get deploy/%s -o yaml`", namespace, centralGatewayDeployment)}
	}
	replicas := 1 // the Kubernetes default when spec.replicas is omitted
	if deployment.Spec.Replicas != nil {
		replicas = *deployment.Spec.Replicas
	}
	pair := fmt.Sprintf("%d/%d", deployment.Status.ReadyReplicas, replicas)
	if replicas == 0 || deployment.Status.ReadyReplicas < replicas {
		return DoctorCheck{
			Name:   checkName,
			OK:     false,
			Detail: fmt.Sprintf("%s replicas ready; MCP server traffic routed through the gateway is degraded or unavailable", pair),
			Remedy: fmt.Sprintf("inspect `kubectl -n %s get pods -l app=%s` and the pod logs; a pod that never becomes ready has not loaded its route table", namespace, centralGatewayDeployment),
		}
	}
	replicaCount := ""
	for _, container := range deployment.Spec.Template.Spec.Containers {
		if container.Name == centralGatewayContainer {
			replicaCount = envValue(container.Env, "REPLICA_COUNT")
		}
	}
	if replicaCount != strconv.Itoa(replicas) {
		return DoctorCheck{
			Name:   checkName,
			OK:     false,
			Detail: fmt.Sprintf("REPLICA_COUNT=%s but the deployment runs %d replicas: each replica enforces the tenant limits divided by REPLICA_COUNT, so the effective limits differ from the configured ones", displayUnset(replicaCount), replicas),
			Remedy: fmt.Sprintf("set REPLICA_COUNT to the replica count, for example `kubectl -n %s set env deploy/%s REPLICA_COUNT=%d`, or rerun setup to restore the release values", namespace, centralGatewayDeployment, replicas),
		}
	}
	return DoctorCheck{Name: checkName, OK: true, Detail: fmt.Sprintf("%s replicas ready; REPLICA_COUNT matches", pair)}
}
