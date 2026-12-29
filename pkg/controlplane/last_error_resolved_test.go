package controlplane

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
)

// The operator keeps status.lastError after recovery. The API must say whether
// that error is current, so a healthy server is not read as failing.
func TestRuntimeStatusMarksLastErrorResolvedOnceServerIsReady(t *testing.T) {
	observed := metav1.NewTime(time.Date(2026, 12, 28, 6, 0, 0, 0, time.UTC))
	recovered := metav1.NewTime(time.Date(2026, 12, 28, 6, 4, 0, 0, time.UTC))
	earlier := metav1.NewTime(time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC))
	server := func(phase string, conditions ...metav1.Condition) mcpv1alpha1.MCPServer {
		return mcpv1alpha1.MCPServer{
			ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "mcp-team-a"},
			Status: mcpv1alpha1.MCPServerStatus{
				Phase:      phase,
				Conditions: conditions,
				LastError: &mcpv1alpha1.MCPServerErrorEvent{
					Reason: "DeploymentNotReady", Message: "Deployment is not ready; container=server reason=ContainerCreating", ObservedAt: observed,
				},
			},
		}
	}
	ready := ServerDeploymentStatus{Ready: "1/1", Status: "Ready"}

	t.Run("ready server reports the recovery time", func(t *testing.T) {
		info := ServerInfoFromMCPServer(server("Ready",
			metav1.Condition{Type: "ServiceReady", Status: metav1.ConditionTrue, LastTransitionTime: earlier},
			metav1.Condition{Type: "DeploymentReady", Status: metav1.ConditionTrue, LastTransitionTime: recovered},
			metav1.Condition{Type: "CanaryReady", Status: metav1.ConditionFalse, LastTransitionTime: metav1.NewTime(recovered.Add(time.Hour))},
		), ready)
		lastError := info.RuntimeStatus.LastError
		if lastError == nil || lastError.Reason != "DeploymentNotReady" || !lastError.ObservedAt.Equal(&observed) {
			t.Fatalf("the historical error must stay inspectable: %#v", lastError)
		}
		if !lastError.Resolved || lastError.ResolvedAt == nil || !lastError.ResolvedAt.Equal(&recovered) {
			t.Fatalf("last error = %#v, want resolved at %s", lastError, recovered.UTC())
		}
		encoded, err := json.Marshal(info.RuntimeStatus)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`"resolved":true`, `"resolved_at":"2026-12-28T06:04:00Z"`} {
			if !strings.Contains(string(encoded), want) {
				t.Fatalf("runtime_status JSON %s is missing %s", encoded, want)
			}
		}
	})

	t.Run("ready server without a later transition is resolved without a time", func(t *testing.T) {
		info := ServerInfoFromMCPServer(server("Ready",
			metav1.Condition{Type: "DeploymentReady", Status: metav1.ConditionTrue, LastTransitionTime: earlier},
		), ready)
		lastError := info.RuntimeStatus.LastError
		if lastError == nil || !lastError.Resolved || lastError.ResolvedAt != nil {
			t.Fatalf("last error = %#v, want resolved with no invented time", lastError)
		}
	})

	for name, tc := range map[string]struct {
		phase      string
		deployment ServerDeploymentStatus
	}{
		"deployment not ready": {phase: "Pending", deployment: ServerDeploymentStatus{Ready: "0/1", Status: "Pending"}},
		"operator phase Error": {phase: "Error", deployment: ready},
	} {
		t.Run(name+" keeps the error current", func(t *testing.T) {
			info := ServerInfoFromMCPServer(server(tc.phase,
				metav1.Condition{Type: "ServiceReady", Status: metav1.ConditionTrue, LastTransitionTime: recovered},
			), tc.deployment)
			lastError := info.RuntimeStatus.LastError
			if lastError == nil || lastError.Resolved || lastError.ResolvedAt != nil {
				t.Fatalf("last error = %#v, want unresolved", lastError)
			}
			encoded, _ := json.Marshal(info.RuntimeStatus)
			if strings.Contains(string(encoded), "resolved") {
				t.Fatalf("an unresolved error must not carry resolved fields: %s", encoded)
			}
		})
	}
}
