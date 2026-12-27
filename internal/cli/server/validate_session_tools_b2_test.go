package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mcp-runtime/internal/blueprint"
)

func TestValidateSessionFileB2(t *testing.T) {
	cfg := &blueprint.RegistryFile{Servers: []blueprint.ServerMetadata{
		{Name: "known", Policy: &blueprint.PolicyConfig{}, Tools: []blueprint.ToolConfig{{Name: "t", SideEffect: blueprint.ToolSideEffectRead}}},
		{Name: "denied-empty", Policy: &blueprint.PolicyConfig{DefaultDecision: blueprint.PolicyDecisionDeny}},
	}}
	session := func(kind, server, agent, trust, expires string) string {
		return "apiVersion: mcpruntime.org/v1alpha1\nkind: " + kind + "\nmetadata:\n  name: s1\nspec:\n  serverRef:\n    name: " + server +
			"\n  subject:\n    agentID: \"" + agent + "\"\n  consentedTrust: \"" + trust + "\"\n  expiresAt: \"" + expires + "\"\n"
	}
	cases := []struct {
		name      string
		yaml      string
		wantFatal bool
		want      string // substring of the single expected issue; empty means none
	}{
		{name: "valid", yaml: session("MCPAgentSession", "known", "agent-1", "medium", "2030-01-02T03:04:05Z")},
		{name: "wrong_kind_stops_early", yaml: session("MCPAccessGrant", "known", "", "", ""), wantFatal: true, want: "expected kind MCPAgentSession"},
		{name: "empty_agent_id", yaml: session("MCPAgentSession", "known", " ", "low", ""), wantFatal: true, want: "spec.subject.agentID is empty"},
		{name: "invalid_trust", yaml: session("MCPAgentSession", "known", "agent-1", "root", ""), wantFatal: true, want: `invalid consentedTrust "root"`},
		{name: "invalid_expiry", yaml: session("MCPAgentSession", "known", "agent-1", "low", "tomorrow"), wantFatal: true, want: "not a valid RFC3339 timestamp"},
		{name: "unknown_server_warns", yaml: session("MCPAgentSession", "ghost", "agent-1", "low", ""), want: `serverRef.name "ghost" not found in metadata`},
		{name: "default_deny_without_tools_warns", yaml: session("MCPAgentSession", "denied-empty", "agent-1", "low", ""), want: "default-deny policy but no tools"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session.yaml")
			if err := os.WriteFile(path, []byte(tc.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			issues, err := validateSessionFile(path, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if len(issues) != 0 {
					t.Fatalf("issues = %+v, want none", issues)
				}
				return
			}
			if len(issues) != 1 || issues[0].fatal != tc.wantFatal || !strings.Contains(issues[0].message, tc.want) {
				t.Fatalf("issues = %+v, want one fatal=%v containing %q", issues, tc.wantFatal, tc.want)
			}
		})
	}

	t.Run("missing_file_is_an_error", func(t *testing.T) {
		if _, err := validateSessionFile(filepath.Join(t.TempDir(), "absent.yaml"), cfg); err == nil {
			t.Fatal("expected error for missing file")
		}
	})
	t.Run("malformed_yaml_is_an_error", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "bad.yaml")
		if err := os.WriteFile(path, []byte("kind: [unterminated"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := validateSessionFile(path, cfg); err == nil || !strings.Contains(err.Error(), "parse YAML") {
			t.Fatalf("err = %v, want parse YAML error", err)
		}
	})
}

// b2ToolsListServer serves the modern MCP discovery probe and tools/list.
func b2ToolsListServer(t *testing.T, toolsBody string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req mcpRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		if req.Method == "server/discover" {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"supportedVersions":["2026-07-28"]}}`))
			return
		}
		_, _ = w.Write([]byte(toolsBody))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestValidateToolsAgainstServerB2(t *testing.T) {
	one := func(tools ...string) *blueprint.RegistryFile {
		var tc []blueprint.ToolConfig
		for _, n := range tools {
			tc = append(tc, blueprint.ToolConfig{Name: n, SideEffect: blueprint.ToolSideEffectRead})
		}
		return &blueprint.RegistryFile{Servers: []blueprint.ServerMetadata{{Name: "srv", Tools: tc}}}
	}
	list := `{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"a"},{"name":"b"}]}}`
	type want struct {
		fatal bool
		msg   string
	}
	cases := []struct {
		name string
		cfg  *blueprint.RegistryFile
		body string
		want []want
	}{
		{name: "matching_tools", cfg: one("a", "b"), body: list},
		{name: "declared_but_not_served", cfg: one("a", "b", "c"), body: list, want: []want{{true, `tool "c" is in metadata but not found in tools/list`}}},
		{name: "served_but_undeclared", cfg: one("a"), body: list, want: []want{{false, `tool "b" is exposed by the running server but not in metadata`}}},
		{name: "malformed_response_is_a_warning", cfg: one("a"), body: `not json`, want: []want{{false, "--from-server"}}},
		{name: "no_servers_in_metadata", cfg: &blueprint.RegistryFile{}, body: list},
		{name: "multiple_servers_only_warns", cfg: &blueprint.RegistryFile{Servers: []blueprint.ServerMetadata{{Name: "x"}, {Name: "y"}}}, body: list, want: []want{{false, "metadata has 2 servers; only validating tools for the first server"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := b2ToolsListServer(t, tc.body)
			issues := validateToolsAgainstServer(srv.URL, tc.cfg)
			if len(issues) != len(tc.want) {
				t.Fatalf("issues = %+v, want %d", issues, len(tc.want))
			}
			for i, w := range tc.want {
				if issues[i].fatal != w.fatal || !strings.Contains(issues[i].message, w.msg) {
					t.Fatalf("issue[%d] = %+v, want fatal=%v containing %q", i, issues[i], w.fatal, w.msg)
				}
			}
		})
	}

	t.Run("unreachable_server_is_a_warning_not_a_panic", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		url := srv.URL
		srv.Close()
		issues := validateToolsAgainstServer(url, one("a"))
		if len(issues) != 1 || issues[0].fatal || !strings.Contains(issues[0].hint, "reachable") {
			t.Fatalf("issues = %+v, want one non-fatal reachability issue", issues)
		}
	})
}
