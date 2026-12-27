package admin_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"mcp-platform-api/admin"
	"mcp-platform-api/internal/platformstore"
)

type handlerFunc func(http.ResponseWriter, *http.Request, admin.Dependencies)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("content-type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func TestAdminHandlersRejectBeforeTouchingStore(t *testing.T) {
	handlers := map[string]handlerFunc{
		"namespaces": admin.HandleNamespaces,
		"audit":      admin.HandleAudit,
		"operations": admin.HandleOperations,
	}
	// A store shell has no database, so any case that reached a query would
	// fail with 500 query_failed rather than the asserted rejection.
	shell := platformstore.NewForTest(nil, nil)

	tests := []struct {
		name       string
		handler    string
		store      *platformstore.Store
		method     string
		target     string
		wantStatus int
		wantCode   string
		wantAllow  string
	}{
		{"namespaces missing store", "namespaces", nil, http.MethodGet, "/", 503, "service_unavailable", ""},
		{"audit missing store", "audit", nil, http.MethodGet, "/", 503, "service_unavailable", ""},
		{"operations missing store", "operations", nil, http.MethodGet, "/", 503, "service_unavailable", ""},
		{"namespaces bad method", "namespaces", shell, http.MethodPost, "/", 405, "method_not_allowed", "GET"},
		{"audit bad method", "audit", shell, http.MethodDelete, "/", 405, "method_not_allowed", "GET"},
		{"operations bad method", "operations", shell, http.MethodPut, "/", 405, "method_not_allowed", "GET"},
		{"audit malformed since", "audit", shell, http.MethodGet, "/?since=yesterday", 400, "invalid_query_param", ""},
		{"audit malformed until", "audit", shell, http.MethodGet, "/?until=2026-13-45", 400, "invalid_query_param", ""},
		{"audit inverted range", "audit", shell, http.MethodGet, "/?since=2026-05-03&until=2026-05-02", 400, "invalid_query_param", ""},
		{"audit malformed trace_id", "audit", shell, http.MethodGet, "/?trace_id=not-a-trace%27%20OR%201=1", 400, "invalid_query_param", ""},
		{"operations malformed since", "operations", shell, http.MethodGet, "/?since=yesterday", 400, "invalid_query_param", ""},
		{"operations uppercase trace_id", "operations", shell, http.MethodGet, "/?trace_id=4BF92F3577B34DA6A3CE929D0E0E4736", 400, "invalid_query_param", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(tc.method, tc.target, nil)
			handlers[tc.handler](rec, req, admin.Dependencies{Platform: tc.store, WriteJSON: writeJSON})
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("body is not a JSON envelope: %v", err)
			}
			if body["error"] != tc.wantCode {
				t.Fatalf("error code = %q, want %q", body["error"], tc.wantCode)
			}
			if got := rec.Header().Get("allow"); got != tc.wantAllow {
				t.Fatalf("allow = %q, want %q", got, tc.wantAllow)
			}
		})
	}
}

func TestAdminHandlersInvalidQueryMessageNamesParameter(t *testing.T) {
	shell := platformstore.NewForTest(nil, nil)
	tests := []struct {
		name, target, wantMessage string
	}{
		{"since", "/?since=yesterday", "since must be RFC3339 or YYYY-MM-DD"},
		{"until", "/?until=soon", "until must be RFC3339 or YYYY-MM-DD"},
		{"range", "/?since=2026-05-03&until=2026-05-02", "since must be before until"},
		{"trace", "/?trace_id=abc", "trace_id must be 32 lowercase hex digits"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			admin.HandleAudit(rec, httptest.NewRequest(http.MethodGet, tc.target, nil), admin.Dependencies{Platform: shell, WriteJSON: writeJSON})
			var body map[string]string
			_ = json.Unmarshal(rec.Body.Bytes(), &body)
			if rec.Code != 400 || body["message"] != tc.wantMessage {
				t.Fatalf("status %d message %q, want 400 %q", rec.Code, body["message"], tc.wantMessage)
			}
		})
	}
}
