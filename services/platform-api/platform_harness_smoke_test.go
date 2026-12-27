package main

import (
	"net/http"
	"testing"
)

// Postgres-gated: proves the harness serves the real router and that a revoked
// user API key stops authenticating through it.
func TestPlatformHarnessAPIKeyIssueAndRevoke(t *testing.T) {
	t.Parallel()
	h := startPlatform(t)
	admin := h.AdminLogin()
	h.CreateUser(admin, "member@harness.test", "user")
	user := h.Login("member@harness.test", harnessDefaultPasswd)
	id, key := h.IssueAPIKey(user, "ci")

	if status, body := h.Do(http.MethodGet, "/api/v1/auth/me", nil, WithKey(key)...); status != http.StatusOK {
		t.Fatalf("issued key /auth/me = %d %s, want 200", status, body)
	}
	h.RevokeAPIKey(user, id)
	if status, body := h.Do(http.MethodGet, "/api/v1/auth/me", nil, WithKey(key)...); status != http.StatusUnauthorized {
		t.Fatalf("revoked key /auth/me = %d %s, want 401", status, body)
	}
	if status, _ := h.Do(http.MethodGet, "/health", nil); status != http.StatusOK {
		t.Fatalf("health = %d", status)
	}
}
