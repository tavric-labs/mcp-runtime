package access

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/zap"

	"mcp-runtime/internal/cli/core"
	mcpaccess "mcp-runtime/pkg/access"
	"mcp-runtime/pkg/policy"
)

func TestExplainAccessJSONIncludesDecisionAttribution(t *testing.T) {
	doc := explainTestPolicy(t, "allow")
	file := writeExplainPolicy(t, doc)
	mgr := NewAccessManager(core.NewTestKubectlClient(&core.MockExecutor{}), zap.NewNop())

	var out bytes.Buffer
	err := mgr.ExplainAccess(explainOptions{
		Server:     "workspace-assistant",
		Namespace:  "mcp-servers-org",
		HumanID:    "alice",
		Tool:       "write-file",
		RPCMethod:  "tools/call",
		PolicyFile: file,
		JSON:       true,
	}, &out)
	if err != nil {
		t.Fatalf("ExplainAccess() error = %v", err)
	}

	var got explainOutput
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("JSON output is invalid: %v\n%s", err, out.String())
	}
	if got.Decision != "allow" || got.Status != 200 || got.Reason != "allowed" {
		t.Fatalf("decision = %#v, want allow/200/allowed", got)
	}
	if got.MatchedGrant != "developer" || got.MatchedRule == nil || got.MatchedRule.Name != "write-file" {
		t.Fatalf("attribution = %#v, want developer/write-file", got)
	}
	if got.PolicyRevision != doc.Revision {
		t.Fatalf("policy revision = %q, want %q", got.PolicyRevision, doc.Revision)
	}
}

func TestExplainAccessNamesExtensionForExtensionMethods(t *testing.T) {
	file := writeExplainPolicy(t, explainTestPolicy(t, "allow"))
	mgr := NewAccessManager(core.NewTestKubectlClient(&core.MockExecutor{}), zap.NewNop())
	for method, want := range map[string]string{"tasks/get": "io.modelcontextprotocol/tasks", "tools/call": ""} {
		var out bytes.Buffer
		// The decision itself is not under test; a deny exit error is fine.
		_ = mgr.ExplainAccess(explainOptions{Server: "workspace-assistant", Namespace: "mcp-servers-org", HumanID: "alice", Tool: "write-file", RPCMethod: method, PolicyFile: file, JSON: true}, &out)
		var got explainOutput
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatalf("%s: invalid JSON: %v\n%s", method, err, out.String())
		}
		if got.Extension != want {
			t.Errorf("%s: extension = %q, want %q", method, got.Extension, want)
		}
	}
}

func TestExplainAccessDenyReturnsExitErrorAfterPrinting(t *testing.T) {
	doc := explainTestPolicy(t, "deny")
	file := writeExplainPolicy(t, doc)
	mgr := NewAccessManager(core.NewTestKubectlClient(&core.MockExecutor{}), zap.NewNop())

	var out bytes.Buffer
	err := mgr.ExplainAccess(explainOptions{
		Server:     "workspace-assistant",
		Namespace:  "mcp-servers-org",
		HumanID:    "alice",
		Tool:       "write-file",
		RPCMethod:  "tools/call",
		PolicyFile: file,
	}, &out)
	if err == nil || !strings.Contains(err.Error(), "policy denied: tool_denied") {
		t.Fatalf("ExplainAccess() error = %v, want policy denial", err)
	}
	for _, want := range []string{"decision: deny (403)", "reason: tool_denied", "matched grant: mcp-servers-org/developer", "matched rule: write-file -> deny"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("human output missing %q:\n%s", want, out.String())
		}
	}
}

func TestExplainAccessRequiresIdentityAndTool(t *testing.T) {
	mgr := NewAccessManager(core.NewTestKubectlClient(&core.MockExecutor{}), zap.NewNop())

	err := mgr.ExplainAccess(explainOptions{Server: "workspace-assistant", Namespace: "mcp-servers-org", RPCMethod: "tools/call"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "one of --human-id, --agent-id, or --team-id is required for tools/call") {
		t.Fatalf("identity validation error = %v", err)
	}

	err = mgr.ExplainAccess(explainOptions{Server: "workspace-assistant", Namespace: "mcp-servers-org", HumanID: "alice", RPCMethod: "tools/call"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "--tool is required") {
		t.Fatalf("tool validation error = %v", err)
	}
}

func explainTestPolicy(t *testing.T, ruleDecision string) *policy.Document {
	t.Helper()
	doc := &policy.Document{
		Server: policy.Server{Name: "workspace-assistant", Namespace: "mcp-servers-org"},
		Policy: &policy.Config{Mode: "allow-list", DefaultDecision: "deny", PolicyVersion: "v1"},
		Tools:  []policy.Tool{{Name: "write-file", RequiredTrust: "low", SideEffect: "read"}},
		Grants: []policy.Grant{{
			Name:               "developer",
			Namespace:          "mcp-servers-org",
			HumanID:            "alice",
			MaxTrust:           "high",
			AllowedSideEffects: []string{"read"},
			ToolRules:          []policy.ToolAccess{{Name: "write-file", Decision: ruleDecision}},
		}},
	}
	if err := policy.Stamp(doc, "2026-09-15T00:00:00Z"); err != nil {
		t.Fatalf("policy.Stamp() error = %v", err)
	}
	return doc
}

func writeExplainPolicy(t *testing.T, doc *policy.Document) string {
	t.Helper()
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	return path
}

// platformSessionExplain evaluates a platform-session policy for a session
// whose subject is a human, an agent and a team, as adapter-issued sessions are.
func platformSessionExplain(t *testing.T, opts explainOptions) (explainOutput, error) {
	t.Helper()
	doc := &policy.Document{
		Server:  policy.Server{Name: "prod-audit", Namespace: "mcp-servers-org", UID: "uid-1"},
		Session: &policy.Session{Required: true, Store: "platform"},
		Policy:  &policy.Config{Mode: "allow-list", DefaultDecision: "deny", PolicyVersion: "v1"},
		Tools:   []policy.Tool{{Name: "audit_echo", RequiredTrust: "low", SideEffect: "read"}},
		Grants: []policy.Grant{{
			Name: "audit", Namespace: "mcp-servers-org", AgentID: "agt_1", TeamID: "team-1", MaxTrust: "low",
			AllowedSideEffects: []string{"read"}, ToolRules: []policy.ToolAccess{{Name: "audit_echo", Decision: "allow"}},
		}},
	}
	if err := policy.Stamp(doc, "2026-09-15T00:00:00Z"); err != nil {
		t.Fatalf("policy.Stamp() error = %v", err)
	}
	// Marshal the shared summary type so the fixture is the runtime API's wire body.
	session, err := json.Marshal(map[string]any{"session": mcpaccess.SessionSummary{
		Name: "adapter-abc", Namespace: "mcp-servers-org", ServerUID: "uid-1", ConsentedTrust: "low",
		ServerRef: mcpaccess.ServerReference{Name: "prod-audit", Namespace: "mcp-servers-org"},
		Subject:   mcpaccess.SubjectRef{HumanID: "user-1", AgentID: "agt_1", TeamID: "team-1"},
	}})
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	mgr, _, _ := newPlatformTestManager(t, string(session))
	opts.Server, opts.Namespace, opts.SessionID = "prod-audit", "mcp-servers-org", "adapter-abc"
	opts.Tool, opts.RPCMethod, opts.PolicyFile, opts.JSON = "audit_echo", "tools/call", writeExplainPolicy(t, doc), true
	var out bytes.Buffer
	err = mgr.ExplainAccess(opts, &out)
	var got explainOutput
	if jsonErr := json.Unmarshal(out.Bytes(), &got); jsonErr != nil {
		t.Fatalf("invalid JSON: %v (ExplainAccess error: %v)\n%s", jsonErr, err, out.String())
	}
	return got, err
}

// The gateway takes the whole caller identity from the session it accepted, so
// naming only the agent must not turn an active session into session_not_found.
func TestExplainAccessTakesOmittedIdentityFromPlatformSession(t *testing.T) {
	got, err := platformSessionExplain(t, explainOptions{AgentID: "agt_1"})
	if err != nil {
		t.Fatalf("ExplainAccess() error = %v, decision = %#v", err, got)
	}
	if got.Decision != "allow" || got.MatchedSession != "adapter-abc" || got.MatchedGrant != "audit" {
		t.Fatalf("decision = %#v, want allow through session adapter-abc and grant audit", got)
	}
	if got.HumanID != "user-1" || got.TeamID != "team-1" || got.AgentID != "agt_1" {
		t.Fatalf("evaluated identity = %q/%q/%q, want the session's subject", got.HumanID, got.AgentID, got.TeamID)
	}
}

func TestExplainAccessSaysWhenIdentityDiffersFromPlatformSession(t *testing.T) {
	got, err := platformSessionExplain(t, explainOptions{AgentID: "agt_other"})
	if got.Decision != "deny" || got.Reason != "session_not_found" || got.Status != 401 {
		t.Fatalf("decision = %#v, want deny session_not_found 401", got)
	}
	if err == nil {
		t.Fatal("ExplainAccess() error = nil, want a denial")
	}
	for _, want := range []string{"policy denied: session_not_found (status 401)", "session mcp-servers-org/adapter-abc exists", "--agent-id", "mcp-runtime access session get adapter-abc --namespace mcp-servers-org"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error lacks %q: %v", want, err)
		}
	}
}
