package doctor

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"mcp-runtime/internal/cli/core"
)

func centralGatewayDeploymentJSON(replicas, ready int, replicaCount string) string {
	env := ""
	if replicaCount != "" {
		env = fmt.Sprintf(`{"name":"REPLICA_COUNT","value":%q}`, replicaCount)
	}
	return fmt.Sprintf(`{"spec":{"replicas":%d,"template":{"spec":{"containers":[{"name":"central-gateway","env":[%s]}]}}},"status":{"readyReplicas":%d}}`, replicas, env, ready)
}

func TestCentralGatewayReadiness(t *testing.T) {
	tests := []struct {
		name            string
		namespaceErr    error
		deployment      string
		deploymentErr   error
		wantOK          bool
		wantDetail      string
		wantRemedy      string
		wantNoInspected bool
	}{
		{name: "healthy", deployment: centralGatewayDeploymentJSON(2, 2, "2"), wantOK: true, wantDetail: "2/2 replicas ready"},
		{name: "platform not installed", namespaceErr: errors.New("not found"), wantOK: true, wantDetail: "skipping", wantNoInspected: true},
		{name: "not deployed", deploymentErr: errors.New(`deployments.apps "mcp-central-gateway" not found`), wantDetail: "not found", wantRemedy: "mcp-runtime setup"},
		{name: "replica down", deployment: centralGatewayDeploymentJSON(2, 1, "2"), wantDetail: "1/2 replicas ready", wantRemedy: "app=mcp-central-gateway"},
		{name: "scaled to zero", deployment: centralGatewayDeploymentJSON(0, 0, "2"), wantDetail: "0/0 replicas ready", wantRemedy: "app=mcp-central-gateway"},
		// Scaling the Deployment without REPLICA_COUNT multiplies every
		// tenant's effective limit; kubectl scale does not touch env.
		{name: "replica count drift", deployment: centralGatewayDeploymentJSON(4, 4, "2"), wantDetail: "REPLICA_COUNT=2", wantRemedy: "REPLICA_COUNT"},
		{name: "replica count unset", deployment: centralGatewayDeploymentJSON(2, 2, ""), wantDetail: "REPLICA_COUNT", wantRemedy: "REPLICA_COUNT"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inspected := false
			mock := &core.MockExecutor{CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
				args := strings.Join(spec.Args, " ")
				switch {
				case strings.Contains(args, "get namespace mcp-platform "):
					return &core.MockCommand{OutputData: []byte("mcp-platform"), OutputErr: tt.namespaceErr}
				case strings.Contains(args, "get deployment mcp-central-gateway -n mcp-platform "):
					inspected = true
					return &core.MockCommand{OutputData: []byte(tt.deployment), OutputErr: tt.deploymentErr}
				default:
					t.Fatalf("unexpected kubectl command: %s", args)
					return &core.MockCommand{}
				}
			}}
			check := checkPlatformCentralGatewayReadiness(core.NewTestKubectlClient(mock))
			if check.OK != tt.wantOK || !strings.Contains(check.Detail, tt.wantDetail) || !strings.Contains(check.Remedy, tt.wantRemedy) {
				t.Fatalf("check = %+v", check)
			}
			if inspected == tt.wantNoInspected {
				t.Fatalf("deployment inspected = %t", inspected)
			}
		})
	}
}

func TestDoctorRunsCentralGatewayReadiness(t *testing.T) {
	for _, spec := range doctorCheckSpecs(core.NewTestKubectlClient(&core.MockExecutor{}), DistroGeneric) {
		if spec.Name == "central MCP gateway readiness" {
			return
		}
	}
	t.Fatal("cluster doctor does not check the central MCP gateway")
}
