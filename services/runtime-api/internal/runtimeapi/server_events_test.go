package runtimeapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestB8ClampServerEventsLimit(t *testing.T) {
	cases := []struct {
		raw  string
		want int
	}{
		{"", 20}, {"abc", 20}, {"1.5", 20}, {"0", 1}, {"-5", 1}, {"1", 1},
		{"100", 100}, {"101", 100}, {" 7 ", 7},
	}
	for _, tc := range cases {
		t.Run("raw="+tc.raw, func(t *testing.T) {
			if got := clampServerEventsLimit(tc.raw); got != tc.want {
				t.Fatalf("clampServerEventsLimit(%q) = %d, want %d", tc.raw, got, tc.want)
			}
		})
	}
}

func TestB8RuntimeServerEventsDenyBranches(t *testing.T) {
	member := &principal{Role: roleUser, Subject: "u1", Namespace: "mcp-team-acme"}
	cases := []struct {
		name       string
		method     string
		query      string
		p          *principal
		nilServer  bool
		wantStatus int
		wantAllow  string
	}{
		{name: "non-GET", method: http.MethodPost, query: "namespace=a&server=b", p: member, wantStatus: http.StatusMethodNotAllowed, wantAllow: http.MethodGet},
		{name: "anonymous", method: http.MethodGet, query: "namespace=a&server=b", wantStatus: http.StatusUnauthorized},
		{name: "missing namespace", method: http.MethodGet, query: "server=b", p: member, wantStatus: http.StatusBadRequest},
		{name: "blank server", method: http.MethodGet, query: "namespace=a&server=%20", p: member, wantStatus: http.StatusBadRequest},
		{name: "nil service", method: http.MethodGet, query: "namespace=a&server=b", p: member, nilServer: true, wantStatus: http.StatusServiceUnavailable},
		{name: "foreign namespace", method: http.MethodGet, query: "namespace=mcp-team-other&server=b", p: member, wantStatus: http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := &RuntimeServer{}
			if tc.nilServer {
				server = nil
			}
			req := httptest.NewRequest(tc.method, "/api/runtime/server-events?"+tc.query, nil)
			if tc.p != nil {
				req = req.WithContext(withPrincipal(req.Context(), *tc.p))
			}
			rec := httptest.NewRecorder()
			server.HandleRuntimeServerEvents(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if got := rec.Header().Get("allow"); got != tc.wantAllow {
				t.Fatalf("allow = %q, want %q", got, tc.wantAllow)
			}
		})
	}
}
