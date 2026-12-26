package main

// In-process platform-api harness: the real router (registerRoutes, the same
// authenticator constructor main uses) served on httptest over a Postgres
// store in a private schema. No Kubernetes is involved. It is Postgres-gated
// like the other store tests (see internal/pgtest).
//
// It lives in package main, not a sibling test/harness package, because the
// router and apiServer are unexported main-package types and a main package
// cannot be imported.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mcp-platform-api/internal/pgtest"
	"mcp-platform-api/internal/platformstore"
	"mcp-runtime/pkg/passport/passporttest"
	"mcp-runtime/pkg/sessionstate"
)

const (
	harnessInternalToken = "harness-internal-token"
	harnessAdminEmail    = "admin@harness.test"
	harnessAdminPassword = "harness-admin-password"
	harnessDefaultPasswd = "harness-user-password"
)

type platformHarness struct {
	t      *testing.T
	URL    string
	Store  *platformStore
	Server *apiServer
}

// startPlatform skips (or fails under MCP_REQUIRE_POSTGRES_TESTS=1) without the
// shared Postgres DSN.
func startPlatform(t *testing.T) *platformHarness {
	t.Helper()
	dsn := pgtest.SchemaDSN(t)
	signer, verifier := passporttest.NewKeys(t)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	store, err := newPlatformStore(ctx, dsn, signer, verifier)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	srv := &apiServer{
		platform:          store,
		userKeys:          store,
		registryAuth:      store,
		internalAuthToken: harnessInternalToken,
	}
	srv.authentic = srv.newAuthenticator(store, signer, verifier)
	mux := http.NewServeMux()
	srv.registerRoutes(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	h := &platformHarness{t: t, URL: ts.URL, Store: store, Server: srv}
	if _, err := store.CreatePasswordUser(ctx, harnessAdminEmail, harnessAdminPassword, platformstore.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	return h
}

// Do sends a JSON request. headers are name, value pairs. It returns the status
// and body.
func (h *platformHarness) Do(method, path string, body any, headers ...string) (int, []byte) {
	h.t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			h.t.Fatal(err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(h.t.Context(), method, h.URL+path, rdr)
	if err != nil {
		h.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("content-type", "application/json")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		h.t.Fatal(err)
	}
	return resp.StatusCode, out
}

func bearerHeader(token string) []string { return []string{"authorization", "Bearer " + token} }

// Login returns a platform access token for the password account.
func (h *platformHarness) Login(email, password string) string {
	h.t.Helper()
	status, body := h.Do(http.MethodPost, "/api/v1/auth/login", map[string]string{"email": email, "password": password})
	if status != http.StatusOK {
		h.t.Fatalf("login %s = %d %s", email, status, body)
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.AccessToken == "" {
		h.t.Fatalf("login response %s: %v", body, err)
	}
	return out.AccessToken
}

// AdminLogin logs in as the bootstrap administrator.
func (h *platformHarness) AdminLogin() string {
	h.t.Helper()
	return h.Login(harnessAdminEmail, harnessAdminPassword)
}

// CreateUser creates a password user through the admin API and returns its id.
func (h *platformHarness) CreateUser(adminToken, email, role string) string {
	h.t.Helper()
	status, body := h.Do(http.MethodPost, "/api/v1/users", map[string]string{"email": email, "password": harnessDefaultPasswd, "role": role}, bearerHeader(adminToken)...)
	if status != http.StatusCreated {
		h.t.Fatalf("create user %s = %d %s", email, status, body)
	}
	var out struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.User.ID == "" {
		h.t.Fatalf("create user response %s: %v", body, err)
	}
	return out.User.ID
}

// CreateTeam creates a team through the store, which is the same call the
// internal identity route makes; team creation has no public HTTP route.
func (h *platformHarness) CreateTeam(slug, ownerID string) platformstore.Team {
	h.t.Helper()
	team, err := h.Store.CreateTeam(h.t.Context(), slug, strings.ToUpper(slug[:1])+slug[1:], ownerID)
	if err != nil {
		h.t.Fatal(err)
	}
	return team
}

// IssueAPIKey issues a user API key with the caller's token and returns its id
// and one-time cleartext value.
func (h *platformHarness) IssueAPIKey(token, name string) (id, key string) {
	h.t.Helper()
	status, body := h.Do(http.MethodPost, "/api/v1/user/api-keys", map[string]string{"name": name}, bearerHeader(token)...)
	if status != http.StatusCreated {
		h.t.Fatalf("issue key = %d %s", status, body)
	}
	var out struct {
		Key struct {
			ID string `json:"id"`
		} `json:"key"`
		APIKey string `json:"api_key"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.Key.ID == "" || out.APIKey == "" {
		h.t.Fatalf("issue key response: %v", err)
	}
	return out.Key.ID, out.APIKey
}

// RevokeAPIKey revokes one of the caller's keys.
func (h *platformHarness) RevokeAPIKey(token, id string) {
	h.t.Helper()
	if status, body := h.Do(http.MethodDelete, "/api/v1/user/api-keys/"+id, nil, bearerHeader(token)...); status != http.StatusOK {
		h.t.Fatalf("revoke key = %d %s", status, body)
	}
}

// WithKey returns the request header carrying a user API key.
func WithKey(key string) []string { return []string{"x-api-key", key} }

func (h *platformHarness) internal() []string { return bearerHeader(harnessInternalToken) }

// PutSession issues (stores) a session through the control-plane access API and
// returns the raw status and body so callers can assert on rejections too.
func (h *platformHarness) PutSession(s sessionstate.Session) (int, []byte) {
	h.t.Helper()
	return h.Do(http.MethodPost, sessionstate.AccessPath, s, h.internal()...)
}

// RevokeSession sets or clears a session's revoked flag.
func (h *platformHarness) RevokeSession(namespace, name string, revoked bool, cause string) int {
	h.t.Helper()
	status, _ := h.Do(http.MethodPatch, sessionstate.AccessPath+"/"+namespace+"/"+name, sessionstate.RevokeRequest{Revoked: revoked, Cause: cause}, h.internal()...)
	return status
}
