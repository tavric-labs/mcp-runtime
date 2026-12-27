package platformstore

import (
	"database/sql"
	"testing"

	"mcp-platform-api/internal/pgtest"
	"mcp-runtime/pkg/passport/passporttest"
)

// schemaStore returns a Store migrated into a private per-test schema (see
// pgtest) together with its raw connection, for tests that insert fixtures
// directly. It skips without the shared Postgres DSN.
func schemaStore(t *testing.T) (*Store, *sql.DB) {
	t.Helper()
	dsn := pgtest.SchemaDSN(t)
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	signer, verifier := passporttest.NewKeys(t)
	s := &Store{db: db, signer: signer, verifier: verifier}
	if err := s.migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.initializeSessions(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s, db
}
