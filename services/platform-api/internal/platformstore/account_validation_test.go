package platformstore

import (
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"mcp-runtime/pkg/sessionstate"
)

// storeWithoutExpectations returns a Store on a sqlmock database that has no
// expectations: any SQL the code under test issues is reported as an error.
func storeWithoutExpectations(t *testing.T) *Store {
	t.Helper()
	db, _, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &Store{db: db}
}

func TestCreatePasswordUserRejectsInvalidInputBeforePersistence(t *testing.T) {
	tests := []struct {
		name, email, password, role, message string
	}{
		{"unknown role", "user@example.com", "password123", "root", "role must be user or admin"},
		{"email without at sign", "user.example.com", "password123", "user", "valid email required"},
		{"email with IP host", "user@10.0.0.1", "password123", "user", "valid email required"},
		{"email with empty host", "user@", "password123", "user", "valid email required"},
		{"email over 254 characters", strings.Repeat("a", 250) + "@b.io", "password123", "user", "valid email required"},
		{"password of 7 bytes", "user@example.com", "1234567", "user", "password must be at least 8 characters"},
		{"password of 73 bytes", "user@example.com", strings.Repeat("p", 73), "user", "password must be at most 72 bytes"},
		{"multibyte password over 72 bytes", "user@example.com", strings.Repeat("é", 37), "user", "password must be at most 72 bytes"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := storeWithoutExpectations(t).CreatePasswordUser(t.Context(), tc.email, tc.password, tc.role)
			var input UserInputError
			if !errors.As(err, &input) || err.Error() != tc.message {
				t.Fatalf("error=%v want UserInputError %q", err, tc.message)
			}
		})
	}
}

func TestCreatePasswordUserAcceptsPasswordLengthBoundaries(t *testing.T) {
	// Boundary passwords pass validation, so the store proceeds to open a
	// transaction, which the expectation-free database rejects.
	for _, tc := range []struct{ name, password string }{
		{"8 bytes", "12345678"},
		{"72 bytes", strings.Repeat("p", 72)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := storeWithoutExpectations(t).CreatePasswordUser(t.Context(), "user@example.com", tc.password, "")
			var input UserInputError
			if err == nil || errors.As(err, &input) {
				t.Fatalf("valid password rejected as input error: %v", err)
			}
		})
	}
}

func TestEnsurePasswordUserRejectsInvalidInputBeforePersistence(t *testing.T) {
	tests := []struct {
		name, email, password, role, message string
	}{
		{"unknown role", "user@example.com", "password123", "root", "role must be user or admin"},
		{"email without at sign", "user.example.com", "password123", "admin", "valid email required"},
		{"short password", "user@example.com", "1234567", "admin", "password must be at least 8 characters"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := storeWithoutExpectations(t).EnsurePasswordUser(t.Context(), tc.email, tc.password, tc.role)
			if err == nil || err.Error() != tc.message {
				t.Fatalf("error=%v want %q", err, tc.message)
			}
		})
	}
}

func TestEnsureTeamPasswordUserRejectsInvalidEmailBeforePersistence(t *testing.T) {
	_, err := storeWithoutExpectations(t).EnsureTeamPasswordUser(t.Context(), "not-an-email", "a-long-enough-password")
	if err == nil || err.Error() != "valid email required" {
		t.Fatalf("error=%v", err)
	}
}

func TestSetAgentStatusRejectsUnknownStatusBeforePersistence(t *testing.T) {
	for _, status := range []string{"", "deleted", "Active", " inactive"} {
		t.Run("status="+status, func(t *testing.T) {
			_, err := storeWithoutExpectations(t).SetAgentStatus(t.Context(), "agt-1", status, "actor")
			if err == nil || err.Error() != "invalid agent status" {
				t.Fatalf("error=%v", err)
			}
		})
	}
}

func TestSessionEnrollmentMutationsRequireIdentityBeforePersistence(t *testing.T) {
	tests := []struct {
		name string
		call func(*Store) error
	}{
		{"complete without session UID", func(s *Store) error {
			return s.CompleteSessionEnrollment(t.Context(), "tenant", "sess", "")
		}},
		{"cleanup without session UID", func(s *Store) error {
			return s.DeletePendingSession(t.Context(), "tenant", "sess", "", "owner")
		}},
		{"cleanup without owner", func(s *Store) error {
			return s.DeletePendingSession(t.Context(), "tenant", "sess", "uid", "")
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(storeWithoutExpectations(t)); !errors.Is(err, sessionstate.ErrInvalidSession) {
				t.Fatalf("error=%v want ErrInvalidSession", err)
			}
		})
	}
}

func TestDeactivateUserRejectsInvalidOrSelfTargetBeforePersistence(t *testing.T) {
	const user = "0f8b1c2a-3d4e-4f5a-8b6c-7d8e9f0a1b2c"
	tests := []struct {
		name, userID, actorID string
		wantInput             bool
		want                  error
	}{
		{"user ID not a UUID", "not-a-uuid", "", true, nil},
		{"empty user ID", "  ", user, true, nil},
		{"actor is the target", user, user, false, ErrSelfDeactivation},
		{"actor is the target in other case and padding", user, " " + strings.ToUpper(user) + " ", false, ErrSelfDeactivation},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := storeWithoutExpectations(t).DeactivateUser(t.Context(), tc.userID, tc.actorID, AuditEvent{})
			var input UserInputError
			if tc.wantInput {
				if !errors.As(err, &input) || err.Error() != "valid user ID required" {
					t.Fatalf("error=%v want UserInputError", err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("error=%v want %v", err, tc.want)
			}
		})
	}
}
