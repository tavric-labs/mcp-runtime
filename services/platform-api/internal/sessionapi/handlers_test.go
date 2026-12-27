package sessionapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mcp-runtime/pkg/policy"
	"mcp-runtime/pkg/sessionstate"
)

// fakeSessionStore records the last storage operation it served, so tests
// assert resulting state; an empty op means the store was never reached.
type fakeSessionStore struct {
	Store
	server     sessionstate.Server
	item       sessionstate.Session
	changesErr error
	applied    appliedMutation
	op         string
}

type appliedMutation struct {
	op, namespace, name, uid, humanID string
}

func (s *fakeSessionStore) CompleteSessionEnrollment(_ context.Context, namespace, name, uid string) error {
	s.op = "complete"
	s.applied = appliedMutation{op: "complete", namespace: namespace, name: name, uid: uid}
	return s.changesErr
}

func (s *fakeSessionStore) DeletePendingSession(_ context.Context, namespace, name, uid, humanID string) error {
	s.op = "cleanup"
	s.applied = appliedMutation{op: "cleanup", namespace: namespace, name: name, uid: uid, humanID: humanID}
	return s.changesErr
}

func TestEnrollmentMutationsRequireControlAuthenticationAndImmutableIdentity(t *testing.T) {
	for _, tc := range []struct {
		name       string
		method     string
		path       string
		body       string
		token      string
		wantStatus int
		wantOp     appliedMutation
	}{
		{name: "complete without token is unauthorized", method: "PATCH", path: "/tenant/sess/enrollment", body: `{"uid":"session-uid"}`, wantStatus: 401},
		{name: "complete without uid is rejected", method: "PATCH", path: "/tenant/sess/enrollment", body: `{}`, token: "control", wantStatus: 400},
		{name: "complete with revoked field is rejected", method: "PATCH", path: "/tenant/sess/enrollment", body: `{"uid":"session-uid","revoked":false}`, token: "control", wantStatus: 400},
		{name: "complete applies uid", method: "PATCH", path: "/tenant/sess/enrollment", body: `{"uid":"session-uid"}`, token: "control", wantStatus: 204,
			wantOp: appliedMutation{op: "complete", namespace: "tenant", name: "sess", uid: "session-uid"}},
		{name: "cleanup without human id is rejected", method: "DELETE", path: "/tenant/sess/enrollment?uid=session-uid", token: "control", wantStatus: 400},
		{name: "cleanup applies uid and human id", method: "DELETE", path: "/tenant/sess/enrollment?uid=session-uid&human_id=owner", token: "control", wantStatus: 204,
			wantOp: appliedMutation{op: "cleanup", namespace: "tenant", name: "sess", uid: "session-uid", humanID: "owner"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeSessionStore{}
			mux := http.NewServeMux()
			Handler{Token: "control", Store: store}.RegisterAccess(mux)
			req := httptest.NewRequest(tc.method, sessionstate.AccessPath+tc.path, strings.NewReader(tc.body))
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			out := httptest.NewRecorder()
			mux.ServeHTTP(out, req)
			if out.Code != tc.wantStatus {
				t.Fatalf("status=%d want %d body=%s", out.Code, tc.wantStatus, out.Body.String())
			}
			if store.applied != tc.wantOp {
				t.Fatalf("applied mutation=%+v want %+v", store.applied, tc.wantOp)
			}
			if tc.wantOp.op == "" && store.op != "" {
				t.Fatalf("rejected request reached store: op=%q", store.op)
			}
		})
	}
}

func (s *fakeSessionStore) SessionSnapshot(_ context.Context, server sessionstate.Server) (sessionstate.Snapshot, error) {
	s.server = server
	s.op = "snapshot"
	return sessionstate.Snapshot{Epoch: "current", Sequence: 1, Sessions: []sessionstate.Session{s.item}}, nil
}
func (s *fakeSessionStore) SessionChanges(_ context.Context, server sessionstate.Server, _ string, _ int64) (sessionstate.Changes, error) {
	s.server = server
	s.op = "changes"
	return sessionstate.Changes{Epoch: "current", Sequence: 1, Changes: []sessionstate.Change{}}, s.changesErr
}
func (s *fakeSessionStore) GetSession(_ context.Context, namespace, name string) (sessionstate.Session, bool, error) {
	s.op = "get"
	return s.item, namespace == s.item.Namespace && name == string(s.item.Binding.Name), nil
}

func gatewayTestHandler(store *fakeSessionStore) http.Handler {
	return (Handler{Store: store, Token: "shared-control-token", Authenticate: func(_ context.Context, token string) (sessionstate.Server, error) {
		if token != "gateway-token" {
			return sessionstate.Server{}, errors.New("wrong audience")
		}
		return sessionstate.Server{Namespace: "tenant", Name: "server", UID: "server-uid"}, nil
	}}).Gateway()
}

func TestGatewayAudienceNeverAcceptsControlPlaneCredential(t *testing.T) {
	store := &fakeSessionStore{}
	h := gatewayTestHandler(store)
	for _, token := range []string{"", "shared-control-token", "wrong-token"} {
		req := httptest.NewRequest("GET", sessionstate.GatewayPath, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 401 && rec.Code != 403 {
			t.Fatalf("token %q status=%d", token, rec.Code)
		}
	}
	if store.op != "" {
		t.Fatalf("unauthenticated request reached storage: op=%q", store.op)
	}
}

func TestGatewayScopeIgnoresCallerServerFields(t *testing.T) {
	store := &fakeSessionStore{}
	h := gatewayTestHandler(store)
	req := httptest.NewRequest("GET", sessionstate.GatewayPath+"?server=other&namespace=other&server_uid=other", nil)
	req.Header.Set("Authorization", "Bearer gateway-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || store.server.UID != "server-uid" || store.server.Namespace != "tenant" {
		t.Fatalf("status=%d scope=%+v", rec.Code, store.server)
	}
}

func TestGatewayGetCannotReadOtherServerSession(t *testing.T) {
	store := &fakeSessionStore{item: sessionstate.Session{Namespace: "tenant", ServerNamespace: "tenant", ServerUID: "other-uid", Binding: policy.Binding{Name: "same-name"}}}
	h := gatewayTestHandler(store)
	req := httptest.NewRequest("GET", sessionstate.GatewayPath+"/tenant/same-name", nil)
	req.Header.Set("Authorization", "Bearer gateway-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestGatewayCompactedCursorReturnsGone(t *testing.T) {
	store := &fakeSessionStore{changesErr: sessionstate.ErrReset}
	h := gatewayTestHandler(store)
	req := httptest.NewRequest("GET", sessionstate.GatewayPath+"/changes?after=12&epoch=old", nil)
	req.Header.Set("Authorization", "Bearer gateway-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 410 {
		t.Fatalf("status=%d", rec.Code)
	}
}

func TestSeparateListenersOwnOnlyTheirAudience(t *testing.T) {
	access := http.NewServeMux()
	Handler{Token: "control", Store: &fakeSessionStore{}}.RegisterAccess(access)
	for _, tt := range []struct {
		h     http.Handler
		path  string
		token string
	}{{access, sessionstate.GatewayPath, "control"}, {gatewayTestHandler(&fakeSessionStore{}), sessionstate.AccessPath, "gateway-token"}, {gatewayTestHandler(&fakeSessionStore{}), "/internal/identity/teams", "gateway-token"}} {
		req := httptest.NewRequest("GET", tt.path, nil)
		req.Header.Set("Authorization", "Bearer "+tt.token)
		rec := httptest.NewRecorder()
		tt.h.ServeHTTP(rec, req)
		if rec.Code != 404 {
			t.Fatalf("path=%s status=%d", tt.path, rec.Code)
		}
	}
}

func TestAccessRejectsUnboundedAndTrailingBodies(t *testing.T) {
	mux := http.NewServeMux()
	Handler{Token: "control", Store: &fakeSessionStore{}}.RegisterAccess(mux)
	for _, body := range []string{`{} {}`, `{"unknown":true}`, strings.Repeat(" ", 1<<20) + "{}"} {
		req := httptest.NewRequest("POST", sessionstate.AccessPath, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer control")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != 400 {
			t.Fatalf("status=%d", rec.Code)
		}
	}
}
