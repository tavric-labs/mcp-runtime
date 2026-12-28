package access

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"go.uber.org/zap"

	"mcp-runtime/internal/cli/authfile"
	"mcp-runtime/internal/cli/core"
)

const grantTeamTestAgent = "agt_01arz3ndektsv4rrffq69g5fav"

// grantTeamManager returns a manager wired like the real command (platform
// agent lookup) against a fake platform API, with stdout and hints captured.
func grantTeamManager(t *testing.T, signedIn bool, handler http.HandlerFunc) (*AccessManager, *bytes.Buffer) {
	t.Helper()
	api := httptest.NewServer(handler)
	t.Cleanup(api.Close)
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
	if signedIn {
		t.Setenv(authfile.EnvAPIToken, "token-1")
		t.Setenv(authfile.EnvAPIURL, api.URL)
	} else {
		t.Setenv(authfile.EnvAPIToken, "")
		t.Setenv(authfile.EnvAPIURL, "")
	}
	var out, hints bytes.Buffer
	origWriter, origHints := core.DefaultPrinter.Writer, hintWriter
	core.DefaultPrinter.Writer, hintWriter = &out, &hints
	t.Cleanup(func() { core.DefaultPrinter.Writer, hintWriter = origWriter, origHints })
	mgr := NewAccessManager(core.NewTestKubectlClient(&core.MockExecutor{}), zap.NewNop())
	mgr.agentLookup = platformAgentLookup
	return mgr, &hints
}

func initAgentGrant(t *testing.T, mgr *AccessManager, teamID string) string {
	t.Helper()
	output := filepath.Join(t.TempDir(), "grant.yaml")
	// The same shape as the documented example: an agent, a server and a tool.
	err := mgr.InitGrantManifest(accessManifestInitOptions{Name: "audit", Namespace: "mcp-servers-org", Server: "prod-audit", AgentID: grantTeamTestAgent, TeamID: teamID, Tools: []string{"audit_echo"}, Output: output})
	if err != nil {
		t.Fatalf("InitGrantManifest() error = %v", err)
	}
	body, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("grant file was not written: %v", err)
	}
	return string(body)
}

func TestInitGrantManifestFillsTeamIDFromAgent(t *testing.T) {
	var path atomic.Value
	mgr, hints := grantTeamManager(t, true, func(w http.ResponseWriter, r *http.Request) {
		path.Store(r.Method + " " + r.URL.Path)
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"agent":{"id":"` + grantTeamTestAgent + `","team_id":"team-123","team_slug":"acme","status":"active"}}`))
	})
	manifest := initAgentGrant(t, mgr, "")
	if !strings.Contains(manifest, "teamID: team-123") || !strings.Contains(manifest, "agentID: "+grantTeamTestAgent) {
		t.Fatalf("manifest subject lacks the agent's team:\n%s", manifest)
	}
	if got, want := path.Load(), "GET /api/v1/runtime/agents/"+grantTeamTestAgent; got != want {
		t.Fatalf("lookup request = %v, want %s", got, want)
	}
	if strings.Contains(hints.String(), "missing") {
		t.Fatalf("unexpected missing-team warning: %s", hints.String())
	}
}

func TestInitGrantManifestExplicitTeamIDWins(t *testing.T) {
	var calls atomic.Int32
	mgr, _ := grantTeamManager(t, true, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"agent":{"team_id":"team-123"}}`))
	})
	manifest := initAgentGrant(t, mgr, "team-explicit")
	if !strings.Contains(manifest, "teamID: team-explicit") || strings.Contains(manifest, "team-123") {
		t.Fatalf("explicit --team-id was not kept:\n%s", manifest)
	}
	if calls.Load() != 0 {
		t.Fatalf("platform API was called %d times with an explicit --team-id", calls.Load())
	}
}

func TestInitGrantManifestWithoutTeamIDStillWritesAndSaysHow(t *testing.T) {
	tests := []struct {
		name     string
		signedIn bool
		handler  http.HandlerFunc
	}{
		{"not signed in", false, func(http.ResponseWriter, *http.Request) {}},
		{"agent not found", true, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("content-type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"agent not found"}`))
		}},
		{"api error", true, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }},
		{"agent without team", true, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"agent":{}}`)) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mgr, hints := grantTeamManager(t, tt.signedIn, tt.handler)
			manifest := initAgentGrant(t, mgr, "")
			if strings.Contains(manifest, "teamID") || !strings.Contains(manifest, "agentID: "+grantTeamTestAgent) {
				t.Fatalf("manifest subject changed:\n%s", manifest)
			}
			var warnings []string
			for _, line := range strings.Split(strings.TrimSpace(hints.String()), "\n") {
				if strings.Contains(line, "team ID") {
					warnings = append(warnings, line)
				}
			}
			if len(warnings) != 1 {
				t.Fatalf("want exactly one team ID line, got %d:\n%s", len(warnings), hints.String())
			}
			for _, want := range []string{"subject.teamID is missing", "mcp-runtime agent get " + grantTeamTestAgent, "--team-id <team-id>"} {
				if !strings.Contains(warnings[0], want) {
					t.Fatalf("warning lacks %q: %s", want, warnings[0])
				}
			}
		})
	}
}

func TestInitGrantManifestUseKubeSkipsTeamLookup(t *testing.T) {
	var calls atomic.Int32
	mgr, hints := grantTeamManager(t, true, func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	mgr.useKube = true
	manifest := initAgentGrant(t, mgr, "")
	if calls.Load() != 0 || strings.Contains(manifest, "teamID") || strings.Contains(hints.String(), "team ID") {
		t.Fatalf("--use-kube changed: calls=%d hints=%q\n%s", calls.Load(), hints.String(), manifest)
	}
}
