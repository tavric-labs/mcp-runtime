package runtimeapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
	"mcp-runtime-api/internal/k8sstore"
	"mcp-runtime-api/internal/platformapi"
	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	mcpaccess "mcp-runtime/pkg/access"
	"mcp-runtime/pkg/k8sclient"
)

func TestRuntimeGrantApplyRejectsUnknownServer(t *testing.T) {
	accessMgr := newTestAccessManager(t)
	server := &RuntimeServer{accessMgr: accessMgr}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/grants", bytes.NewReader([]byte(`{
		"name": "grant-orphan",
		"namespace": "mcp-servers-org",
		"serverRef": {"name": "definitely-missing", "namespace": "mcp-servers-org"},
		"subject": {"humanID": "user-1"},
		"allowedSideEffects": ["read"],
		"maxTrust": "low"
	}`)))
	server.Access().handleRuntimeGrantApply(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "unknown serverRef") {
		t.Fatalf("body = %q, want unknown serverRef", recorder.Body.String())
	}
}

func TestRuntimeSessionApplyRejectsUnknownServer(t *testing.T) {
	accessMgr := newTestAccessManager(t)
	server := &RuntimeServer{accessMgr: accessMgr}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/sessions", bytes.NewReader([]byte(`{
		"name": "sess-orphan",
		"namespace": "mcp-servers-org",
		"serverRef": {"name": "definitely-missing", "namespace": "mcp-servers-org"},
		"subject": {"humanID": "user-1"},
		"consentedTrust": "low"
	}`)))
	server.Access().handleRuntimeSessionApply(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestScopedNamespaceForPrincipal(t *testing.T) {
	server := &RuntimeServer{}
	userCtx := withPrincipal(context.Background(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "user-1",
	})

	got, err := server.Access().scopedNamespaceForPrincipal(userCtx, "")
	if err != nil || got != defaultOrgCatalogNamespace {
		t.Fatalf("scoped namespace default = %q err=%v, want org catalog nil", got, err)
	}
	got, err = server.Access().scopedNamespaceForPrincipal(userCtx, "user-1")
	if err != nil || got != "user-1" {
		t.Fatalf("scoped namespace explicit = %q err=%v, want user-1 nil", got, err)
	}
	if _, err := server.Access().scopedNamespaceForPrincipal(userCtx, "mcp-team-other"); err == nil {
		t.Fatal("expected forbidden namespace error")
	}
}

func TestRuntimeGrantApplyRejectsNormalUserInPersonalNamespace(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	accessMgr := k8sstore.NewManager(dynamicfake.NewSimpleDynamicClient(scheme, &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "user-1",
		},
	}), nil)
	server := &RuntimeServer{accessMgr: accessMgr}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/grants", bytes.NewReader([]byte(`{
		"name": "grant-user",
		"serverRef": {"name": "demo"},
		"subject": {"humanID": "user-1"},
		"allowedSideEffects": ["read"],
		"maxTrust": "low"
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "user-1",
		AllowedNamespaces: []string{
			"user-1",
			defaultOrgCatalogNamespace,
		},
	}))
	server.Access().handleRuntimeGrantApply(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d body=%s, want 403", recorder.Code, recorder.Body.String())
	}
}

func TestRuntimeGrantApplyDefaultsSubjectTeamID(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	accessMgr := k8sstore.NewManager(dynamicfake.NewSimpleDynamicClient(scheme, &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "mcp-team-acme",
		},
		Spec: mcpv1alpha1.MCPServerSpec{
			TeamID: "team-acme-id",
		},
	}), nil)
	server := &RuntimeServer{accessMgr: accessMgr}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/grants", bytes.NewReader([]byte(`{
		"name": "grant-team",
		"namespace": "mcp-team-acme",
		"serverRef": {"name": "demo"},
		"subject": {"humanID": "user-1"},
		"allowedSideEffects": ["read"],
		"maxTrust": "low"
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "mcp-team-acme",
		AllowedNamespaces: []string{
			"mcp-team-acme",
		},
		Teams: []principalTeam{{
			ID:        "team-acme-id",
			Slug:      "acme",
			Namespace: "mcp-team-acme",
			Role:      teamRoleOwner,
		}},
	}))
	server.Access().handleRuntimeGrantApply(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	grant, err := accessMgr.GetGrant(ctx, "grant-team", "mcp-team-acme")
	if err != nil {
		t.Fatalf("expected grant in team namespace: %v", err)
	}
	if grant.Spec.Subject.TeamID != "team-acme-id" {
		t.Fatalf("subject.teamID = %q, want team-acme-id", grant.Spec.Subject.TeamID)
	}
}

func TestRuntimeGrantApplyAllowsValidatedCrossTeamSubjectWithoutChangingServerOwner(t *testing.T) {
	ctx := context.Background()
	identityHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/internal/identity/teams":
			_, _ = fmt.Fprint(w, `{"teams":[{"id":"team-other","slug":"other"}]}`)
		case "/internal/identity/teams/other/members":
			_, _ = fmt.Fprint(w, `{"members":[{"user_id":"user-1","team_id":"team-other"}]}`)
		case "/internal/identity/agents/agt_01arz3ndektsv4rrffq69g5faw":
			_, _ = fmt.Fprint(w, `{"id":"agt_01arz3ndektsv4rrffq69g5faw","team_id":"team-other","team_slug":"other","name":"Agent B","status":"active"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer identityHTTP.Close()
	identity := &platformapi.Client{BaseURL: identityHTTP.URL, Token: "test-token", HTTP: identityHTTP.Client()}
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	accessMgr := k8sstore.NewManager(dynamicfake.NewSimpleDynamicClient(scheme, &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "mcp-team-acme",
		},
		Spec: mcpv1alpha1.MCPServerSpec{
			TeamID: "team-acme-id",
		},
	}), nil)
	server := &RuntimeServer{accessMgr: accessMgr, identity: identity}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/grants", bytes.NewReader([]byte(`{
		"name": "grant-team",
		"namespace": "mcp-team-acme",
		"serverRef": {"name": "demo"},
		"subject": {"humanID": "user-1", "agentID": "agt_01arz3ndektsv4rrffq69g5faw", "teamID": "team-other"},
		"expiresAt": "`+time.Now().Add(24*time.Hour).UTC().Format(time.RFC3339)+`",
		"allowedSideEffects": ["read"],
		"maxTrust": "low"
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "mcp-team-acme",
		AllowedNamespaces: []string{
			"mcp-team-acme",
		},
		Teams: []principalTeam{{
			ID:        "team-acme-id",
			Slug:      "acme",
			Namespace: "mcp-team-acme",
			Role:      teamRoleOwner,
		}},
	}))
	server.Access().handleRuntimeGrantApply(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	grant, err := accessMgr.GetGrant(ctx, "grant-team", "mcp-team-acme")
	if err != nil {
		t.Fatalf("expected grant in team namespace: %v", err)
	}
	if grant.Spec.Subject.TeamID != "team-other" {
		t.Fatalf("subject.teamID = %q, want team-other", grant.Spec.Subject.TeamID)
	}
	if grant.Spec.Subject.AgentID != "agt_01arz3ndektsv4rrffq69g5faw" {
		t.Fatalf("subject.agentID = %q, want agt_...", grant.Spec.Subject.AgentID)
	}
	storedServer, err := accessMgr.GetMCPServerRef(ctx, mcpaccess.ServerReference{Name: "demo", Namespace: "mcp-team-acme"})
	if err != nil {
		t.Fatalf("get server after cross-team grant: %v", err)
	}
	if storedServer.Spec.TeamID != "team-acme-id" || storedServer.Namespace != "mcp-team-acme" {
		t.Fatalf("cross-team grant changed server owner: teamID=%q namespace=%q", storedServer.Spec.TeamID, storedServer.Namespace)
	}
}

func TestRuntimeGrantApplyRejectsTeamMemberForTeamServer(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	accessMgr := k8sstore.NewManager(dynamicfake.NewSimpleDynamicClient(scheme, &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "mcp-team-acme",
			Labels: map[string]string{
				platformUserIDLabel: "owner-1",
			},
		},
		Spec: mcpv1alpha1.MCPServerSpec{
			TeamID: "team-acme-id",
		},
	}), nil)
	server := &RuntimeServer{accessMgr: accessMgr}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/grants", bytes.NewReader([]byte(`{
		"name": "grant-team",
		"namespace": "mcp-team-acme",
		"serverRef": {"name": "demo"},
		"subject": {"humanID": "user-2"},
		"allowedSideEffects": ["read"],
		"maxTrust": "low"
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "mcp-team-acme",
		Teams: []principalTeam{{
			ID:        "team-acme-id",
			Slug:      "acme",
			Namespace: "mcp-team-acme",
			Role:      teamRoleMember,
		}},
	}))
	server.Access().handleRuntimeGrantApply(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestRuntimeGrantApplyRejectsTeamMemberServerOwner(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	accessMgr := k8sstore.NewManager(dynamicfake.NewSimpleDynamicClient(scheme, &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "mcp-team-acme",
			Labels: map[string]string{
				platformUserIDLabel: "user-1",
			},
		},
		Spec: mcpv1alpha1.MCPServerSpec{
			TeamID: "team-acme-id",
		},
	}), nil)
	server := &RuntimeServer{accessMgr: accessMgr}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/grants", bytes.NewReader([]byte(`{
		"name": "grant-team",
		"namespace": "mcp-team-acme",
		"serverRef": {"name": "demo"},
		"subject": {"humanID": "user-2"},
		"allowedSideEffects": ["read"],
		"maxTrust": "low"
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "mcp-team-acme",
		Teams: []principalTeam{{
			ID:        "team-acme-id",
			Slug:      "acme",
			Namespace: "mcp-team-acme",
			Role:      teamRoleMember,
		}},
	}))
	server.Access().handleRuntimeGrantApply(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d body=%s, want 403", recorder.Code, recorder.Body.String())
	}
}

func TestRuntimeGrantApplyRejectsCrossNamespaceServerRef(t *testing.T) {
	accessMgr := newTestAccessManager(t)
	server := &RuntimeServer{accessMgr: accessMgr}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/grants", bytes.NewReader([]byte(`{
		"name": "grant-cross",
		"namespace": "mcp-team-acme",
		"serverRef": {"name": "demo", "namespace": "mcp-team-globex"},
		"subject": {"humanID": "user-1"},
		"allowedSideEffects": ["read"],
		"maxTrust": "low"
	}`)))
	server.Access().handleRuntimeGrantApply(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "must match access resource namespace") {
		t.Fatalf("body = %s", recorder.Body.String())
	}
}

func TestRuntimeSessionApplyRejectsCrossNamespaceServerRef(t *testing.T) {
	accessMgr := newTestAccessManager(t)
	server := &RuntimeServer{accessMgr: accessMgr}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/sessions", bytes.NewReader([]byte(`{
		"name": "session-cross",
		"namespace": "mcp-team-acme",
		"serverRef": {"name": "demo", "namespace": "mcp-team-globex"},
		"subject": {"humanID": "user-1"},
		"consentedTrust": "low"
	}`)))
	server.Access().handleRuntimeSessionApply(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestRuntimeSessionApplyRejectsNonAdminDirectApply(t *testing.T) {
	accessMgr := newTestAccessManagerWithObjects(t, &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "user-1",
			Labels: map[string]string{
				platformUserIDLabel: "user-1",
			},
		},
	})
	server := &RuntimeServer{accessMgr: accessMgr}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/sessions", bytes.NewReader([]byte(`{
		"name": "session-user",
		"namespace": "user-1",
		"serverRef": {"name": "demo"},
		"subject": {"humanID": "user-1"},
		"consentedTrust": "low"
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "user-1",
	}))
	server.Access().handleRuntimeSessionApply(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestRuntimeGrantApplyNonAdminRejectsSharedCatalogNamespace(t *testing.T) {
	accessMgr := newTestAccessManager(t)
	server := &RuntimeServer{accessMgr: accessMgr}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/grants", bytes.NewReader([]byte(`{
		"name": "grant-shared",
		"namespace": "mcp-servers-org",
		"serverRef": {"name": "demo"},
		"subject": {"humanID": "user-1"},
		"allowedSideEffects": ["read"],
		"maxTrust": "low"
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "mcp-team-core",
		AllowedNamespaces: []string{
			"mcp-team-core",
			defaultOrgCatalogNamespace,
		},
	}))
	server.Access().handleRuntimeGrantApply(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestRuntimeGrantListScopesTeamMemberAccessResources(t *testing.T) {
	ctx := context.Background()
	accessMgr := newTestAccessManagerWithObjects(t, &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "mcp-team-acme",
			Labels: map[string]string{
				platformUserIDLabel: "owner-1",
			},
		},
		Spec: mcpv1alpha1.MCPServerSpec{TeamID: "team-acme-id"},
	})
	if _, err := accessMgr.ApplyGrant(ctx, &k8sstore.MCPAccessGrant{
		ObjectMeta: metav1.ObjectMeta{Name: "grant-team", Namespace: "mcp-team-acme"},
		Spec: mcpaccess.MCPAccessGrantSpec{
			ServerRef:          mcpaccess.ServerReference{Name: "demo"},
			Subject:            mcpaccess.SubjectRef{HumanID: "other-user", TeamID: "team-acme-id"},
			MaxTrust:           mcpaccess.TrustLevel("low"),
			AllowedSideEffects: []mcpaccess.ToolSideEffect{"read"},
		},
	}); err != nil {
		t.Fatalf("seed grant: %v", err)
	}
	server := &RuntimeServer{accessMgr: accessMgr}

	memberReq := httptest.NewRequest(http.MethodGet, "/api/runtime/grants?namespace=mcp-team-acme", nil)
	memberReq = memberReq.WithContext(withPrincipal(memberReq.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "mcp-team-acme",
		Teams: []principalTeam{{
			ID:        "team-acme-id",
			Slug:      "acme",
			Namespace: "mcp-team-acme",
			Role:      teamRoleMember,
		}},
	}))
	memberRec := httptest.NewRecorder()
	server.Access().handleRuntimeGrantList(memberRec, memberReq)
	if memberRec.Code != http.StatusOK {
		t.Fatalf("member status = %d body=%s", memberRec.Code, memberRec.Body.String())
	}
	var memberPayload struct {
		Grants []mcpaccess.GrantSummary `json:"grants"`
	}
	if err := json.NewDecoder(memberRec.Body).Decode(&memberPayload); err != nil {
		t.Fatalf("decode member grants: %v", err)
	}
	if len(memberPayload.Grants) != 0 {
		t.Fatalf("member grants = %#v, want no sensitive grants", memberPayload.Grants)
	}

	ownerReq := httptest.NewRequest(http.MethodGet, "/api/runtime/grants?namespace=mcp-team-acme", nil)
	ownerReq = ownerReq.WithContext(withPrincipal(ownerReq.Context(), principal{
		Role:      roleUser,
		Subject:   "owner-2",
		Namespace: "mcp-team-acme",
		Teams: []principalTeam{{
			ID:        "team-acme-id",
			Slug:      "acme",
			Namespace: "mcp-team-acme",
			Role:      teamRoleOwner,
		}},
	}))
	ownerRec := httptest.NewRecorder()
	server.Access().handleRuntimeGrantList(ownerRec, ownerReq)
	if ownerRec.Code != http.StatusOK {
		t.Fatalf("owner status = %d body=%s", ownerRec.Code, ownerRec.Body.String())
	}
	var ownerPayload struct {
		Grants []mcpaccess.GrantSummary `json:"grants"`
	}
	if err := json.NewDecoder(ownerRec.Body).Decode(&ownerPayload); err != nil {
		t.Fatalf("decode owner grants: %v", err)
	}
	if len(ownerPayload.Grants) != 1 {
		t.Fatalf("owner grants = %#v, want grant visible", ownerPayload.Grants)
	}
}

func TestRuntimeGrantListScopesBySubjectWithoutServerLookup(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	dynamicClient := dynamicfake.NewSimpleDynamicClient(scheme, &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "mcp-team-acme",
		},
		Spec: mcpv1alpha1.MCPServerSpec{TeamID: "team-acme-id"},
	})
	serverGets := 0
	serverLists := 0
	dynamicClient.Fake.PrependReactor("get", "mcpservers", func(ktesting.Action) (bool, runtime.Object, error) {
		serverGets++
		return false, nil, nil
	})
	dynamicClient.Fake.PrependReactor("list", "mcpservers", func(ktesting.Action) (bool, runtime.Object, error) {
		serverLists++
		return false, nil, nil
	})
	accessMgr := k8sstore.NewManager(dynamicClient, nil).WithSessionBackend(newMemorySessionBackend())
	for _, name := range []string{"grant-one", "grant-two"} {
		if _, err := accessMgr.ApplyGrant(ctx, &k8sstore.MCPAccessGrant{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "mcp-team-acme"},
			Spec: mcpaccess.MCPAccessGrantSpec{
				ServerRef:          mcpaccess.ServerReference{Name: "demo"},
				Subject:            mcpaccess.SubjectRef{HumanID: "other-user", TeamID: "team-acme-id"},
				MaxTrust:           mcpaccess.TrustLevel("low"),
				AllowedSideEffects: []mcpaccess.ToolSideEffect{"read"},
			},
		}); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}
	server := &RuntimeServer{accessMgr: accessMgr}
	serverGets = 0 // UID binding during seeding is separate from list behavior.
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/grants?namespace=mcp-team-acme", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "owner-1",
		Namespace: "mcp-team-acme",
		Teams: []principalTeam{{
			ID:        "team-acme-id",
			Slug:      "acme",
			Namespace: "mcp-team-acme",
			Role:      teamRoleOwner,
		}},
	}))
	recorder := httptest.NewRecorder()
	server.Access().handleRuntimeGrantList(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Grants []mcpaccess.GrantSummary `json:"grants"`
	}
	if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
		t.Fatalf("decode grants: %v", err)
	}
	if len(payload.Grants) != 2 {
		t.Fatalf("grants = %#v, want both grants visible", payload.Grants)
	}
	if serverLists != 0 {
		t.Fatalf("server list calls = %d, want 0", serverLists)
	}
	if serverGets != 0 {
		t.Fatalf("server get calls = %d, want 0", serverGets)
	}
}

func TestRuntimeGrantGetRejectsTeamMemberForSensitiveGrant(t *testing.T) {
	ctx := context.Background()
	accessMgr := newTestAccessManagerWithObjects(t, &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "mcp-team-acme",
			Labels: map[string]string{
				platformUserIDLabel: "owner-1",
			},
		},
		Spec: mcpv1alpha1.MCPServerSpec{TeamID: "team-acme-id"},
	})
	if _, err := accessMgr.ApplyGrant(ctx, &k8sstore.MCPAccessGrant{
		ObjectMeta: metav1.ObjectMeta{Name: "grant-team", Namespace: "mcp-team-acme"},
		Spec: mcpaccess.MCPAccessGrantSpec{
			ServerRef:          mcpaccess.ServerReference{Name: "demo"},
			Subject:            mcpaccess.SubjectRef{HumanID: "other-user", TeamID: "team-acme-id"},
			MaxTrust:           mcpaccess.TrustLevel("low"),
			AllowedSideEffects: []mcpaccess.ToolSideEffect{"read"},
		},
	}); err != nil {
		t.Fatalf("seed grant: %v", err)
	}
	server := &RuntimeServer{accessMgr: accessMgr}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/grants/mcp-team-acme/grant-team", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "mcp-team-acme",
		Teams: []principalTeam{{
			ID:        "team-acme-id",
			Slug:      "acme",
			Namespace: "mcp-team-acme",
			Role:      teamRoleMember,
		}},
	}))
	server.Access().handleGrantGet(recorder, request, "mcp-team-acme", "grant-team")
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestRuntimePolicyRequiresServerAdministrator(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	mcpServer := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "mcp-team-acme",
			Labels: map[string]string{
				platformUserIDLabel: "server-owner",
			},
		},
		Spec: mcpv1alpha1.MCPServerSpec{TeamID: "team-acme-id"},
	}
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo-gateway-policy",
			Namespace: "mcp-team-acme",
		},
		Data: map[string]string{
			"policy.json": `{"rules":[{"subject":{"humanID":"other-user"}}]}`,
		},
	}
	dynamicClient := dynamicfake.NewSimpleDynamicClient(scheme, mcpServer)
	clientset := kubernetesfake.NewSimpleClientset(cm)
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{Dynamic: dynamicClient, Clientset: clientset},
		accessMgr:  k8sstore.NewManager(dynamicClient, clientset),
	}

	memberReq := httptest.NewRequest(http.MethodGet, "/api/runtime/policy?namespace=mcp-team-acme&server=demo", nil)
	memberReq = memberReq.WithContext(withPrincipal(memberReq.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "mcp-team-acme",
		Teams: []principalTeam{{
			ID:        "team-acme-id",
			Slug:      "acme",
			Namespace: "mcp-team-acme",
			Role:      teamRoleMember,
		}},
	}))
	memberRec := httptest.NewRecorder()
	server.Access().HandleRuntimePolicy(memberRec, memberReq)
	if memberRec.Code != http.StatusForbidden {
		t.Fatalf("member status = %d body=%s", memberRec.Code, memberRec.Body.String())
	}

	ownerReq := httptest.NewRequest(http.MethodGet, "/api/runtime/policy?namespace=mcp-team-acme&server=demo", nil)
	ownerReq = ownerReq.WithContext(withPrincipal(ownerReq.Context(), principal{
		Role:      roleUser,
		Subject:   "owner-2",
		Namespace: "mcp-team-acme",
		Teams: []principalTeam{{
			ID:        "team-acme-id",
			Slug:      "acme",
			Namespace: "mcp-team-acme",
			Role:      teamRoleOwner,
		}},
	}))
	ownerRec := httptest.NewRecorder()
	server.Access().HandleRuntimePolicy(ownerRec, ownerReq)
	if ownerRec.Code != http.StatusOK {
		t.Fatalf("owner status = %d body=%s", ownerRec.Code, ownerRec.Body.String())
	}
	if strings.Contains(ownerRec.Body.String(), "other-user") == false {
		t.Fatalf("owner policy body = %s, want rendered policy", ownerRec.Body.String())
	}
}

func TestRuntimeServerEventsRejectsTeamMemberBeforeAnalyticsQuery(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	dynamicClient := dynamicfake.NewSimpleDynamicClient(scheme, &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "mcp-team-acme",
			Labels: map[string]string{
				platformUserIDLabel: "server-owner",
			},
		},
		Spec: mcpv1alpha1.MCPServerSpec{TeamID: "team-acme-id"},
	})
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{Dynamic: dynamicClient, Clientset: kubernetesfake.NewSimpleClientset()},
	}
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/server-events?namespace=mcp-team-acme&server=demo", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "mcp-team-acme",
		Teams: []principalTeam{{
			ID:        "team-acme-id",
			Slug:      "acme",
			Namespace: "mcp-team-acme",
			Role:      teamRoleMember,
		}},
	}))
	recorder := httptest.NewRecorder()
	server.HandleRuntimeServerEvents(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestRuntimeDashboardSummaryRejectsNonGet(t *testing.T) {
	server := &RuntimeServer{}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/dashboard/summary", nil)

	server.HandleDashboardSummary(recorder, request)

	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("allow"); got != http.MethodGet {
		t.Fatalf("allow = %q, want GET", got)
	}
}

func TestRuntimePolicyRejectsNonGet(t *testing.T) {
	server := &RuntimeServer{}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/policy?namespace=mcp-team-acme&server=demo", nil)

	server.Access().HandleRuntimePolicy(recorder, request)

	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("allow"); got != http.MethodGet {
		t.Fatalf("allow = %q, want GET", got)
	}
}

func TestRuntimeComponentsRequiresAdmin(t *testing.T) {
	server := &RuntimeServer{}
	userReq := httptest.NewRequest(http.MethodGet, "/api/runtime/components", nil)
	userReq = userReq.WithContext(withPrincipal(userReq.Context(), principal{Role: roleUser, Subject: "user-1"}))
	userRec := httptest.NewRecorder()
	server.HandleRuntimeComponents(userRec, userReq)
	if userRec.Code != http.StatusForbidden {
		t.Fatalf("user status = %d body=%s", userRec.Code, userRec.Body.String())
	}

	adminReq := httptest.NewRequest(http.MethodGet, "/api/runtime/components", nil)
	adminReq = adminReq.WithContext(withPrincipal(adminReq.Context(), principal{Role: roleAdmin, Subject: "admin-1"}))
	adminRec := httptest.NewRecorder()
	server.HandleRuntimeComponents(adminRec, adminReq)
	if adminRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("admin status = %d body=%s", adminRec.Code, adminRec.Body.String())
	}
}

func TestRuntimeComponentsRejectsNonGet(t *testing.T) {
	server := &RuntimeServer{}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/components", nil)

	server.HandleRuntimeComponents(recorder, request)

	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("allow"); got != http.MethodGet {
		t.Fatalf("allow = %q, want GET", got)
	}
}

func TestActionRestartRejectsNonPost(t *testing.T) {
	server := &RuntimeServer{}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/actions/restart", nil)

	server.HandleActionRestart(recorder, request)

	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("allow"); got != http.MethodPost {
		t.Fatalf("allow = %q, want POST", got)
	}
}

func TestRuntimeGrantDeleteMapsNotFound(t *testing.T) {
	server := &RuntimeServer{accessMgr: newTestAccessManager(t)}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodDelete, "/api/runtime/grants/mcp-servers-org/missing", nil)
	server.Access().handleGrantDelete(recorder, request, "mcp-servers-org", "missing")
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestRuntimeGrantDeleteAllowsNamespaceOwnerWithStaleServerRef(t *testing.T) {
	ctx := context.Background()
	accessMgr := newTestAccessManagerWithObjects(t)
	for _, name := range []string{"stale-owner", "stale-member"} {
		if _, err := accessMgr.ApplyGrant(ctx, &k8sstore.MCPAccessGrant{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "mcp-team-acme"},
			Spec: mcpaccess.MCPAccessGrantSpec{
				ServerRef:          mcpaccess.ServerReference{Name: "deleted"},
				Subject:            mcpaccess.SubjectRef{HumanID: "other-user", TeamID: "team-acme-id"},
				MaxTrust:           mcpaccess.TrustLevel("low"),
				AllowedSideEffects: []mcpaccess.ToolSideEffect{"read"},
			},
		}); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}
	server := &RuntimeServer{accessMgr: accessMgr}

	memberReq := httptest.NewRequest(http.MethodDelete, "/api/runtime/grants/mcp-team-acme/stale-member", nil)
	memberReq = memberReq.WithContext(withPrincipal(memberReq.Context(), principal{
		Role:      roleUser,
		Subject:   "member-1",
		Namespace: "mcp-team-acme",
		Teams: []principalTeam{{
			ID:        "team-acme-id",
			Slug:      "acme",
			Namespace: "mcp-team-acme",
			Role:      teamRoleMember,
		}},
	}))
	memberRec := httptest.NewRecorder()
	server.Access().handleGrantDelete(memberRec, memberReq, "mcp-team-acme", "stale-member")
	if memberRec.Code != http.StatusForbidden {
		t.Fatalf("member status = %d body=%s", memberRec.Code, memberRec.Body.String())
	}

	ownerReq := httptest.NewRequest(http.MethodDelete, "/api/runtime/grants/mcp-team-acme/stale-owner", nil)
	ownerReq = ownerReq.WithContext(withPrincipal(ownerReq.Context(), principal{
		Role:      roleUser,
		Subject:   "owner-1",
		Namespace: "mcp-team-acme",
		Teams: []principalTeam{{
			ID:        "team-acme-id",
			Slug:      "acme",
			Namespace: "mcp-team-acme",
			Role:      teamRoleOwner,
		}},
	}))
	ownerRec := httptest.NewRecorder()
	server.Access().handleGrantDelete(ownerRec, ownerReq, "mcp-team-acme", "stale-owner")
	if ownerRec.Code != http.StatusOK {
		t.Fatalf("owner status = %d body=%s", ownerRec.Code, ownerRec.Body.String())
	}
	if _, err := accessMgr.GetGrant(ctx, "stale-owner", "mcp-team-acme"); !apierrors.IsNotFound(err) {
		t.Fatalf("stale-owner should be deleted, got err=%v", err)
	}
	if _, err := accessMgr.GetGrant(ctx, "stale-member", "mcp-team-acme"); err != nil {
		t.Fatalf("stale-member should remain after forbidden delete: %v", err)
	}
}

func TestRuntimeSessionDeleteMapsNotFound(t *testing.T) {
	server := &RuntimeServer{accessMgr: newTestAccessManager(t)}
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodDelete, "/api/runtime/sessions/mcp-servers-org/missing", nil)
	server.Access().handleSessionDelete(recorder, request, "mcp-servers-org", "missing")
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestRuntimeSessionDeleteAllowsNamespaceOwnerWithStaleServerRef(t *testing.T) {
	ctx := context.Background()
	accessMgr := newTestAccessManagerWithObjects(t)
	if _, err := accessMgr.ApplySession(ctx, &k8sstore.MCPAgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "stale-session", Namespace: "mcp-team-acme"},
		Spec: mcpaccess.MCPAgentSessionSpec{
			ServerRef:      mcpaccess.ServerReference{Name: "deleted"},
			Subject:        mcpaccess.SubjectRef{HumanID: "other-user", TeamID: "team-acme-id"},
			ConsentedTrust: mcpaccess.TrustLevel("low"),
		},
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	server := &RuntimeServer{accessMgr: accessMgr}
	request := httptest.NewRequest(http.MethodDelete, "/api/runtime/sessions/mcp-team-acme/stale-session", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "owner-1",
		Namespace: "mcp-team-acme",
		Teams: []principalTeam{{
			ID:        "team-acme-id",
			Slug:      "acme",
			Namespace: "mcp-team-acme",
			Role:      teamRoleOwner,
		}},
	}))
	recorder := httptest.NewRecorder()
	server.Access().handleSessionDelete(recorder, request, "mcp-team-acme", "stale-session")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	if _, err := accessMgr.GetSession(ctx, "stale-session", "mcp-team-acme"); !apierrors.IsNotFound(err) {
		t.Fatalf("stale-session should be deleted, got err=%v", err)
	}
}

func TestRuntimeSessionListScopesTeamMemberAccessResources(t *testing.T) {
	ctx := context.Background()
	accessMgr := newTestAccessManagerWithObjects(t, &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "mcp-team-acme",
			Labels: map[string]string{
				platformUserIDLabel: "owner-1",
			},
		},
		Spec: mcpv1alpha1.MCPServerSpec{TeamID: "team-acme-id"},
	})
	if _, err := accessMgr.ApplySession(ctx, &k8sstore.MCPAgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "session-team", Namespace: "mcp-team-acme"},
		Spec: mcpaccess.MCPAgentSessionSpec{
			ServerRef:      mcpaccess.ServerReference{Name: "demo"},
			Subject:        mcpaccess.SubjectRef{HumanID: "other-user", TeamID: "team-acme-id"},
			ConsentedTrust: mcpaccess.TrustLevel("low"),
		},
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	server := &RuntimeServer{accessMgr: accessMgr}
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/sessions?namespace=mcp-team-acme", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "mcp-team-acme",
		Teams: []principalTeam{{
			ID:        "team-acme-id",
			Slug:      "acme",
			Namespace: "mcp-team-acme",
			Role:      teamRoleMember,
		}},
	}))
	recorder := httptest.NewRecorder()
	server.Access().handleRuntimeSessionList(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Sessions []mcpaccess.SessionSummary `json:"sessions"`
	}
	if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
		t.Fatalf("decode sessions: %v", err)
	}
	if len(payload.Sessions) != 0 {
		t.Fatalf("sessions = %#v, want no sensitive sessions", payload.Sessions)
	}
}

func TestRuntimeSessionListScopesBySubjectWithoutServerLookup(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	dynamicClient := dynamicfake.NewSimpleDynamicClient(scheme, &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "mcp-team-acme",
		},
		Spec: mcpv1alpha1.MCPServerSpec{TeamID: "team-acme-id"},
	})
	serverGets := 0
	serverLists := 0
	dynamicClient.Fake.PrependReactor("get", "mcpservers", func(ktesting.Action) (bool, runtime.Object, error) {
		serverGets++
		return false, nil, nil
	})
	dynamicClient.Fake.PrependReactor("list", "mcpservers", func(ktesting.Action) (bool, runtime.Object, error) {
		serverLists++
		return false, nil, nil
	})
	accessMgr := k8sstore.NewManager(dynamicClient, nil).WithSessionBackend(newMemorySessionBackend())
	for _, name := range []string{"session-one", "session-two"} {
		if _, err := accessMgr.ApplySession(ctx, &k8sstore.MCPAgentSession{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "mcp-team-acme"},
			Spec: mcpaccess.MCPAgentSessionSpec{
				ServerRef:      mcpaccess.ServerReference{Name: "demo"},
				Subject:        mcpaccess.SubjectRef{HumanID: "other-user", TeamID: "team-acme-id"},
				ConsentedTrust: mcpaccess.TrustLevel("low"),
			},
		}); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
	}
	serverGets = 0 // UID binding during seeding is separate from list behavior.
	server := &RuntimeServer{accessMgr: accessMgr}
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/sessions?namespace=mcp-team-acme", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "owner-1",
		Namespace: "mcp-team-acme",
		Teams: []principalTeam{{
			ID:        "team-acme-id",
			Slug:      "acme",
			Namespace: "mcp-team-acme",
			Role:      teamRoleOwner,
		}},
	}))
	recorder := httptest.NewRecorder()
	server.Access().handleRuntimeSessionList(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Sessions []mcpaccess.SessionSummary `json:"sessions"`
	}
	if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
		t.Fatalf("decode sessions: %v", err)
	}
	if len(payload.Sessions) != 2 {
		t.Fatalf("sessions = %#v, want both sessions visible", payload.Sessions)
	}
	if serverLists != 0 {
		t.Fatalf("server list calls = %d, want 0", serverLists)
	}
	if serverGets != 0 {
		t.Fatalf("server get calls = %d, want 0", serverGets)
	}
}

func TestRuntimeSessionToggleRejectsTeamMemberForTeamServer(t *testing.T) {
	ctx := context.Background()
	accessMgr := newTestAccessManagerWithObjects(t, &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "mcp-team-acme",
			Labels: map[string]string{
				platformUserIDLabel: "owner-1",
			},
		},
		Spec: mcpv1alpha1.MCPServerSpec{TeamID: "team-acme-id"},
	})
	if _, err := accessMgr.ApplySession(ctx, &k8sstore.MCPAgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "session-team", Namespace: "mcp-team-acme"},
		Spec: mcpaccess.MCPAgentSessionSpec{
			ServerRef:      mcpaccess.ServerReference{Name: "demo"},
			Subject:        mcpaccess.SubjectRef{HumanID: "other-user", TeamID: "team-acme-id"},
			ConsentedTrust: mcpaccess.TrustLevel("low"),
		},
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	server := &RuntimeServer{accessMgr: accessMgr}
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/sessions/mcp-team-acme/session-team/revoke", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "mcp-team-acme",
		Teams: []principalTeam{{
			ID:        "team-acme-id",
			Slug:      "acme",
			Namespace: "mcp-team-acme",
			Role:      teamRoleMember,
		}},
	}))
	recorder := httptest.NewRecorder()
	server.Access().handleSessionToggle(recorder, request, "mcp-team-acme", "session-team", true)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestRuntimeGrantApplyPreservesOmittedDisabled(t *testing.T) {
	ctx := context.Background()
	accessMgr := newTestAccessManager(t)
	server := &RuntimeServer{accessMgr: accessMgr}

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/grants", bytes.NewReader([]byte(`{
		"name": "grant-new",
		"namespace": "mcp-servers-org",
		"serverRef": {"name": "demo"},
		"subject": {"humanID": "user-1"},
		"allowedSideEffects": ["read"],
		"maxTrust": "low"
	}`)))
	server.Access().handleRuntimeGrantApply(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("new grant status = %d, body = %s", recorder.Code, recorder.Body.String())
	}

	if _, err := accessMgr.ApplyGrant(ctx, &k8sstore.MCPAccessGrant{
		ObjectMeta: metav1.ObjectMeta{Name: "grant-a", Namespace: "mcp-servers-org"},
		Spec: mcpaccess.MCPAccessGrantSpec{
			ServerRef: mcpaccess.ServerReference{Name: "demo"},
			Subject:   mcpaccess.SubjectRef{HumanID: "user-1"},
			MaxTrust:  mcpaccess.TrustLevel("low"),
			Disabled:  true,
		},
	}); err != nil {
		t.Fatalf("seed grant: %v", err)
	}

	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodPost, "/api/runtime/grants", bytes.NewReader([]byte(`{
		"name": "grant-a",
		"namespace": "mcp-servers-org",
		"serverRef": {"name": "demo"},
		"subject": {"humanID": "user-1"},
		"allowedSideEffects": ["read"],
		"maxTrust": "high"
	}`)))
	server.Access().handleRuntimeGrantApply(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	grant, err := accessMgr.GetGrant(ctx, "grant-a", "mcp-servers-org")
	if err != nil {
		t.Fatalf("get grant: %v", err)
	}
	if !grant.Spec.Disabled {
		t.Fatalf("omitted disabled reset grant state: %#v", grant.Spec)
	}

	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodPost, "/api/runtime/grants", bytes.NewReader([]byte(`{
		"name": "grant-a",
		"namespace": "mcp-servers-org",
		"serverRef": {"name": "demo"},
		"subject": {"humanID": "user-1"},
		"allowedSideEffects": ["read"],
		"maxTrust": "high",
		"disabled": false
	}`)))
	server.Access().handleRuntimeGrantApply(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	grant, err = accessMgr.GetGrant(ctx, "grant-a", "mcp-servers-org")
	if err != nil {
		t.Fatalf("get grant after explicit false: %v", err)
	}
	if grant.Spec.Disabled {
		t.Fatalf("explicit disabled=false did not update grant state: %#v", grant.Spec)
	}
}

func TestRuntimeSessionApplyPreservesOmittedRevoked(t *testing.T) {
	ctx := context.Background()
	accessMgr := newTestAccessManager(t)
	server := &RuntimeServer{accessMgr: accessMgr}

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/sessions", bytes.NewReader([]byte(`{
		"name": "session-new",
		"namespace": "mcp-servers-org",
		"serverRef": {"name": "demo"},
		"subject": {"humanID": "user-1"},
		"consentedTrust": "low"
	}`)))
	server.Access().handleRuntimeSessionApply(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("new session status = %d, body = %s", recorder.Code, recorder.Body.String())
	}

	if _, err := accessMgr.ApplySession(ctx, &k8sstore.MCPAgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "session-a", Namespace: "mcp-servers-org"},
		Spec: mcpaccess.MCPAgentSessionSpec{
			ServerRef:      mcpaccess.ServerReference{Name: "demo"},
			Subject:        mcpaccess.SubjectRef{HumanID: "user-1"},
			ConsentedTrust: mcpaccess.TrustLevel("low"),
			Revoked:        true,
		},
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodPost, "/api/runtime/sessions", bytes.NewReader([]byte(`{
		"name": "session-a",
		"namespace": "mcp-servers-org",
		"serverRef": {"name": "demo"},
		"subject": {"humanID": "user-1"},
		"consentedTrust": "medium"
	}`)))
	server.Access().handleRuntimeSessionApply(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	session, err := accessMgr.GetSession(ctx, "session-a", "mcp-servers-org")
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if !session.Spec.Revoked {
		t.Fatalf("omitted revoked reset session state: %#v", session.Spec)
	}

	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodPost, "/api/runtime/sessions", bytes.NewReader([]byte(`{
		"name": "session-a",
		"namespace": "mcp-servers-org",
		"serverRef": {"name": "demo"},
		"subject": {"humanID": "user-1"},
		"consentedTrust": "medium",
		"revoked": false
	}`)))
	server.Access().handleRuntimeSessionApply(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	session, err = accessMgr.GetSession(ctx, "session-a", "mcp-servers-org")
	if err != nil {
		t.Fatalf("get session after explicit false: %v", err)
	}
	if session.Spec.Revoked {
		t.Fatalf("explicit revoked=false did not update session state: %#v", session.Spec)
	}
}
