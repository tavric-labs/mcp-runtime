package access

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"
)

var camelCaseWireKey = regexp.MustCompile(`"[a-z0-9]+[A-Z][A-Za-z0-9]*":`)

func wireTime() *Time {
	t := NewTime(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	return &t
}

// API bodies for grants and sessions are snake_case. The manifest types
// (MCPAccessGrantSpec, MCPAgentSessionSpec, SubjectRef, ToolRule) keep their
// Kubernetes names, so these four types translate at the API boundary.
func TestAccessAPIBodiesAreSnakeCaseAndRoundTrip(t *testing.T) {
	mode, disabled, revoked := GrantModeEnforce, true, true
	subject := SubjectRef{HumanID: "h", AgentID: "a", TeamID: "t"}
	server := ServerReference{Name: "srv", Namespace: "ns"}
	rules := []ToolRule{{Name: "echo", Decision: "allow", RequiredTrust: "low"}}
	primitives := []PrimitiveRule{{Kind: "resource", Pattern: "docs/*", Decision: "allow"}}
	values := []any{
		&GrantApplyRequest{Mode: &mode, Name: "g", Namespace: "ns", ServerRef: server, Subject: subject, MaxTrust: "medium", AllowedSideEffects: []ToolSideEffect{"read"}, PolicyVersion: "v1", Disabled: &disabled, ExpiresAt: wireTime(), ToolRules: rules, PrimitiveRules: primitives},
		&SessionApplyRequest{Name: "s", Namespace: "ns", ServerRef: server, Subject: subject, ConsentedTrust: "low", ExpiresAt: wireTime(), Revoked: &revoked, PolicyVersion: "v1", GrantName: "g", GrantNamespace: "ns"},
		&GrantSummary{Mode: mode, Name: "g", Namespace: "ns", ServerRef: server, Subject: subject, MaxTrust: "medium", AllowedSideEffects: []ToolSideEffect{"read"}, ExpiresAt: wireTime(), Disabled: true, CreatedAt: "2030-01-01T00:00:00Z", PolicyVersion: "v1", ToolRules: rules},
		&SessionSummary{Name: "s", Namespace: "ns", ServerRef: server, Subject: subject, ConsentedTrust: "low", Revoked: true, ExpiresAt: wireTime(), CreatedAt: "2030-01-01T00:00:00Z", PolicyVersion: "v1", ServerUID: "u", GrantName: "g", GrantNamespace: "ns", RevokedAt: "2030-01-01T00:00:00Z", RevocationCause: "manual"},
	}
	for _, value := range values {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if key := camelCaseWireKey.Find(raw); key != nil {
			t.Errorf("%T has camelCase key %s in %s", value, key, raw)
		}
		var got any
		switch value.(type) {
		case *GrantApplyRequest:
			got = &GrantApplyRequest{}
		case *SessionApplyRequest:
			got = &SessionApplyRequest{}
		case *GrantSummary:
			got = &GrantSummary{}
		case *SessionSummary:
			got = &SessionSummary{}
		}
		if err := json.Unmarshal(raw, got); err != nil {
			t.Fatalf("%T: %v", value, err)
		}
		// Times parse into the local zone, so compare what goes back on the wire.
		again, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if string(again) != string(raw) {
			t.Errorf("%T did not round trip:\n got  %s\n want %s", value, again, raw)
		}
	}
	raw, _ := json.Marshal(values[0])
	for _, want := range []string{`"server_ref":`, `"subject":{"human_id":"h","agent_id":"a","team_id":"t"}`, `"max_trust":"medium"`, `"allowed_side_effects":["read"]`, `"expires_at":`, `"policy_version":"v1"`, `"tool_rules":[{"name":"echo","decision":"allow","required_trust":"low"}]`, `"primitive_rules":`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("grant request lacks %s in %s", want, raw)
		}
	}
}

// A body in the earlier camelCase shape must fail loudly. Silently ignoring
// expiresAt or maxTrust would create a grant with no expiry or default trust.
func TestAccessApplyRequestsRejectUnknownFields(t *testing.T) {
	for name, body := range map[string]string{
		"grant camelCase expiry":   `{"name":"g","namespace":"ns","server_ref":{"name":"s"},"subject":{"human_id":"h"},"expiresAt":"2030-01-01T00:00:00Z"}`,
		"grant camelCase subject":  `{"name":"g","namespace":"ns","server_ref":{"name":"s"},"subject":{"humanID":"h"}}`,
		"grant camelCase toolRule": `{"name":"g","namespace":"ns","server_ref":{"name":"s"},"subject":{"human_id":"h"},"tool_rules":[{"name":"t","decision":"allow","requiredTrust":"low"}]}`,
	} {
		var req GrantApplyRequest
		if err := json.Unmarshal([]byte(body), &req); err == nil {
			t.Errorf("%s: accepted %s", name, body)
		}
	}
	var session SessionApplyRequest
	if err := json.Unmarshal([]byte(`{"name":"s","namespace":"ns","server_ref":{"name":"s"},"subject":{"human_id":"h"},"consentedTrust":"low"}`), &session); err == nil {
		t.Error("session request accepted a camelCase field")
	}
}
