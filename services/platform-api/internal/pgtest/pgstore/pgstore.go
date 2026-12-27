// Package pgstore opens a platformstore.Store on an isolated pgtest schema.
// It is separate from pgtest because platformstore's own in-package tests use
// pgtest and must not import platformstore through it.
package pgstore

import (
	"testing"

	"mcp-platform-api/internal/pgtest"
	"mcp-platform-api/internal/platformstore"
	"mcp-runtime/pkg/passport/passporttest"
)

// OpenSchema returns a store backed by a fresh per-test schema, opened with
// throwaway passport keys, and closed (then dropped) in t.Cleanup.
func OpenSchema(t testing.TB) *platformstore.Store {
	t.Helper()
	dsn := pgtest.SchemaDSN(t)
	signer, verifier := passporttest.NewKeys(t)
	s, err := platformstore.Open(t.Context(), dsn, signer, verifier)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}
