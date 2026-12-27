package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"mcp-platform-api/internal/pgtest"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/lib/pq"

	"mcp-platform-api/identity"
	"mcp-platform-api/internal/platformstore"
	"mcp-platform-api/registry"
	"mcp-runtime/pkg/passport"
	"mcp-runtime/pkg/passport/passporttest"
	"mcp-runtime/pkg/policy"
	"mcp-runtime/pkg/sessionstate"
)

// deactivationRig serves the real account-lifecycle handler, the real passport
// authenticator and the real registry authorization handler over HTTP, backed
// by a real platformstore on an isolated Postgres schema. It is not the
// platform-api router (package main cannot be imported); the full router stays
// covered by the live E2E representative case.
type deactivationRig struct {
	store  *platformstore.Store
	db     *sql.DB
	server *httptest.Server
}

type storeKeyResolver struct{ store *platformstore.Store }

func (r storeKeyResolver) ResolveAPIKey(ctx context.Context, raw string) (passport.Principal, bool, error) {
	return r.store.AuthenticateUserAPIKey(ctx, raw)
}

func deactivationDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("MCP_PLATFORM_TEST_POSTGRES_DSN")
	if dsn == "" {
		dsn = os.Getenv("PLATFORM_SESSION_TEST_DSN")
	}
	if dsn == "" {
		if os.Getenv("MCP_REQUIRE_POSTGRES_TESTS") == "1" {
			t.Fatal("MCP_REQUIRE_POSTGRES_TESTS=1 but MCP_PLATFORM_TEST_POSTGRES_DSN is unset")
		}
		t.Skip("set MCP_PLATFORM_TEST_POSTGRES_DSN for disposable local Postgres")
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		t.Fatal("integration database must use a localhost PostgreSQL URL")
	}
	return dsn
}

func newDeactivationRig(t *testing.T) *deactivationRig {
	t.Helper()
	dsn := deactivationDSN(t)
	u, _ := url.Parse(dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	admin, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "acct_deact_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err = pgtest.EnsureUUIDExtension(ctx, admin); err != nil {
		t.Fatal(err)
	}
	if _, err = admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema+",public")
	u.RawQuery = q.Encode()
	signer, verifier := passporttest.NewKeys(t)
	store, err := platformstore.Open(ctx, u.String(), signer, verifier)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("postgres", u.String())
	if err != nil {
		t.Fatal(err)
	}
	auth := passport.Authenticator{Verifier: verifier, Audience: passport.AudiencePlatform, UserKeyResolver: storeKeyResolver{store}, Principals: store}
	cfg := registry.NewAuthzConfigFromEnv()
	mux := http.NewServeMux()
	mux.Handle("/auth/me", auth.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := passport.FromContext(r.Context())
		_ = json.NewEncoder(w).Encode(map[string]string{"id": p.UserID()})
	})))
	mux.Handle("/api/v1/users/", auth.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		identity.HandleUserLifecycle(w, r, store)
	})))
	mux.HandleFunc("/registry/authz", func(w http.ResponseWriter, r *http.Request) {
		registry.HandleAuthz(w, r, registry.Dependencies{
			AuthenticateRequest: func(r *http.Request) (passport.Principal, bool, error) {
				if p, ok, err := auth.AuthenticateRequest(r); err != nil || ok {
					return p, ok, err
				}
				username, password, ok := r.BasicAuth()
				if !ok {
					return passport.Principal{}, false, nil
				}
				return store.AuthenticateRegistryCredential(r.Context(), username, password)
			},
			RegistryCredentialAuthenticator: store,
			RegistryAuthzSettings:           func() *registry.AuthzConfig { return cfg },
			PrincipalCanAccessRegistryPath: func(p passport.Principal, r *http.Request) bool {
				return registry.PrincipalCanAccessRegistryPath(p, r, cfg)
			},
		})
	})
	server := httptest.NewServer(mux)
	t.Cleanup(func() {
		server.Close()
		db.Close()
		_ = store.Close()
		if _, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("clean test schema: %v", err)
		}
		admin.Close()
	})
	return &deactivationRig{store: store, db: db, server: server}
}

func (g *deactivationRig) do(t *testing.T, method, path string, header map[string]string, basic ...string) int {
	t.Helper()
	req, err := http.NewRequest(method, g.server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	if len(basic) == 2 {
		req.SetBasicAuth(basic[0], basic[1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func bearerHeader(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token}
}

func TestAccountDeactivationRejectsEveryCredentialAndTombstonesSessionsOverHTTP(t *testing.T) {
	g := newDeactivationRig(t)
	ctx := t.Context()
	admin, err := g.store.CreatePasswordUser(ctx, "admin@example.test", "password-for-test", "admin")
	if err != nil {
		t.Fatal(err)
	}
	adminToken, err := g.store.CreateAccessToken(admin, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := g.store.CreatePasswordUser(ctx, "owner@example.test", "password-for-test", "user")
	if err != nil {
		t.Fatal(err)
	}
	team, err := g.store.CreateTeam(ctx, "cleanup", "Cleanup", owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	user, _, err := g.store.CreateTeamUser(ctx, team.Slug, "temporary@example.test", "password-for-test", "member")
	if err != nil {
		t.Fatal(err)
	}
	bearer, err := g.store.CreateAccessToken(user, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, apiKey, err := g.store.CreateUserAPIKey(ctx, user.ID, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	_, registryKey, err := g.store.CreateRegistryCredential(ctx, user.ID, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	item := sessionstate.Session{ID: "tenant/sess", Namespace: "tenant", ServerNamespace: "tenant", ServerName: "server", ServerUID: "generation-1", UID: "session-uid", Binding: policy.Binding{Name: "sess", Namespace: "tenant", HumanID: policy.HumanID(user.ID), ConsentedTrust: "low"}, CreatedAt: time.Unix(1000, 0).UTC()}
	if _, err = g.store.PutSession(ctx, item); err != nil {
		t.Fatal(err)
	}
	server := sessionstate.Server{Namespace: item.ServerNamespace, Name: item.ServerName, UID: item.ServerUID}
	snapshot, err := g.store.SessionSnapshot(ctx, server)
	if err != nil {
		t.Fatal(err)
	}
	registryPath := map[string]string{"X-Forwarded-Uri": "/v2/" + team.Slug + "/demo/blobs/sha256:abc"}
	probes := map[string]func() int{
		"bearer /auth/me":  func() int { return g.do(t, http.MethodGet, "/auth/me", bearerHeader(bearer)) },
		"api key /auth/me": func() int { return g.do(t, http.MethodGet, "/auth/me", map[string]string{"x-api-key": apiKey}) },
		"bearer registry": func() int {
			return g.do(t, http.MethodGet, "/registry/authz", mergeHeaders(bearerHeader(bearer), registryPath))
		},
		"api key registry": func() int {
			return g.do(t, http.MethodGet, "/registry/authz", mergeHeaders(map[string]string{"x-api-key": apiKey}, registryPath))
		},
		"registry credential": func() int { return g.do(t, http.MethodGet, "/registry/authz", registryPath, user.Email, registryKey) },
	}
	for name, probe := range probes {
		want := http.StatusOK
		if strings.Contains(name, "registry") {
			want = http.StatusNoContent
		}
		if got := probe(); got != want {
			t.Fatalf("%s before deactivation = %d, want %d", name, got, want)
		}
	}

	if got := g.do(t, http.MethodPost, "/api/v1/users/"+user.ID+"/deactivate", bearerHeader(bearer)); got != http.StatusForbidden {
		t.Fatalf("member deactivating an account = %d, want 403", got)
	}
	if got := g.do(t, http.MethodPost, "/api/v1/users/"+user.ID+"/deactivate", bearerHeader(adminToken)); got != http.StatusOK {
		t.Fatalf("admin deactivation = %d, want 200", got)
	}
	for name, probe := range probes {
		if got := probe(); got != http.StatusUnauthorized {
			t.Errorf("%s after deactivation = %d, want 401", name, got)
		}
	}
	// Repeating the idempotent command stays successful.
	if got := g.do(t, http.MethodPost, "/api/v1/users/"+user.ID+"/deactivate", bearerHeader(adminToken)); got != http.StatusOK {
		t.Fatalf("repeat deactivation = %d, want 200", got)
	}

	stored, ok, err := g.store.GetSession(ctx, item.Namespace, string(item.Binding.Name))
	if err != nil || !ok || !stored.Binding.Revoked || stored.RevocationCause != "user_deactivated" {
		t.Fatalf("session=%+v ok=%t err=%v", stored, ok, err)
	}
	changes, err := g.store.SessionChanges(ctx, server, snapshot.Epoch, snapshot.Sequence)
	if err != nil || len(changes.Changes) != 1 || changes.Changes[0].Operation != "delete" || changes.Changes[0].ID != item.ID {
		t.Fatalf("session change log=%+v err=%v", changes, err)
	}
	var revokedKeys, revokedRegistry int
	if err = g.db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM api_keys WHERE user_id=$1 AND revoked),(SELECT COUNT(*) FROM registry_credentials WHERE user_id=$1 AND revoked)`, user.ID).Scan(&revokedKeys, &revokedRegistry); err != nil || revokedKeys != 1 || revokedRegistry != 1 {
		t.Fatalf("revoked api keys=%d registry credentials=%d err=%v", revokedKeys, revokedRegistry, err)
	}
	logs, err := g.store.ListAuditLogs(ctx, platformstore.OperationsFilter{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	successes := 0
	for _, entry := range logs {
		if entry.Action == "user_deactivate" && entry.Resource == user.ID && entry.Status == "success" && entry.UserID == admin.ID {
			successes++
		}
	}
	if successes != 2 {
		t.Fatalf("deactivation audit rows=%d, want 2 (one per request); logs=%+v", successes, logs)
	}
}

func mergeHeaders(parts ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, part := range parts {
		for k, v := range part {
			out[k] = v
		}
	}
	return out
}

func TestAccountDeactivationRefusesStrandingAuthorityOverHTTP(t *testing.T) {
	g := newDeactivationRig(t)
	ctx := t.Context()
	admin, err := g.store.CreatePasswordUser(ctx, "admin@example.test", "password-for-test", "admin")
	if err != nil {
		t.Fatal(err)
	}
	adminToken, err := g.store.CreateAccessToken(admin, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := g.store.CreatePasswordUser(ctx, "owner@example.test", "password-for-test", "user")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = g.store.CreateTeam(ctx, "owned", "Owned", owner.ID); err != nil {
		t.Fatal(err)
	}
	ownerToken, err := g.store.CreateAccessToken(owner, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, id string
	}{{"signed-in administrator", admin.ID}, {"sole team owner", owner.ID}} {
		if got := g.do(t, http.MethodPost, "/api/v1/users/"+tc.id+"/deactivate", bearerHeader(adminToken)); got != http.StatusConflict {
			t.Fatalf("%s deactivation = %d, want 409", tc.name, got)
		}
	}
	if got := g.do(t, http.MethodPost, "/api/v1/users/"+uuid.NewString()+"/deactivate", bearerHeader(adminToken)); got != http.StatusNotFound {
		t.Fatalf("unknown user deactivation = %d, want 404", got)
	}
	if got := g.do(t, http.MethodPost, "/api/v1/users/not-a-uuid/deactivate", bearerHeader(adminToken)); got != http.StatusBadRequest {
		t.Fatalf("malformed id deactivation = %d, want 400", got)
	}
	for name, token := range map[string]string{"admin": adminToken, "owner": ownerToken} {
		if got := g.do(t, http.MethodGet, "/auth/me", bearerHeader(token)); got != http.StatusOK {
			t.Fatalf("%s refused after rejected deactivation = %d", name, got)
		}
	}
}

func TestAccountDeactivationFailureRollsBackOverHTTP(t *testing.T) {
	g := newDeactivationRig(t)
	ctx := t.Context()
	admin, err := g.store.CreatePasswordUser(ctx, "admin@example.test", "password-for-test", "admin")
	if err != nil {
		t.Fatal(err)
	}
	adminToken, err := g.store.CreateAccessToken(admin, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	user, err := g.store.CreatePasswordUser(ctx, "user@example.test", "password-for-test", "user")
	if err != nil {
		t.Fatal(err)
	}
	userToken, err := g.store.CreateAccessToken(user, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, apiKey, err := g.store.CreateUserAPIKey(ctx, user.ID, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = g.db.ExecContext(ctx, `CREATE FUNCTION reject_deactivation_audit() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN IF NEW.action='user_deactivate' THEN RAISE EXCEPTION 'audit unavailable'; END IF; RETURN NEW; END$$;
 CREATE TRIGGER reject_deactivation_audit BEFORE INSERT ON audit_logs FOR EACH ROW EXECUTE FUNCTION reject_deactivation_audit()`); err != nil {
		t.Fatal(err)
	}
	if got := g.do(t, http.MethodPost, "/api/v1/users/"+user.ID+"/deactivate", bearerHeader(adminToken)); got != http.StatusInternalServerError {
		t.Fatalf("deactivation with unavailable audit = %d, want 500", got)
	}
	if got := g.do(t, http.MethodGet, "/auth/me", bearerHeader(userToken)); got != http.StatusOK {
		t.Fatalf("bearer after rolled-back deactivation = %d, want 200", got)
	}
	if got := g.do(t, http.MethodGet, "/auth/me", map[string]string{"x-api-key": apiKey}); got != http.StatusOK {
		t.Fatalf("api key after rolled-back deactivation = %d, want 200", got)
	}
	var deactivated int
	if err = g.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE id=$1 AND deleted_at IS NOT NULL`, user.ID).Scan(&deactivated); err != nil || deactivated != 0 {
		t.Fatalf("account tombstoned despite failure: %d err=%v", deactivated, err)
	}
}
