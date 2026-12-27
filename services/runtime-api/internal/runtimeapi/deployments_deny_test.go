package runtimeapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"

	"mcp-runtime/pkg/k8sclient"
	"mcp-runtime/pkg/passport"
)

func postDeployment(server *RuntimeServer, p *principal, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/api/deployments", strings.NewReader(body))
	if p != nil {
		request = request.WithContext(withPrincipal(request.Context(), *p))
	}
	recorder := httptest.NewRecorder()
	server.Deployments().HandleDeployments(recorder, request)
	return recorder
}

func TestHandleDeploymentsApplyDenyBranches(t *testing.T) {
	member := principal{
		Role:              roleUser,
		Subject:           "user-1",
		Namespace:         "team-a",
		AllowedNamespaces: []string{"team-a"},
		Teams:             []passport.PrincipalTeam{{ID: "t-a", Slug: "a", Namespace: "team-a", Role: "member"}},
	}
	loneNamespace := principal{Role: roleUser, Subject: "user-2", Namespace: "solo", AllowedNamespaces: []string{"solo"}}
	noNamespace := principal{Role: roleUser, Subject: "user-3"}
	const image = `"image":"registry.mcpruntime.org/team-a/demo:latest"`

	tests := []struct {
		name       string
		principal  *principal
		body       string
		wantStatus int
		wantBody   string
		wantAudit  string // empty means no audit event is expected
	}{
		{"no principal", nil, `{"name":"demo",` + image + `}`, http.StatusUnauthorized, "unauthorized", ""},
		{"malformed body", &member, `{`, http.StatusBadRequest, "invalid request body", ""},
		{"oversize body", &member, `{"name":"` + strings.Repeat("a", deploymentApplyMaxBytes) + `"}`, http.StatusRequestEntityTooLarge, "request body exceeds", ""},
		{"missing image", &member, `{"name":"demo"}`, http.StatusBadRequest, "name and image are required", "name and image are required"},
		{"missing name", &member, `{` + image + `}`, http.StatusBadRequest, "name and image are required", "name and image are required"},
		{"no namespace anywhere", &noNamespace, `{"name":"demo",` + image + `}`, http.StatusBadRequest, "namespace required", "namespace required"},
		{"wrong team namespace", &member, `{"name":"demo","namespace":"team-b",` + image + `}`, http.StatusForbidden, "forbidden", "forbidden"},
		{"own namespace that is not a team namespace", &loneNamespace, `{"name":"demo",` + image + `}`, http.StatusForbidden, "tenant deployments require a team namespace", "tenant deployments require a team namespace"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := kubernetesfake.NewSimpleClientset()
			audit := &fakeAuditWriter{}
			server := &RuntimeServer{k8sClients: &k8sclient.Clients{Clientset: client}, audit: audit}

			rec := postDeployment(server, tc.principal, tc.body)

			if rec.Code != tc.wantStatus || !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			deployments, err := client.AppsV1().Deployments(metav1.NamespaceAll).List(context.Background(), metav1.ListOptions{})
			if err != nil || len(deployments.Items) != 0 {
				t.Fatalf("denied request created deployments: %+v (%v)", deployments, err)
			}
			namespaces, _ := client.CoreV1().Namespaces().List(context.Background(), metav1.ListOptions{})
			if len(namespaces.Items) != 0 {
				t.Fatalf("denied request created namespaces: %+v", namespaces.Items)
			}
			if tc.wantAudit == "" {
				if len(audit.events) != 0 {
					t.Fatalf("unexpected audit events: %+v", audit.events)
				}
				return
			}
			if len(audit.events) != 1 {
				t.Fatalf("audit events = %+v", audit.events)
			}
			ev := audit.events[0]
			if ev.Action != "deployment_apply" || ev.Status != "denied" || !strings.Contains(ev.Message, tc.wantAudit) {
				t.Fatalf("audit event = %#v", ev)
			}
		})
	}
}

func TestHandleDeploymentsRejectsUnsupportedMethod(t *testing.T) {
	server := &RuntimeServer{k8sClients: &k8sclient.Clients{Clientset: kubernetesfake.NewSimpleClientset()}}
	request := httptest.NewRequest(http.MethodPut, "/api/deployments", nil)
	recorder := httptest.NewRecorder()
	server.Deployments().HandleDeployments(recorder, request)
	if recorder.Code != http.StatusMethodNotAllowed || recorder.Header().Get("Allow") != "GET, POST" {
		t.Fatalf("status=%d allow=%q", recorder.Code, recorder.Header().Get("Allow"))
	}
}

func TestHandleAdminDeploymentsDeniesNonAdmins(t *testing.T) {
	client := kubernetesfake.NewSimpleClientset()
	server := &RuntimeServer{k8sClients: &k8sclient.Clients{Clientset: client}}
	for name, p := range map[string]*principal{
		"no principal": nil,
		"tenant user":  {Role: roleUser, Subject: "u", Namespace: "team-a", AllowedNamespaces: []string{"team-a"}},
	} {
		t.Run(name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/api/admin/deployments?namespace=team-a", nil)
			if p != nil {
				request = request.WithContext(withPrincipal(request.Context(), *p))
			}
			recorder := httptest.NewRecorder()
			server.Deployments().HandleAdminDeployments(recorder, request)
			if recorder.Code != http.StatusForbidden || strings.Contains(recorder.Body.String(), "deployments\"") {
				t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
			}
		})
	}
	t.Run("admin is allowed", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodGet, "/api/admin/deployments", nil)
		request = request.WithContext(withPrincipal(request.Context(), principal{Role: roleAdmin, Subject: "a"}))
		recorder := httptest.NewRecorder()
		server.Deployments().HandleAdminDeployments(recorder, request)
		if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"deployments"`) {
			t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
		}
	})
	t.Run("non-GET is rejected before authorization", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodPost, "/api/admin/deployments", nil)
		recorder := httptest.NewRecorder()
		server.Deployments().HandleAdminDeployments(recorder, request)
		if recorder.Code != http.StatusMethodNotAllowed || recorder.Header().Get("Allow") != http.MethodGet {
			t.Fatalf("status=%d allow=%q", recorder.Code, recorder.Header().Get("Allow"))
		}
	})
}
