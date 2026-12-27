package runtimeapi

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A body in an earlier naming style must be refused with the offending field
// named. Accepting it would drop the expiry or trust limit without notice.
func TestAccessApplyNamesTheUnknownField(t *testing.T) {
	server := &RuntimeServer{accessMgr: newTestAccessManager(t)}
	for name, tc := range map[string]struct {
		path, body, field string
		handle            func(http.ResponseWriter, *http.Request)
	}{
		"grant":   {"/api/runtime/grants", `{"name":"g","namespace":"mcp-servers-org","server_ref":{"name":"demo"},"subject":{"human_id":"u"},"max_trust":"low","expiresAt":"2030-01-01T00:00:00Z"}`, "expiresAt", server.Access().handleRuntimeGrantApply},
		"session": {"/api/runtime/sessions", `{"name":"s","namespace":"mcp-servers-org","server_ref":{"name":"demo"},"subject":{"humanID":"u"},"consented_trust":"low"}`, "humanID", server.Access().handleRuntimeSessionApply},
	} {
		recorder := httptest.NewRecorder()
		tc.handle(recorder, httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader([]byte(tc.body))))
		if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), `unknown field \"`+tc.field+`\"`) {
			t.Errorf("%s: status=%d body=%s, want 400 naming %s", name, recorder.Code, recorder.Body.String(), tc.field)
		}
	}
}
