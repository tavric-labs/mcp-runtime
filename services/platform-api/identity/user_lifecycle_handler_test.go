package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mcp-platform-api/internal/platformstore"
	"mcp-runtime/pkg/apikit"
	"mcp-runtime/pkg/passport"
)

// recordingLifecycleStore is a fake lifecycle store that records the exact
// deactivation request and every audit write the handler makes.
type recordingLifecycleStore struct {
	err     error
	calls   []lifecycleCall
	audited []platformstore.AuditEvent
}

type lifecycleCall struct {
	userID, actorID string
	event           platformstore.AuditEvent
}

func (s *recordingLifecycleStore) DeactivateUser(_ context.Context, id, actor string, event platformstore.AuditEvent) (apikit.UserDeactivationResult, error) {
	s.calls = append(s.calls, lifecycleCall{id, actor, event})
	return apikit.UserDeactivationResult{UserID: id, Status: "deactivated"}, s.err
}

func (s *recordingLifecycleStore) WriteAudit(_ context.Context, event platformstore.AuditEvent) {
	s.audited = append(s.audited, event)
}

const lifecycleUserID = "8d852676-a996-4cc8-9ad8-206f58f92028"

func lifecycleRequest(method, path string, p *passport.Principal) *http.Request {
	r := httptest.NewRequest(method, path, nil)
	if p != nil {
		r = r.WithContext(passport.WithPrincipal(r.Context(), *p))
	}
	return r
}

func TestUserLifecycleHandlerRejectionBranches(t *testing.T) {
	admin := &passport.Principal{Role: passport.RoleAdmin, Subject: "00000000-0000-4000-8000-000000000001"}
	member := &passport.Principal{Role: "user", Subject: "u"}
	for _, tc := range []struct {
		name       string
		method     string
		path       string
		principal  *passport.Principal
		err        error
		status     int
		wantCalls  int
		wantAudits int
		wantBody   string
	}{
		{name: "anonymous", method: http.MethodPost, path: "/api/v1/users/" + lifecycleUserID + "/deactivate", status: 401},
		{name: "non-admin forbidden", method: http.MethodPost, path: "/api/v1/users/" + lifecycleUserID + "/deactivate", principal: member, status: 403, wantBody: "administrator role required"},
		{name: "wrong method", method: http.MethodGet, path: "/api/v1/users/" + lifecycleUserID + "/deactivate", principal: admin, status: 405},
		{name: "unknown action", method: http.MethodPost, path: "/api/v1/users/" + lifecycleUserID + "/reactivate", principal: admin, status: 404},
		{name: "missing action", method: http.MethodPost, path: "/api/v1/users/" + lifecycleUserID, principal: admin, status: 404},
		{name: "empty user id", method: http.MethodPost, path: "/api/v1/users//deactivate", principal: admin, status: 404},
		{name: "invalid id is 400", method: http.MethodPost, path: "/api/v1/users/not-a-uuid/deactivate", principal: admin, err: platformstore.UserInputError("valid user ID required"), status: 400, wantCalls: 1, wantAudits: 1, wantBody: "valid user ID required"},
		{name: "unknown user is 404", method: http.MethodPost, path: "/api/v1/users/" + lifecycleUserID + "/deactivate", principal: admin, err: sql.ErrNoRows, status: 404, wantCalls: 1, wantAudits: 1, wantBody: "user not found"},
		{name: "wrapped unknown user is 404", method: http.MethodPost, path: "/api/v1/users/" + lifecycleUserID + "/deactivate", principal: admin, err: fmt.Errorf("lookup: %w", sql.ErrNoRows), status: 404, wantCalls: 1, wantAudits: 1},
		{name: "inactive actor is 403", method: http.MethodPost, path: "/api/v1/users/" + lifecycleUserID + "/deactivate", principal: admin, err: platformstore.ErrActorInactive, status: 403, wantCalls: 1, wantAudits: 1, wantBody: "no longer active"},
		{name: "self deactivation is 409", method: http.MethodPost, path: "/api/v1/users/" + lifecycleUserID + "/deactivate", principal: admin, err: platformstore.ErrSelfDeactivation, status: 409, wantCalls: 1, wantAudits: 1, wantBody: platformstore.ErrSelfDeactivation.Error()},
		{name: "last administrator is 409", method: http.MethodPost, path: "/api/v1/users/" + lifecycleUserID + "/deactivate", principal: admin, err: platformstore.ErrLastAdministrator, status: 409, wantCalls: 1, wantAudits: 1, wantBody: platformstore.ErrLastAdministrator.Error()},
		{name: "last team owner is 409", method: http.MethodPost, path: "/api/v1/users/" + lifecycleUserID + "/deactivate", principal: admin, err: platformstore.ErrLastTeamOwner, status: 409, wantCalls: 1, wantAudits: 1, wantBody: platformstore.ErrLastTeamOwner.Error()},
		{name: "wrapped last owner is 409", method: http.MethodPost, path: "/api/v1/users/" + lifecycleUserID + "/deactivate", principal: admin, err: fmt.Errorf("tx: %w", platformstore.ErrLastTeamOwner), status: 409, wantCalls: 1, wantAudits: 1},
		{name: "unclassified failure is 500 without detail", method: http.MethodPost, path: "/api/v1/users/" + lifecycleUserID + "/deactivate", principal: admin, err: errors.New("pq: secret-internal-details"), status: 500, wantCalls: 1, wantAudits: 1, wantBody: "retry the idempotent deactivation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &recordingLifecycleStore{err: tc.err}
			w := httptest.NewRecorder()
			HandleUserLifecycle(w, lifecycleRequest(tc.method, tc.path, tc.principal), store)
			if w.Code != tc.status {
				t.Fatalf("status=%d want %d body=%s", w.Code, tc.status, w.Body)
			}
			if len(store.calls) != tc.wantCalls {
				t.Fatalf("store calls=%d want %d", len(store.calls), tc.wantCalls)
			}
			if len(store.audited) != tc.wantAudits {
				t.Fatalf("failure audits=%d want %d", len(store.audited), tc.wantAudits)
			}
			if tc.wantBody != "" && !strings.Contains(w.Body.String(), tc.wantBody) {
				t.Fatalf("body=%s want substring %q", w.Body, tc.wantBody)
			}
			if strings.Contains(w.Body.String(), "secret-internal-details") {
				t.Fatalf("internal detail leaked: %s", w.Body)
			}
			for _, event := range store.audited {
				if event.Status != "error" || event.Action != "user_deactivate" || strings.Contains(event.Message, "secret-internal-details") {
					t.Fatalf("failure audit=%+v", event)
				}
			}
		})
	}
}

func TestUserLifecycleHandlerNilStoreIsUnavailable(t *testing.T) {
	admin := &passport.Principal{Role: passport.RoleAdmin, Subject: "actor"}
	w := httptest.NewRecorder()
	HandleUserLifecycle(w, lifecycleRequest(http.MethodPost, "/api/v1/users/"+lifecycleUserID+"/deactivate", admin), nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%s", w.Code, w.Body)
	}
}

func TestUserLifecycleHandlerPassesActorAndTargetToStoreWithoutFailureAudit(t *testing.T) {
	admin := &passport.Principal{Role: passport.RoleAdmin, Subject: "00000000-0000-4000-8000-000000000001"}
	store := &recordingLifecycleStore{}
	w := httptest.NewRecorder()
	HandleUserLifecycle(w, lifecycleRequest(http.MethodPost, "/api/v1/users/"+lifecycleUserID+"/deactivate", admin), store)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body)
	}
	if len(store.calls) != 1 || store.calls[0].userID != lifecycleUserID || store.calls[0].actorID != admin.UserID() {
		t.Fatalf("calls=%+v", store.calls)
	}
	if event := store.calls[0].event; event.Action != "user_deactivate" || event.Resource != lifecycleUserID || event.UserID != admin.UserID() {
		t.Fatalf("event=%+v", event)
	}
	if len(store.audited) != 0 {
		t.Fatalf("success wrote a failure audit: %+v", store.audited)
	}
}
