package platforminternal

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"mcp-runtime/pkg/passport"
)

func TestTeamAgentDirectoryInternalRoutesRequireInternalToken(t *testing.T) {
	mux := newTestServer(&fakeStore{})
	for _, path := range []string{"/internal/identity/teams/core/agents", "/internal/identity/agents/agt_01arz3ndektsv4rrffq69g5fav"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s status = %d, want 401", path, rec.Code)
		}
	}
}

func TestResolveAuthUsesPlatformAuthenticatorForServiceKeys(t *testing.T) {
	mux := http.NewServeMux()
	handler := Handler{
		Store: &fakeStore{},
		Token: "internal-token",
		AuthenticateRequest: func(r *http.Request) (passport.Principal, bool, error) {
			if got := r.Header.Get("x-api-key"); got != "service-key" {
				t.Fatalf("x-api-key = %q, want service-key", got)
			}
			return passport.Principal{Role: passport.RoleAdmin, AuthType: "service_api_key"}, true, nil
		},
	}
	handler.Register(mux)
	req := httptest.NewRequest(http.MethodPost, "/internal/auth/resolve", bytes.NewBufferString(`{"api_key":"service-key"}`))
	req.Header.Set("Authorization", "Bearer internal-token")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"role":"admin"`)) {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestInternalEndpointsRequireBearerToken(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/internal/auth/resolve", bytes.NewBufferString(`{"api_key":"key"}`))
	rec := httptest.NewRecorder()
	newTestServer(&fakeStore{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
}

func TestResolveAuthReturnsEnrichedPrincipal(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/internal/auth/resolve", bytes.NewBufferString(`{"api_key":"key"}`))
	req.Header.Set("Authorization", "Bearer internal-token")
	rec := httptest.NewRecorder()
	newTestServer(&fakeStore{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{`"slug":"core"`, `"allowed_namespaces":["mcp-team-core","mcp-servers-org"]`, `"api_key_id":"key-1"`} {
		if !bytes.Contains(rec.Body.Bytes(), []byte(want)) {
			t.Fatalf("body %s missing %s", rec.Body.String(), want)
		}
	}
}

func TestResolveIDsAndAudit(t *testing.T) {
	store := &fakeStore{}
	handler := newTestServer(store)
	req := httptest.NewRequest(http.MethodPost, "/internal/identity/resolve-ids", bytes.NewBufferString(`{"user_ids":["user-1"],"team_ids":["team-1"]}`))
	req.Header.Set("Authorization", "Bearer internal-token")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"core"`)) {
		t.Fatalf("resolve status=%d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/internal/audit", bytes.NewBufferString(`{"user_id":"user-1","action":"agent.created","resource":"agent","status":"success","agent_id":"agt_01arz3ndektsv4rrffq69g5fav","team_id":"team-1"}`))
	req.Header.Set("Authorization", "Bearer internal-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("audit status = %d", rec.Code)
	}
	if store.audit.UserID != "user-1" || store.audit.Action != "agent.created" || store.audit.AgentID != "agt_01arz3ndektsv4rrffq69g5fav" || store.audit.TeamID != "team-1" {
		t.Fatalf("audit = %#v", store.audit)
	}
}

func TestInternalAgentRoutesReturnDirectoryRecords(t *testing.T) {
	handler := newTestServer(&fakeStore{})
	req := httptest.NewRequest(http.MethodPost, "/internal/identity/teams/core/agents", bytes.NewBufferString(`{"name":"Release Planner","created_by":"user-1"}`))
	req.Header.Set("Authorization", "Bearer internal-token")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated || !bytes.Contains(rec.Body.Bytes(), []byte(`"id":"agt_01arz3ndektsv4rrffq69g5fav"`)) {
		t.Fatalf("create agent status=%d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/internal/identity/teams/core/agents?status=active&limit=25", nil)
	req.Header.Set("Authorization", "Bearer internal-token")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"agents":[]`)) {
		t.Fatalf("list agents status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestTeamAndNamespaceRoutes(t *testing.T) {
	handler := newTestServer(&fakeStore{})
	tests := []struct {
		method string
		path   string
		body   string
		status int
	}{
		{http.MethodGet, "/internal/identity/teams", "", http.StatusOK},
		{http.MethodPost, "/internal/identity/teams", `{"slug":"core","name":"Core"}`, http.StatusCreated},
		{http.MethodGet, "/internal/identity/teams/core", "", http.StatusOK},
		{http.MethodDelete, "/internal/identity/teams/core", "", http.StatusNoContent},
		{http.MethodGet, "/internal/identity/namespaces", "", http.StatusOK},
		{http.MethodGet, "/internal/identity/namespaces/mcp-team-core", "", http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, bytes.NewBufferString(tt.body))
			req.Header.Set("Authorization", "Bearer internal-token")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tt.status {
				t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}
