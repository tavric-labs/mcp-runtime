package runtimeapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"testing"
)

// visibilityIdentityStub serves a fixed two-team directory. Membership mapping
// from Postgres rows to principal.Teams is covered by the platform store tests;
// this table exercises only the handler-level visibility decisions made on a
// principal that already carries its memberships.
type visibilityIdentityStub struct {
	agentIdentityStub
}

var visibilityTeams = []teamRecord{
	{Slug: "team-a", Name: "Team A", Namespace: "ns-a"},
	{Slug: "team-b", Name: "Team B", Namespace: "ns-b"},
}

func (visibilityIdentityStub) ListTeams(context.Context) ([]teamRecord, error) {
	return visibilityTeams, nil
}

func (visibilityIdentityStub) GetTeamBySlug(_ context.Context, slug string) (teamRecord, bool, error) {
	for _, team := range visibilityTeams {
		if team.Slug == slug {
			return team, true, nil
		}
	}
	return teamRecord{}, false, nil
}

func (visibilityIdentityStub) ListNamespaces(context.Context) ([]map[string]any, error) {
	return []map[string]any{{"namespace": "ns-a"}, {"namespace": "ns-b"}}, nil
}

func (visibilityIdentityStub) GetNamespace(_ context.Context, namespace string) (map[string]any, bool, error) {
	switch namespace {
	case "ns-a", "ns-b":
		return map[string]any{"namespace": namespace}, true, nil
	}
	return nil, false, nil
}

func visibilityPrincipal(name string) (principal, bool) {
	switch name {
	case "admin":
		return principal{Role: roleAdmin, Subject: "admin-1"}, true
	case "member-a":
		return principal{Role: "user", Subject: "user-a", Teams: []principalTeam{
			{ID: "id-a", Slug: "team-a", Name: "Team A", Namespace: "ns-a", Role: "member"},
		}}, true
	case "member-b":
		return principal{Role: "user", Subject: "user-b", Teams: []principalTeam{
			{ID: "id-b", Slug: "team-b", Name: "Team B", Namespace: "ns-b", Role: "owner"},
		}}, true
	}
	return principal{}, false
}

func visibilityRequest(path, who string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if p, ok := visibilityPrincipal(who); ok {
		req = req.WithContext(withPrincipal(req.Context(), p))
	}
	return req
}

func decodeKeys(t *testing.T, body []byte, field, key string) []string {
	t.Helper()
	var payload map[string][]map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode %s: %v (%s)", field, err, body)
	}
	out := []string{}
	for _, entry := range payload[field] {
		if v, ok := entry[key].(string); ok {
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func TestRuntimeTeamAndNamespaceVisibility(t *testing.T) {
	t.Setenv("PLATFORM_MODE", "org")
	t.Setenv("PLATFORM_CATALOG_NAMESPACE", "catalog-x")
	t.Setenv("PLATFORM_CATALOG_NAMESPACES", "")
	t.Setenv("MCP_PLATFORM_CATALOG_NAMESPACES", "")
	server := &RuntimeServer{identity: &visibilityIdentityStub{}}

	type tc struct {
		name, who, path string
		handler         func(http.ResponseWriter, *http.Request)
		want            int
		wantList        []string // when set, slugs/namespaces expected in the list
		listField       string
		listKey         string
	}
	cases := []tc{
		{"teams list admin sees all", "admin", "/runtime/teams", server.HandleRuntimeTeams, 200, []string{"team-a", "team-b"}, "teams", "slug"},
		{"teams list member A sees only A", "member-a", "/runtime/teams", server.HandleRuntimeTeams, 200, []string{"team-a"}, "teams", "slug"},
		{"teams list member B sees only B", "member-b", "/runtime/teams", server.HandleRuntimeTeams, 200, []string{"team-b"}, "teams", "slug"},
		{"teams list no principal", "", "/runtime/teams", server.HandleRuntimeTeams, 401, nil, "", ""},

		{"team get admin any team", "admin", "/runtime/teams/team-b", server.HandleRuntimeTeamItemPath, 200, nil, "", ""},
		{"team get member own team", "member-a", "/runtime/teams/team-a", server.HandleRuntimeTeamItemPath, 200, nil, "", ""},
		{"team get member foreign team", "member-a", "/runtime/teams/team-b", server.HandleRuntimeTeamItemPath, 403, nil, "", ""},
		{"team get other member foreign team", "member-b", "/runtime/teams/team-a", server.HandleRuntimeTeamItemPath, 403, nil, "", ""},
		{"team get missing team", "member-a", "/runtime/teams/team-zzz", server.HandleRuntimeTeamItemPath, 404, nil, "", ""},
		{"team get missing team admin", "admin", "/runtime/teams/team-zzz", server.HandleRuntimeTeamItemPath, 404, nil, "", ""},
		{"team get no principal", "", "/runtime/teams/team-a", server.HandleRuntimeTeamItemPath, 401, nil, "", ""},

		{"namespaces list admin sees all plus catalog", "admin", "/runtime/namespaces", server.HandleRuntimeNamespaces, 200, []string{"catalog-x", "ns-a", "ns-b"}, "namespaces", "namespace"},
		{"namespaces list member A", "member-a", "/runtime/namespaces", server.HandleRuntimeNamespaces, 200, []string{"catalog-x", "ns-a"}, "namespaces", "namespace"},
		{"namespaces list member B", "member-b", "/runtime/namespaces", server.HandleRuntimeNamespaces, 200, []string{"catalog-x", "ns-b"}, "namespaces", "namespace"},
		{"namespaces list no principal", "", "/runtime/namespaces", server.HandleRuntimeNamespaces, 401, nil, "", ""},

		{"namespace get admin any", "admin", "/runtime/namespaces/ns-b", server.HandleRuntimeNamespaceItem, 200, nil, "", ""},
		{"namespace get member own", "member-a", "/runtime/namespaces/ns-a", server.HandleRuntimeNamespaceItem, 200, nil, "", ""},
		{"namespace get member shared catalog", "member-a", "/runtime/namespaces/catalog-x", server.HandleRuntimeNamespaceItem, 200, nil, "", ""},
		{"namespace get member foreign", "member-a", "/runtime/namespaces/ns-b", server.HandleRuntimeNamespaceItem, 403, nil, "", ""},
		{"namespace get other member foreign", "member-b", "/runtime/namespaces/ns-a", server.HandleRuntimeNamespaceItem, 403, nil, "", ""},
		{"namespace get admin missing", "admin", "/runtime/namespaces/ns-zzz", server.HandleRuntimeNamespaceItem, 404, nil, "", ""},
		{"namespace get no principal", "", "/runtime/namespaces/ns-a", server.HandleRuntimeNamespaceItem, 401, nil, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c.handler(rec, visibilityRequest(c.path, c.who))
			if rec.Code != c.want {
				t.Fatalf("%s as %q: status = %d, want %d (%s)", c.path, c.who, rec.Code, c.want, rec.Body.String())
			}
			if c.wantList != nil {
				got := decodeKeys(t, rec.Body.Bytes(), c.listField, c.listKey)
				if !reflect.DeepEqual(got, c.wantList) {
					t.Fatalf("%s as %q: visible %s = %v, want %v", c.path, c.who, c.listField, got, c.wantList)
				}
			}
		})
	}
}
