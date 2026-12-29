package platformapi

import (
	"encoding/json"
	"strings"
	"testing"
)

// `server get` prints the decoded record, so a field missing from the client
// type is silently dropped from the CLI output.
func TestRuntimeServerKeepsLiveInventoryReasonAndResolvedError(t *testing.T) {
	const body = `{"name":"demo","namespace":"mcp-team-a","live_inventory_error":"initialize: HTTP 401: Unauthorized","live_inventory_reason":"unauthorized",` +
		`"runtime_status":{"connection_state":"ready","last_error":{"reason":"DeploymentNotReady","message":"old","observed_at":"2026-12-28T06:00:00Z","resolved":true,"resolved_at":"2026-12-28T06:04:00Z"}}}`
	var server ServerListItem
	if err := json.Unmarshal([]byte(body), &server); err != nil {
		t.Fatal(err)
	}
	printed, err := json.Marshal(server)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"live_inventory_reason":"unauthorized"`, `"live_inventory_error":"initialize: HTTP 401: Unauthorized"`, `"resolved":true`, `"resolved_at":"2026-12-28T06:04:00Z"`} {
		if !strings.Contains(string(printed), want) {
			t.Errorf("server get output %s is missing %s", printed, want)
		}
	}
}
