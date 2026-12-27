package server

import (
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"mcp-runtime/internal/cli/platformapi"
)

// When pods are ready but the Ingress never publishes a load-balancer address
// (any local or NodePort cluster in strict mode), the timeout error must say
// what is actually blocking and how to proceed, not just "PartiallyReady".
func TestDeployTimeoutHintExplainsStrictIngressReadiness(t *testing.T) {
	server := platformapi.ServerListItem{
		Name: "demo", Status: "PartiallyReady", Ready: "1/1",
		Conditions: []platformapi.ServerCondition{
			{Type: "DeploymentReady", Status: metav1.ConditionTrue},
			{Type: "IngressReady", Status: metav1.ConditionFalse, Reason: "PartiallyReady"},
		},
	}
	hint := deployTimeoutHint(server)
	for _, want := range []string{"IngressReady", "load-balancer", "MCP_INGRESS_READINESS_MODE=permissive"} {
		if !strings.Contains(hint, want) {
			t.Errorf("hint %q should mention %q", hint, want)
		}
	}
}

func TestDeployTimeoutHintSilentWhenIngressIsNotTheBlocker(t *testing.T) {
	server := platformapi.ServerListItem{
		Name: "demo", Status: "Pending", Ready: "0/1",
		Conditions: []platformapi.ServerCondition{
			{Type: "DeploymentReady", Status: metav1.ConditionFalse},
			{Type: "IngressReady", Status: metav1.ConditionTrue},
		},
	}
	if hint := deployTimeoutHint(server); hint != "" {
		t.Errorf("unexpected hint when ingress is ready: %q", hint)
	}
}
