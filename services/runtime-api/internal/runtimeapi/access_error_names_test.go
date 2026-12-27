package runtimeapi

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The validators are shared with manifests, so their messages use manifest
// names. An API caller sent snake_case and must be told about snake_case.
func TestAPIFieldNames(t *testing.T) {
	for in, want := range map[string]string{
		"serverRef.name is required": "server_ref.name is required",
		"one of subject.humanID, subject.agentID, or subject.teamID is required": "one of subject.human_id, subject.agent_id, or subject.team_id is required",
		"toolRules[0].requiredTrust must be low, medium, or high":                "tool_rules[0].required_trust must be low, medium, or high",
		"allowedSideEffects[1] is a duplicate":                                   "allowed_side_effects[1] is a duplicate",
		"primitiveRules[2].pattern is required":                                  "primitive_rules[2].pattern is required",
		"expiresAt is required for cross-team grants":                            "expires_at is required for cross-team grants",
		"grantName does not identify an active grant in this namespace":          "grant_name does not identify an active grant in this namespace",
		`unknown serverRef: MCPServer "demo" not found in namespace "ns"`:        `unknown server_ref: MCPServer "demo" not found in namespace "ns"`,
		"consentedTrust must be low, medium, or high":                            "consented_trust must be low, medium, or high",
		`server "myexpiresAtserver" is retiring`:                                 `server "myexpiresAtserver" is retiring`,
		"forbidden":                                                              "forbidden",
	} {
		if got := apiFieldNames(in); got != want {
			t.Errorf("apiFieldNames(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAccessApplyErrorsUseAPIFieldNames(t *testing.T) {
	server := &RuntimeServer{accessMgr: newTestAccessManager(t)}
	recorder := httptest.NewRecorder()
	body := `{"name":"g","namespace":"mcp-servers-org","server_ref":{"name":"definitely-missing","namespace":"mcp-servers-org"},"subject":{"human_id":"u"},"allowed_side_effects":["read"],"max_trust":"low"}`
	server.Access().handleRuntimeGrantApply(recorder, httptest.NewRequest(http.MethodPost, "/api/runtime/grants", bytes.NewReader([]byte(body))))
	if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), "unknown server_ref") || strings.Contains(recorder.Body.String(), "serverRef") {
		t.Fatalf("status=%d body=%s, want 400 naming server_ref", recorder.Code, recorder.Body.String())
	}
}
