package agent

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mcp-runtime/internal/cli/authfile"
)

func TestEmptyAgentListHint(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"agents":[]}`))
	}))
	defer api.Close()
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, api.URL)
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())

	var hints bytes.Buffer
	orig := hintWriter
	hintWriter = &hints
	defer func() { hintWriter = orig }()

	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"acme"}, "No agents yet. Create one: mcp-runtime agent create acme --name <name>"},
		{[]string{"acme", "--status", "active"}, "No agents match these filters."},
	} {
		hints.Reset()
		cmd := newListCmd()
		cmd.SetArgs(tt.args)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("list: %v", err)
		}
		if !strings.Contains(hints.String(), tt.want) {
			t.Fatalf("hint = %q, want %q", hints.String(), tt.want)
		}
	}
}

func TestDeactivatePrintsUndoHintAndCreateHintUsesPlaceholders(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"agent":{"id":"agt_1","name":"Bot","team_slug":"acme","status":"inactive"}}`))
	}))
	defer api.Close()
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, api.URL)
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
	var hints bytes.Buffer
	orig := hintWriter
	hintWriter = &hints
	defer func() { hintWriter = orig }()

	cmd := newStatusCmd("deactivate", false)
	cmd.SetArgs([]string{"agt_1", "--yes"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(hints.String(), "Undo: mcp-runtime agent reactivate agt_1") {
		t.Fatalf("hints = %q", hints.String())
	}

	hints.Reset()
	create := newCreateCmd()
	create.SetArgs([]string{"acme", "--name", "Bot"})
	if err := create.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<grant-name>", "--namespace <server-namespace>", "--tool <tool>"} {
		if !strings.Contains(hints.String(), want) {
			t.Fatalf("create hint %q missing %q", hints.String(), want)
		}
	}
}

func TestDeactivateRequiresYes(t *testing.T) {
	called := false
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"agent":{"id":"agt_1","status":"inactive"}}`))
	}))
	defer api.Close()
	t.Setenv("MCP_PLATFORM_API_URL", api.URL)

	cmd := newStatusCmd("deactivate", false)
	cmd.SetArgs([]string{"agt_1"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "pass --yes to confirm") {
		t.Fatalf("err = %v, want --yes refusal", err)
	}
	if called {
		t.Fatal("API called without confirmation")
	}
}

func TestListOutputJSON(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"agents":[{"id":"agt_1","name":"Build","status":"active","team_slug":"acme","team_id":"t1"}],"next_cursor":"c2"}`))
	}))
	defer api.Close()
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, api.URL)
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())

	var out bytes.Buffer
	cmd := newListCmd()
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"acme", "--output", "json"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Agents []map[string]string `json:"agents"`
		Next   string              `json:"next_cursor"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out.String())
	}
	if len(got.Agents) != 1 || got.Agents[0]["id"] != "agt_1" || got.Agents[0]["name"] != "Build" ||
		got.Agents[0]["status"] != "active" || got.Agents[0]["team"] != "acme" || got.Next != "c2" {
		t.Fatalf("unexpected JSON: %s", out.String())
	}

	cmd = newListCmd()
	cmd.SetArgs([]string{"acme", "--output", "yaml"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "use text or json") {
		t.Fatalf("err = %v", err)
	}
}
