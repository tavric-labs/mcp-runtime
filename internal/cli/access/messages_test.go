package access

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/zap"

	"mcp-runtime/internal/cli/authfile"
	"mcp-runtime/internal/cli/core"
)

func newPlatformTestManager(t *testing.T, body string) (*AccessManager, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(api.Close)
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, api.URL)
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())

	var out, hints bytes.Buffer
	origWriter, origHints := core.DefaultPrinter.Writer, hintWriter
	core.DefaultPrinter.Writer, hintWriter = &out, &hints
	t.Cleanup(func() { core.DefaultPrinter.Writer, hintWriter = origWriter, origHints })
	return NewAccessManager(core.NewTestKubectlClient(&core.MockExecutor{}), zap.NewNop()), &out, &hints
}

func TestPlatformToggleAndDeleteNameTheAction(t *testing.T) {
	tests := []struct {
		name string
		run  func(*AccessManager) error
		want string
	}{
		{"disable", func(m *AccessManager) error { return m.ToggleAccessResource(GrantResource, "g", "ns", true) }, "Disabled grant ns/g"},
		{"enable", func(m *AccessManager) error { return m.ToggleAccessResource(GrantResource, "g", "ns", false) }, "Enabled grant ns/g"},
		{"revoke", func(m *AccessManager) error { return m.ToggleAccessResource(SessionResource, "s", "ns", true) }, "Revoked session ns/s"},
		{"unrevoke", func(m *AccessManager) error { return m.ToggleAccessResource(SessionResource, "s", "ns", false) }, "Restored session ns/s"},
		{"delete grant", func(m *AccessManager) error { return m.DeleteAccessResource(GrantResource, "g", "ns") }, "Deleted grant ns/g"},
		{"delete session", func(m *AccessManager) error { return m.DeleteAccessResource(SessionResource, "s", "ns") }, "Deleted session ns/s"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mgr, out, _ := newPlatformTestManager(t, `{}`)
			if err := tt.run(mgr); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !strings.Contains(out.String(), tt.want) {
				t.Fatalf("output = %q, want %q", out.String(), tt.want)
			}
		})
	}
}

func TestPlatformApplyConfirmsAndSuggestsList(t *testing.T) {
	grant := "apiVersion: mcpruntime.org/v1alpha1\nkind: MCPAccessGrant\nmetadata:\n  name: g\n  namespace: ns\nspec:\n  serverRef:\n    name: demo\n  subject:\n    agentID: a\n  allowedSideEffects: [read]\n"
	session := "apiVersion: mcpruntime.org/v1alpha1\nkind: MCPAgentSession\nmetadata:\n  name: s\n  namespace: ns\nspec:\n  serverRef:\n    name: demo\n  subject:\n    agentID: a\n"
	for name, tt := range map[string]struct{ body, next string }{
		"grant":        {grant, "Next: mcp-runtime access grant list"},
		"session only": {session, "Next: mcp-runtime access session list"},
		"mixed":        {session + "---\n" + grant, "Next: mcp-runtime access grant list"},
	} {
		t.Run(name, func(t *testing.T) {
			mgr, out, hints := newPlatformTestManager(t, `{}`)
			file := filepath.Join(t.TempDir(), "access.yaml")
			if err := os.WriteFile(file, []byte(tt.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := mgr.ApplyAccessResource(file); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !strings.Contains(out.String(), "Applied access manifest "+file) {
				t.Fatalf("output = %q", out.String())
			}
			if !strings.Contains(hints.String(), tt.next) {
				t.Fatalf("hint = %q, want %q", hints.String(), tt.next)
			}
		})
	}
}

func TestPlatformEmptyListPrintsHintOffStdout(t *testing.T) {
	for _, tt := range []struct{ resource, body, namespace, want string }{
		{GrantResource, `{"grants":[]}`, "", "No grants yet. Create a grant to let an agent use a server"},
		{SessionResource, `{"sessions":[]}`, "", "No sessions yet."},
		{GrantResource, `{"grants":[]}`, "team-a", "No grants in namespace team-a."},
	} {
		mgr, _, hints := newPlatformTestManager(t, tt.body)
		out := captureStdout(t, func() error { return mgr.ListAccessResources(tt.resource, tt.namespace, true) })
		if !strings.Contains(hints.String(), tt.want) {
			t.Fatalf("hint = %q, want %q", hints.String(), tt.want)
		}
		if strings.Contains(out, "No ") || !strings.HasPrefix(out, "NAME") {
			t.Fatalf("stdout should hold only the table header, got %q", out)
		}
	}
}
