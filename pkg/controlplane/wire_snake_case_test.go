package controlplane

import (
	"encoding/json"
	"regexp"
	"sort"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
)

var camelKey = regexp.MustCompile(`[a-z][A-Z]`)

// camelCaseKeys walks decoded JSON and returns every object key that is not
// snake_case. Keys under dataKeys hold caller data (label names), not fields.
func camelCaseKeys(v any, path string, dataKeys map[string]bool, out *[]string) {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			if camelKey.MatchString(k) {
				*out = append(*out, path+"."+k)
			}
			if dataKeys[k] {
				continue
			}
			camelCaseKeys(child, path+"."+k, dataKeys, out)
		}
	case []any:
		for _, child := range t {
			camelCaseKeys(child, path+"[]", dataKeys, out)
		}
	}
}

// The server summary is an API response, so every field is snake_case even
// though it is projected from camelCase Kubernetes types.
func TestServerInfoWireFormatIsSnakeCase(t *testing.T) {
	now := metav1.NewTime(time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC))
	server := mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "mcp-servers-org", UID: "u1", Generation: 2, CreationTimestamp: now, Labels: map[string]string{"mcpruntime.org/scope": "org"}},
		Spec: mcpv1alpha1.MCPServerSpec{
			Image: "org/demo", ImageTag: "v1", ServicePort: 80, Description: "d",
			Tools:   []mcpv1alpha1.ToolConfig{{Name: "echo", RequiredTrust: "low", SideEffect: "read", RiskLevel: "low", Labels: map[string]string{"teamOwner": "x"}}},
			Prompts: []mcpv1alpha1.InventoryItem{{Name: "p"}},
		},
		Status: mcpv1alpha1.MCPServerStatus{
			Phase: "Ready", Message: "ok",
			Conditions: []metav1.Condition{{Type: "DeploymentReady", Status: metav1.ConditionTrue, ObservedGeneration: 2, LastTransitionTime: now, Reason: "Ready", Message: "ok"}},
			LastError:  &mcpv1alpha1.MCPServerErrorEvent{Reason: "ReconcileError", Message: "boom", ObservedAt: now},
		},
	}
	info := ServerInfoFromMCPServer(server, ServerDeploymentStatus{Ready: "1/1", Status: "Ready"})
	info.RuntimeStatus.LastSession = &ServerLastSession{ID: "s", UsedAt: "2026-12-27T10:00:00Z", ToolName: "echo"}
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	var bad []string
	camelCaseKeys(decoded, "server", map[string]bool{"labels": true}, &bad)
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Fatalf("camelCase keys in server summary: %v\n%s", bad, raw)
	}
	// The values must survive the projection, not just the key names.
	var got struct {
		ImageTag   string                                                  `json:"image_tag"`
		Tools      []struct{ RequiredTrust, SideEffect, RiskLevel string } `json:"-"`
		Conditions []struct {
			ObservedGeneration int64  `json:"observed_generation"`
			LastTransitionTime string `json:"last_transition_time"`
		} `json:"conditions"`
		RuntimeStatus struct {
			LastError struct {
				ObservedAt string `json:"observed_at"`
			} `json:"last_error"`
			LastSession struct {
				ToolName string `json:"tool_name"`
			} `json:"last_session"`
		} `json:"runtime_status"`
		ToolsRaw []struct {
			RequiredTrust string `json:"required_trust"`
			SideEffect    string `json:"side_effect"`
			RiskLevel     string `json:"risk_level"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.ImageTag != "v1" || len(got.ToolsRaw) != 1 || got.ToolsRaw[0].RequiredTrust != "low" || got.ToolsRaw[0].SideEffect != "read" || got.ToolsRaw[0].RiskLevel != "low" {
		t.Errorf("tool/image values lost: %s", raw)
	}
	if len(got.Conditions) != 1 || got.Conditions[0].ObservedGeneration != 2 || got.Conditions[0].LastTransitionTime != "2026-12-27T10:00:00Z" {
		t.Errorf("condition values lost: %s", raw)
	}
	if got.RuntimeStatus.LastError.ObservedAt != "2026-12-27T10:00:00Z" || got.RuntimeStatus.LastSession.ToolName != "echo" {
		t.Errorf("runtime status values lost: %s", raw)
	}
}
