// Package pgtest provisions disposable Postgres schemas and databases for
// tests. It deliberately imports no platform packages so in-package tests of
// platformstore, accessintent and workloadintent can use it without an import
// cycle; pgtest/pgstore layers the opened platformstore on top.
//
// All Postgres-backed tests read one DSN, MCP_PLATFORM_TEST_POSTGRES_DSN, which
// must be a localhost URL for a disposable server. Without it a test skips,
// unless MCP_REQUIRE_POSTGRES_TESTS=1, in which case it fails so CI cannot
// silently skip the database suites.
package pgtest

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

const (
	// DSNEnv is the single DSN every Postgres-backed test reads.
	DSNEnv = "MCP_PLATFORM_TEST_POSTGRES_DSN"
	// RequireEnv, when "1", turns a missing DSN into a test failure.
	RequireEnv = "MCP_REQUIRE_POSTGRES_TESTS"
)

// legacyDSNEnvs are accepted only as fallbacks while callers migrate.
var legacyDSNEnvs = []string{
	"PLATFORM_SESSION_TEST_DSN",
	"MCP_PLATFORM_ACCESS_INTENT_TEST_POSTGRES_DSN",
	"MCP_PLATFORM_WORKLOAD_INTENT_TEST_POSTGRES_DSN",
	"MCP_PLATFORM_TEAM_INTENT_TEST_POSTGRES_DSN",
}

// Skipper is the subset of testing.TB the guard needs; tests use a fake to
// observe the fatal/skip decision.
type Skipper interface {
	Helper()
	Skip(args ...any)
	Fatal(args ...any)
}

// DSN returns the admin DSN, skipping (or failing under RequireEnv) when it is
// unset and failing when it is not a localhost PostgreSQL URL.
func DSN(t Skipper) string {
	t.Helper()
	return resolve(t, os.Getenv)
}

func resolve(t Skipper, getenv func(string) string) string {
	t.Helper()
	dsn := strings.TrimSpace(getenv(DSNEnv))
	for _, name := range legacyDSNEnvs {
		if dsn != "" {
			break
		}
		dsn = strings.TrimSpace(getenv(name))
	}
	if dsn == "" {
		msg := "set " + DSNEnv + " to a disposable local PostgreSQL URL"
		if getenv(RequireEnv) == "1" {
			t.Fatal(msg + " (" + RequireEnv + "=1 forbids skipping Postgres tests)")
		} else {
			t.Skip(msg)
		}
		return ""
	}
	if _, err := validate(dsn); err != nil {
		t.Fatal(err)
	}
	return dsn
}

func validate(dsn string) (*url.URL, error) {
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		return nil, fmt.Errorf("integration database must use a localhost PostgreSQL URL")
	}
	if q := u.Query(); q.Has("host") || q.Has("hostaddr") || q.Has("dbname") || q.Has("service") {
		return nil, fmt.Errorf("integration database URL must use the hostname and database in its authority and path")
	}
	return u, nil
}

// EnsureUUIDExtension installs uuid-ossp into the public schema exactly once per
// database. CREATE EXTENSION without a schema installs into the first schema on
// the search_path, which in these tests is a throwaway per-test schema that is
// dropped CASCADE (taking the extension, and uuid_generate_v4, with it). An
// advisory lock keeps concurrent tests from racing the install.
func EnsureUUIDExtension(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(727274)`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `CREATE EXTENSION IF NOT EXISTS "uuid-ossp" SCHEMA public`); err != nil {
		return err
	}
	return tx.Commit()
}

// SchemaDSN creates a uuid-named schema, returns a DSN whose search_path is that
// schema (then public) and drops the schema in t.Cleanup.
func SchemaDSN(t testing.TB) string {
	t.Helper()
	dsn := DSN(t)
	u, err := validate(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "pgtest_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := EnsureUUIDExtension(t.Context(), admin); err != nil {
		_ = admin.Close()
		t.Fatal(err)
	}
	if _, err := admin.ExecContext(t.Context(), `CREATE SCHEMA `+pq.QuoteIdentifier(schema)); err != nil {
		_ = admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(ctx, `DROP SCHEMA `+pq.QuoteIdentifier(schema)+` CASCADE`); err != nil {
			t.Errorf("drop test schema: %v", err)
		}
		_ = admin.Close()
	})
	q := u.Query()
	q.Set("search_path", schema+",public")
	u.RawQuery = q.Encode()
	return u.String()
}

// DatabaseDSN creates a whole database for suites whose code owns fixed schema
// names (team intent, river) and so cannot share a database. It drops it in
// t.Cleanup.
func DatabaseDSN(t testing.TB) string {
	t.Helper()
	dsn := DSN(t)
	u, err := validate(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	database := "pgtest_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.ExecContext(t.Context(), `CREATE DATABASE `+pq.QuoteIdentifier(database)); err != nil {
		_ = admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(ctx, `DROP DATABASE `+pq.QuoteIdentifier(database)); err != nil {
			t.Errorf("drop test database: %v", err)
		}
		_ = admin.Close()
	})
	u.Path = "/" + database
	return u.String()
}
