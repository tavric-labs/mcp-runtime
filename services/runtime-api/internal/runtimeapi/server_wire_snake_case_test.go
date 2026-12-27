package runtimeapi

import (
	"encoding/json"
	"regexp"
	"testing"
	"time"

	"mcp-runtime/pkg/controlplane"
)

// The server response wraps the control-plane summary with live inventory.
// Our own fields are snake_case. Two subtrees carry other formats on purpose:
// live inventory items are MCP protocol objects (inputSchema, mimeType) and
// access_json is a client config snippet (mcpServers).
func TestServerResponseEnvelopeIsSnakeCase(t *testing.T) {
	info := serverInfo{
		ServerInfo: controlplane.ServerInfo{Name: "demo", Namespace: "mcp-servers-org"},
		LiveInventory: &liveInventory{
			FetchedAt:       time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC),
			ProtocolVersion: "2025-11-25",
			Tools:           []liveInventoryTool{{Name: "echo", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		},
		LiveInventoryError: "pending",
		AccessJSON:         map[string]any{"mcpServers": map[string]any{}},
	}
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	camel := regexp.MustCompile(`[a-z][A-Z]`)
	for key := range top {
		if camel.MatchString(key) {
			t.Errorf("camelCase top-level key %q in %s", key, raw)
		}
	}
	var inventory map[string]json.RawMessage
	if err := json.Unmarshal(top["live_inventory"], &inventory); err != nil {
		t.Fatalf("live_inventory missing or invalid: %v in %s", err, raw)
	}
	for _, want := range []string{"fetched_at", "protocol_version", "tools"} {
		if _, ok := inventory[want]; !ok {
			t.Errorf("live_inventory lacks %q: %s", want, top["live_inventory"])
		}
	}
	var tools []map[string]json.RawMessage
	if err := json.Unmarshal(inventory["tools"], &tools); err != nil || len(tools) != 1 {
		t.Fatalf("tools = %s", inventory["tools"])
	}
	if _, ok := tools[0]["inputSchema"]; !ok {
		t.Errorf("MCP tool objects keep the protocol's inputSchema name: %s", inventory["tools"])
	}
	if _, ok := top["live_inventory_error"]; !ok {
		t.Errorf("live_inventory_error missing: %s", raw)
	}
}
