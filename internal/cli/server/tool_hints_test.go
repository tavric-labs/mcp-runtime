package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"mcp-runtime/internal/blueprint"
)

// hintedMCPServer serves the legacy handshake and a tools/list with the given
// tools array.
func hintedMCPServer(t *testing.T, tools string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req mcpRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "server/discover":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32600,"message":"unsupported"}}`))
		case "initialize":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25"}}`))
		case "tools/list":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"tools":` + tools + `}}`))
		default:
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/mcp"
}

const hintedTools = `[
	{"name":"lookup","annotations":{"readOnlyHint":true}},
	{"name":"update","annotations":{"readOnlyHint":false,"destructiveHint":false,"idempotentHint":true}},
	{"name":"purge","annotations":{"readOnlyHint":false}},
	{"name":"plain"}
]`

func TestDiscoverToolsKeepsServerHints(t *testing.T) {
	tools, err := DiscoverTools(hintedMCPServer(t, hintedTools))
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 4 || tools[3].Name != "plain" || tools[3].Annotations != nil {
		t.Fatalf("tools = %+v", tools)
	}
	purge := tools[2].Annotations
	if purge == nil || purge.ReadOnlyHint == nil || *purge.ReadOnlyHint || purge.DestructiveHint != nil {
		t.Fatalf("purge hints = %+v, want readOnlyHint false and destructiveHint not supplied", purge)
	}
}

func TestSeedDiscoveredToolsUsesHintsOnlyToRaiseTheDefault(t *testing.T) {
	discovered, err := DiscoverTools(hintedMCPServer(t, hintedTools))
	if err != nil {
		t.Fatal(err)
	}
	tools, specs, hinted := seedDiscoveredTools(discovered, []string{"manual", "lookup"}, []string{"other:high:write"})
	if want := []string{"lookup", "plain", "manual"}; !reflect.DeepEqual(tools, want) {
		t.Errorf("read-default tools = %v, want %v", tools, want)
	}
	if want := []string{"other:high:write", "update:low:write", "purge:low:destructive"}; !reflect.DeepEqual(specs, want) {
		t.Errorf("tool specs = %v, want %v", specs, want)
	}
	if want := []string{"update=write", "purge=destructive"}; !reflect.DeepEqual(hinted, want) {
		t.Errorf("hinted = %v, want %v", hinted, want)
	}
	metadata, err := initToolMetadata(tools, specs, "")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]blueprint.ToolSideEffect{}
	for _, tool := range metadata {
		got[tool.Name] = tool.SideEffect
	}
	want := map[string]blueprint.ToolSideEffect{
		"lookup": "read", "plain": "read", "manual": "read", "other": "write", "update": "write", "purge": "destructive",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("seeded side effects = %v, want %v", got, want)
	}
}

func TestValidateAgainstServerFlagsHintConflictsWithoutFailing(t *testing.T) {
	cfg := &blueprint.RegistryFile{Servers: []blueprint.ServerMetadata{{
		Name: "payments",
		Tools: []blueprint.ToolConfig{
			{Name: "lookup", SideEffect: blueprint.ToolSideEffectDestructive}, // server says read
			{Name: "update", SideEffect: blueprint.ToolSideEffectWrite},       // agrees
			{Name: "purge", SideEffect: blueprint.ToolSideEffectRead},         // server says destructive
		},
	}}}
	issues := validateToolsAgainstServer(hintedMCPServer(t, hintedTools), cfg)
	var raise, lower, ungoverned *validateIssue
	for i := range issues {
		issue := &issues[i]
		if issue.fatal {
			t.Errorf("a hint must never fail validation: %+v", issue)
		}
		switch {
		case strings.Contains(issue.message, `tool "purge"`):
			raise = issue
		case strings.Contains(issue.message, `tool "lookup"`):
			lower = issue
		case strings.Contains(issue.message, `tool "plain"`):
			ungoverned = issue
		case strings.Contains(issue.message, `tool "update"`):
			t.Errorf("an agreeing hint must not be reported: %+v", issue)
		}
	}
	if raise == nil || !strings.Contains(raise.message, "destructive") || !strings.Contains(raise.hint, "sideEffect: destructive") {
		t.Errorf("understated tool issue = %+v", raise)
	}
	if lower == nil || !strings.Contains(lower.message, "kept") || strings.Contains(lower.hint, "sideEffect: read") {
		t.Errorf("overstated tool issue = %+v; it must not advise lowering", lower)
	}
	if ungoverned == nil {
		t.Errorf("undeclared tool was not reported: %+v", issues)
	}
	if got := cfg.Servers[0].Tools; got[0].SideEffect != "destructive" || got[2].SideEffect != "read" {
		t.Errorf("validate changed the metadata: %+v", got)
	}
}

func TestUndeclaredToolHintSuggestsTheAdvertisedSideEffect(t *testing.T) {
	cfg := &blueprint.RegistryFile{Servers: []blueprint.ServerMetadata{{Name: "payments", Tools: []blueprint.ToolConfig{{Name: "lookup", SideEffect: "read"}}}}}
	issues := validateToolsAgainstServer(hintedMCPServer(t, hintedTools), cfg)
	for _, issue := range issues {
		if strings.Contains(issue.message, `tool "purge"`) {
			if !strings.Contains(issue.hint, "--tool-spec purge:low:destructive") {
				t.Errorf("hint = %q", issue.hint)
			}
			return
		}
	}
	t.Fatalf("undeclared purge was not reported: %+v", issues)
}
