package identity

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mcp-platform-api/internal/apiauth"
	"mcp-platform-api/internal/platformstore"
)

// The role gates run before any store call. Platform is the concrete store, so
// a zero-value Store stands in for it: if a gate were skipped the handler would
// reach CreatePasswordUser on a store with no database and fail the test (with
// a non-400/403 status or a panic) instead of returning the gate's status.
func signupDeps(p apiauth.Principal, authed bool) Dependencies {
	return Dependencies{
		Platform:             &platformstore.Store{},
		AuthenticateRequest:  func(*http.Request) (apiauth.Principal, bool, error) { return p, authed, nil },
		WriteJSON:            func(w http.ResponseWriter, s int, _ any) { w.WriteHeader(s) },
		WriteBodyDecodeError: func(w http.ResponseWriter, _ error) { w.WriteHeader(http.StatusBadRequest) },
		RequestIP:            func(*http.Request) string { return "203.0.113.1" },
		RequestSource:        func(*http.Request) string { return "test" },
		AuditIdentityLabel:   func(apiauth.Principal) string { return "x" },
	}
}

func doSignup(t *testing.T, h func(http.ResponseWriter, *http.Request, Dependencies), deps Dependencies, role string) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"email":"new@example.com","password":"long-enough-password","role":"` + role + `"}`
	r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/signup", strings.NewReader(body))
	w := httptest.NewRecorder()
	defer func() {
		if rec := recover(); rec != nil {
			t.Fatalf("handler reached the store before its role gate: %v", rec)
		}
	}()
	h(w, r, deps)
	return w
}

func TestSignupInvalidRoleIsBadRequestBeforeStore(t *testing.T) {
	for _, role := range []string{"superuser", "owner", "root", "tenant-admin"} {
		w := doSignup(t, HandleSignup, signupDeps(apiauth.Principal{}, false), role)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("role %q status=%d body=%s, want 400", role, w.Code, w.Body)
		}
	}
}

func TestSignupAdminRoleRequiresAdminPrincipalBeforeStore(t *testing.T) {
	cases := []struct {
		name   string
		p      apiauth.Principal
		authed bool
	}{
		{"anonymous", apiauth.Principal{}, false},
		{"regular user", apiauth.Principal{Role: platformstore.RoleUser, Subject: "u"}, true},
	}
	for _, tc := range cases {
		for _, role := range []string{"admin", " Admin "} {
			w := doSignup(t, HandleSignup, signupDeps(tc.p, tc.authed), role)
			if w.Code != http.StatusForbidden {
				t.Fatalf("%s role %q status=%d body=%s, want 403", tc.name, role, w.Code, w.Body)
			}
		}
	}
}

func TestUsersCreateInvalidRoleAndNonAdminAreRejectedBeforeStore(t *testing.T) {
	if w := doSignup(t, HandleUsers, signupDeps(apiauth.Principal{Role: platformstore.RoleAdmin}, true), "superuser"); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid role status=%d, want 400", w.Code)
	}
	if w := doSignup(t, HandleUsers, signupDeps(apiauth.Principal{Role: platformstore.RoleUser}, true), "user"); w.Code != http.StatusForbidden {
		t.Fatalf("non-admin status=%d, want 403", w.Code)
	}
}
