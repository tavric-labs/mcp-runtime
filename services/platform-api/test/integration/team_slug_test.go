package integration

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	_ "github.com/lib/pq"

	"mcp-platform-api/internal/pgtest"
	"mcp-platform-api/internal/platformstore"
	"mcp-runtime/pkg/passport/passporttest"
	"mcp-runtime/pkg/registryauth"
)

// This opt-in test owns an isolated schema in a disposable local Postgres.
// Never use a production database to exercise schema migrations.
func TestTeamSlugCanBeReusedAfterProvisioningRollback(t *testing.T) {
	dsn := pgtest.SchemaDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	integrationSigner, integrationVerifier := passporttest.NewKeys(t)
	store, err := platformstore.Open(ctx, dsn, integrationSigner, integrationVerifier)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	// Recreate the legacy inline UNIQUE constraint, then re-open to exercise
	// the real upgrade migration rather than only the fresh-install schema.
	// The DSN's search_path resolves the unqualified table to the test schema.
	if _, err := db.ExecContext(ctx, "ALTER TABLE teams ADD CONSTRAINT teams_slug_key UNIQUE (slug)"); err != nil {
		t.Fatal(err)
	}
	store, err = platformstore.Open(ctx, dsn, integrationSigner, integrationVerifier)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	first, err := store.CreateTeam(ctx, "examples", "Examples", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateTeam(ctx, "examples", "Duplicate", ""); err == nil {
		t.Fatal("an active team slug must remain unique")
	}
	if err := store.DeleteTeamBySlug(ctx, "examples"); err != nil {
		t.Fatal(err)
	}
	second, err := store.CreateTeam(ctx, "examples", "Retry", "")
	if err != nil {
		t.Fatalf("team retry after rollback failed: %v", err)
	}
	if first.ID == second.ID || first.Namespace != second.Namespace {
		t.Fatalf("retry should create a new team in the same derived namespace: first=%#v second=%#v", first, second)
	}
	active, ok, err := store.GetTeamBySlug(ctx, "examples")
	if err != nil || !ok || active.ID != second.ID {
		t.Fatalf("active team = %#v, found=%t, error=%v", active, ok, err)
	}
}

func TestRegistryPullCredentialsRevocationAndExpiry(t *testing.T) {
	dsn := pgtest.SchemaDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	integrationSigner, integrationVerifier := passporttest.NewKeys(t)
	store, err := platformstore.Open(ctx, dsn, integrationSigner, integrationVerifier)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defer store.Close()
	credential, err := store.CreateRegistryPullCredential(ctx, registryauth.PullScope{Namespace: "mcp-team-acme", Prefixes: []string{"acme"}, Repositories: []string{"mcp-gateway"}})
	if err != nil {
		t.Fatal(err)
	}
	scope, valid, err := store.AuthenticateRegistryPullCredential(ctx, credential.Username, credential.Password)
	if err != nil || !valid || !scope.Allows("acme/app") || !scope.Allows("mcp-gateway") || scope.Allows("other/app") {
		t.Fatal("incorrect persisted scope")
	}
	if _, valid, err := store.AuthenticateRegistryPullCredential(ctx, "mcp-pull-mcp-team-other", credential.Password); err != nil || valid {
		t.Fatal("credential not username-bound")
	}
	var stored string
	if err := db.QueryRowContext(ctx, "SELECT key_hash FROM registry_pull_credentials WHERE id=$1", credential.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == credential.Password || strings.Contains(stored, "mcpp_") {
		t.Fatal("plaintext credential persisted")
	}
	if err := store.RevokeRegistryPullCredential(ctx, credential.ID); err != nil {
		t.Fatal(err)
	}
	if _, valid, err := store.AuthenticateRegistryPullCredential(ctx, credential.Username, credential.Password); err != nil || valid {
		t.Fatal("revoked credential accepted")
	}
	credential, err = store.CreateRegistryPullCredential(ctx, registryauth.PullScope{Namespace: "mcp-team-acme"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE registry_pull_credentials SET expires_at=now()-interval '1 second' WHERE id=$1", credential.ID); err != nil {
		t.Fatal(err)
	}
	if _, valid, err := store.AuthenticateRegistryPullCredential(ctx, credential.Username, credential.Password); err != nil || valid {
		t.Fatal("expired credential accepted")
	}
}
