package platforminternal

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"mcp-platform-api/internal/platformstore"
	"mcp-runtime/pkg/passport"
)

type fakeStore struct {
	audit platformstore.AuditEvent
}

func (f *fakeStore) AuthenticateUserAPIKey(context.Context, string) (passport.Principal, bool, error) {
	return passport.Principal{
		Subject:           "user-1",
		Email:             "user@example.com",
		Teams:             []passport.PrincipalTeam{{ID: "team-1", Slug: "core", Namespace: "mcp-team-core", Role: "owner"}},
		AllowedNamespaces: []string{"mcp-team-core", "mcp-servers-org"},
		AuthType:          "user_api_key",
		APIKeyID:          "key-1",
	}, true, nil
}

func (f *fakeStore) PrincipalForUserID(context.Context, string) (passport.Principal, error) {
	return passport.Principal{
		Subject: "user-1",
		Email:   "user@example.com",
		Role:    passport.RoleUser,
	}, nil
}

func (f *fakeStore) ResolveUserIDs(context.Context, []string) (map[string]string, error) {
	return map[string]string{"user-1": "user@example.com"}, nil
}

func (f *fakeStore) ResolveTeamIDs(context.Context, []string) (map[string]string, error) {
	return map[string]string{"team-1": "core"}, nil
}

func (f *fakeStore) WriteAudit(_ context.Context, event platformstore.AuditEvent) {
	f.audit = event
}

func (f *fakeStore) CreateTeam(_ context.Context, slug, name, _ string) (platformstore.Team, error) {
	return platformstore.Team{ID: "team-1", Slug: slug, Name: name, Namespace: "mcp-team-" + slug}, nil
}

func (f *fakeStore) ListTeams(context.Context) ([]platformstore.Team, error) {
	return []platformstore.Team{{ID: "team-1", Slug: "core", Name: "Core", Namespace: "mcp-team-core"}}, nil
}

func (f *fakeStore) GetTeamBySlug(_ context.Context, slug string) (platformstore.Team, bool, error) {
	return platformstore.Team{ID: "team-1", Slug: slug, Name: "Core", Namespace: "mcp-team-core"}, true, nil
}

func (f *fakeStore) CreateAgent(_ context.Context, slug, name, createdBy string) (platformstore.Agent, error) {
	return platformstore.Agent{ID: "agt_01arz3ndektsv4rrffq69g5fav", TeamID: "team-1", TeamSlug: slug, Name: name, Status: "active", CreatedBy: createdBy}, nil
}

func (f *fakeStore) ListAgents(context.Context, platformstore.AgentListFilter) (platformstore.AgentPage, error) {
	return platformstore.AgentPage{Agents: []platformstore.Agent{}}, nil
}

func (f *fakeStore) GetAgent(_ context.Context, id string) (platformstore.Agent, bool, error) {
	return platformstore.Agent{ID: id, TeamID: "team-1", TeamSlug: "core", Status: "active"}, true, nil
}

func (f *fakeStore) RenameAgent(_ context.Context, id, name string) (platformstore.Agent, error) {
	return platformstore.Agent{ID: id, TeamID: "team-1", TeamSlug: "core", Name: name, Status: "active"}, nil
}

func (f *fakeStore) SetAgentStatus(_ context.Context, id, status, actorID string) (platformstore.Agent, error) {
	return platformstore.Agent{ID: id, TeamID: "team-1", TeamSlug: "core", Status: status, DeactivatedBy: actorID}, nil
}

func (f *fakeStore) DeleteTeamBySlug(context.Context, string) error {
	return nil
}

func (f *fakeStore) ListNamespaces(context.Context) ([]map[string]any, error) {
	return []map[string]any{{"namespace": "mcp-team-core"}}, nil
}

func (f *fakeStore) GetNamespace(_ context.Context, namespace string) (map[string]any, bool, error) {
	return map[string]any{"namespace": namespace}, true, nil
}

func (f *fakeStore) ListTeamMemberships(context.Context, string) ([]platformstore.TeamMembership, error) {
	return nil, nil
}

func (f *fakeStore) UpsertTeamMembership(context.Context, string, string, string) (platformstore.TeamMembership, error) {
	return platformstore.TeamMembership{}, nil
}

func (f *fakeStore) DeleteTeamMembership(context.Context, string, string) error {
	return nil
}

func (f *fakeStore) CreatePasswordUser(context.Context, string, string, string) (platformstore.User, error) {
	return platformstore.User{ID: "user-1", Email: "user@example.com", Role: platformstore.RoleUser}, nil
}

func (f *fakeStore) OperationsSnapshot(context.Context, platformstore.OperationsFilter) (platformstore.OperationsSnapshot, error) {
	return platformstore.OperationsSnapshot{}, nil
}

func newTestServer(store PlatformStore) http.Handler {
	mux := http.NewServeMux()
	Handler{Store: store, Token: "internal-token"}.Register(mux)
	return mux
}

func (f *fakeStore) CreateTeamUser(ctx context.Context, slug, email, password, role string) (platformstore.User, platformstore.TeamMembership, error) {
	user, err := f.CreatePasswordUser(ctx, email, password, "user")
	if err != nil {
		return platformstore.User{}, platformstore.TeamMembership{}, err
	}
	membership, err := f.UpsertTeamMembership(ctx, slug, user.ID, role)
	return user, membership, err
}

func doInternalReq(t *testing.T, mux http.Handler, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	return rr
}
