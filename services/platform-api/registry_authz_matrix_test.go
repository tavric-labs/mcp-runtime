package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Registry authorization matrix: principal x path class x platform mode over
// the real handleRegistryAuthz and registry.PrincipalCanAccessRegistryPath.
// Expected outcomes are written out explicitly per cell, not derived from the
// production rules, so a regression in either direction fails a named row.

type registryPrincipalKind string

const (
	rpStaticAdmin registryPrincipalKind = "static-admin-key"
	rpUserAPIKey  registryPrincipalKind = "user-api-key"
	rpCredTeamA   registryPrincipalKind = "registry-credential-team-a"
	rpCredTeamB   registryPrincipalKind = "registry-credential-team-b"
	rpAnonymous   registryPrincipalKind = "anonymous"
)

type registryPathClass string

const (
	pcPersonal    registryPathClass = "personal"
	pcTeamSlug    registryPathClass = "team-slug"
	pcTeamNS      registryPathClass = "team-namespace"
	pcForeignSlug registryPathClass = "foreign-slug"
	pcCatalog     registryPathClass = "catalog"
	pcMountForeig registryPathClass = "blob-mount-from-foreign"
	pcOrgAlias    registryPathClass = "org-alias"
)

var registryMatrixPrincipals = []registryPrincipalKind{rpStaticAdmin, rpUserAPIKey, rpCredTeamA, rpCredTeamB, rpAnonymous}

var registryMatrixPaths = []registryPathClass{pcPersonal, pcTeamSlug, pcTeamNS, pcForeignSlug, pcCatalog, pcMountForeig, pcOrgAlias}

var registryMatrixModes = []string{"org", "public"}

// Team A is "team-a" / "mcp-team-team-a"; team B is "team-b". Both the user API
// key and credential A belong to team A only.
var registryMatrixExpect = map[registryPrincipalKind]map[registryPathClass]int{
	rpStaticAdmin: {pcPersonal: 204, pcTeamSlug: 204, pcTeamNS: 204, pcForeignSlug: 204, pcCatalog: 204, pcMountForeig: 204, pcOrgAlias: 204},
	rpUserAPIKey:  {pcPersonal: 403, pcTeamSlug: 204, pcTeamNS: 204, pcForeignSlug: 403, pcCatalog: 403, pcMountForeig: 403, pcOrgAlias: 204},
	rpCredTeamA:   {pcPersonal: 403, pcTeamSlug: 204, pcTeamNS: 204, pcForeignSlug: 403, pcCatalog: 403, pcMountForeig: 403, pcOrgAlias: 204},
	rpCredTeamB:   {pcPersonal: 403, pcTeamSlug: 403, pcTeamNS: 403, pcForeignSlug: 204, pcCatalog: 403, pcMountForeig: 403, pcOrgAlias: 204},
	rpAnonymous:   {pcPersonal: 401, pcTeamSlug: 401, pcTeamNS: 401, pcForeignSlug: 401, pcCatalog: 401, pcMountForeig: 401, pcOrgAlias: 401},
}

type registryPathRequest struct {
	method string
	uri    string
}

var registryMatrixRequests = map[registryPathClass]registryPathRequest{
	pcPersonal:    {http.MethodGet, "/v2/user-1/demo/manifests/latest"},
	pcTeamSlug:    {http.MethodGet, "/v2/team-a/demo/manifests/latest"},
	pcTeamNS:      {http.MethodGet, "/v2/mcp-team-team-a/demo/manifests/latest"},
	pcForeignSlug: {http.MethodGet, "/v2/team-b/demo/manifests/latest"},
	pcCatalog:     {http.MethodGet, "/v2/_catalog"},
	// Destination is team A's own repository; only the mount source is foreign.
	pcMountForeig: {http.MethodPost, "/v2/team-a/demo/blobs/uploads/?mount=sha256:abc&from=team-b/demo"},
	pcOrgAlias:    {http.MethodGet, "/v2/org/demo/manifests/latest"},
}

func newRegistryMatrixServer(t *testing.T, mode string) *apiServer {
	t.Helper()
	t.Setenv("PLATFORM_MODE", mode)
	t.Setenv("MCP_PLATFORM_MODE", "")
	t.Setenv("PLATFORM_CATALOG_NAMESPACE", "")
	t.Setenv("MCP_PLATFORM_CATALOG_NAMESPACE", "")
	t.Setenv("PLATFORM_ORG_NAMESPACE", "")
	t.Setenv("PLATFORM_CATALOG_NAMESPACES", "")
	t.Setenv("MCP_PLATFORM_CATALOG_NAMESPACES", "")

	teamA := principalTeam{Slug: "team-a", Namespace: "mcp-team-team-a", Role: teamRoleMember}
	teamB := principalTeam{Slug: "team-b", Namespace: "mcp-team-team-b", Role: teamRoleMember}
	srv := &apiServer{
		apiKeys:      map[string]struct{}{"static-admin": {}},
		adminAPIKeys: map[string]struct{}{"static-admin": {}},
		userKeys: &fakeUserAPIKeyStore{ok: true, principal: principal{
			Role: roleUser, Subject: "user-1", Namespace: "user-1", AuthType: "user_api_key",
			Teams: []principalTeam{teamA},
		}},
		registryAuth: &matrixRegistryCredentials{creds: map[string]principal{
			"mcpr_team_a": {Role: roleUser, Subject: "user-a", AuthType: "registry_basic", Teams: []principalTeam{teamA}},
			"mcpr_team_b": {Role: roleUser, Subject: "user-b", AuthType: "registry_basic", Teams: []principalTeam{teamB}},
		}},
	}
	testAuthenticator(srv)
	return srv
}

type matrixRegistryCredentials struct {
	creds map[string]principal
}

func (m *matrixRegistryCredentials) AuthenticateRegistryCredential(_ context.Context, _, password string) (principal, bool, error) {
	p, ok := m.creds[password]
	return p, ok, nil
}

func applyRegistryMatrixPrincipal(req *http.Request, kind registryPrincipalKind) {
	switch kind {
	case rpStaticAdmin:
		req.Header.Set("x-api-key", "static-admin")
	case rpUserAPIKey:
		req.Header.Set("x-api-key", "mcpu_user")
	case rpCredTeamA:
		req.SetBasicAuth("user-a", "mcpr_team_a")
	case rpCredTeamB:
		req.SetBasicAuth("user-b", "mcpr_team_b")
	case rpAnonymous:
	}
}

func TestRegistryAuthzMatrix(t *testing.T) {
	for _, mode := range registryMatrixModes {
		for _, kind := range registryMatrixPrincipals {
			for _, class := range registryMatrixPaths {
				mode, kind, class := mode, kind, class
				t.Run(mode+"/"+string(kind)+"/"+string(class), func(t *testing.T) {
					srv := newRegistryMatrixServer(t, mode)
					pr := registryMatrixRequests[class]
					req := httptest.NewRequest(pr.method, "/api/v1/registry/authz", nil)
					req.Header.Set("X-Forwarded-Uri", pr.uri)
					req.Header.Set("X-Forwarded-Method", pr.method)
					applyRegistryMatrixPrincipal(req, kind)
					rec := httptest.NewRecorder()
					srv.handleRegistryAuthz(rec, req)

					want := registryMatrixExpect[kind][class]
					if rec.Code != want {
						t.Fatalf("status = %d, want %d body=%s", rec.Code, want, rec.Body.String())
					}
					challenge := rec.Header().Get("WWW-Authenticate")
					if want == http.StatusUnauthorized {
						if challenge != `Basic realm="mcp-runtime-registry"` {
							t.Fatalf("WWW-Authenticate = %q, want registry Basic challenge", challenge)
						}
					} else if challenge != "" {
						t.Fatalf("unexpected WWW-Authenticate %q on status %d", challenge, rec.Code)
					}
				})
			}
		}
	}
}

// TestRegistryAuthzMatrixIsComplete keeps the expectation table total: every
// principal kind and path class has a row and a request, so adding one to the
// lists without an expectation fails here instead of being silently skipped.
func TestRegistryAuthzMatrixIsComplete(t *testing.T) {
	if len(registryMatrixModes) != 2 {
		t.Fatalf("modes = %v, want org and public", registryMatrixModes)
	}
	if len(registryMatrixExpect) != len(registryMatrixPrincipals) {
		t.Fatalf("expectation principals = %d, want %d", len(registryMatrixExpect), len(registryMatrixPrincipals))
	}
	for _, kind := range registryMatrixPrincipals {
		row, ok := registryMatrixExpect[kind]
		if !ok {
			t.Fatalf("principal %q has no expectation row", kind)
		}
		if len(row) != len(registryMatrixPaths) {
			t.Fatalf("principal %q has %d cells, want %d", kind, len(row), len(registryMatrixPaths))
		}
		for _, class := range registryMatrixPaths {
			if _, ok := row[class]; !ok {
				t.Fatalf("principal %q missing path class %q", kind, class)
			}
		}
	}
	for _, class := range registryMatrixPaths {
		if _, ok := registryMatrixRequests[class]; !ok {
			t.Fatalf("path class %q has no request", class)
		}
	}
	for _, kind := range []registryPrincipalKind{rpStaticAdmin, rpUserAPIKey, rpCredTeamA, rpCredTeamB, rpAnonymous} {
		found := false
		for _, k := range registryMatrixPrincipals {
			found = found || k == kind
		}
		if !found {
			t.Fatalf("principal kind %q not in matrix", kind)
		}
	}
}
