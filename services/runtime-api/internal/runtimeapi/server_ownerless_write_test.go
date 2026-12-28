package runtimeapi

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"
	"mcp-runtime-api/internal/k8sstore"
	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/pkg/controlplane"
	"mcp-runtime/pkg/k8sclient"
)

const ownerlessWriteTeamNamespace = "mcp-team-acme"

// serverWriteCase describes one principal acting on one existing server. The
// same table drives redeploy (apply with update), retire (delete) and the
// helper that both handlers share, so the write rule is pinned once per caller.
type serverWriteCase struct {
	name      string
	namespace string
	owner     string // platform.mcpruntime.org/user-id on the existing server; "" is ownerless
	principal principal
	allowed   bool
	// refusal is the delete/apply error body when the write is refused.
	applyRefusal  string
	deleteRefusal string
}

func serverWriteCases() []serverWriteCase {
	catalog := defaultOrgCatalogNamespace
	publisher := func(id string) principal {
		return principal{Role: roleUser, Subject: id, Namespace: id, AllowedNamespaces: []string{id}}
	}
	catalogNamespaceOwner := principal{Role: roleUser, Subject: "user-3", Namespace: "user-3", AllowedNamespaces: []string{"user-3", catalog}}
	admin := principal{Role: roleAdmin, Subject: "admin-1"}
	teamMember := func(id string) principal {
		return principal{Role: roleUser, Subject: id, Teams: []principalTeam{{ID: "team-acme", Slug: "acme", Namespace: ownerlessWriteTeamNamespace, Role: "member"}}}
	}
	const (
		applyNotOwned  = "server already exists and is not owned by this user"
		deleteNotOwned = "server is not owned by this user"
		forbiddenNS    = "forbidden namespace"
	)
	return []serverWriteCase{
		{name: "catalog owned server, owner", namespace: catalog, owner: "user-1", principal: publisher("user-1"), allowed: true},
		{name: "catalog owned server, non-owner publisher", namespace: catalog, owner: "user-1", principal: publisher("user-2"), applyRefusal: applyNotOwned, deleteRefusal: deleteNotOwned},
		{name: "catalog owned server, namespace owner who is not the server owner", namespace: catalog, owner: "user-1", principal: catalogNamespaceOwner, applyRefusal: applyNotOwned, deleteRefusal: deleteNotOwned},
		{name: "catalog owned server, platform administrator", namespace: catalog, owner: "user-1", principal: admin, allowed: true},

		{name: "catalog ownerless server, non-admin publisher", namespace: catalog, principal: publisher("user-2"), applyRefusal: applyNotOwned, deleteRefusal: deleteNotOwned},
		{name: "catalog ownerless server, namespace owner", namespace: catalog, principal: catalogNamespaceOwner, allowed: true},
		{name: "catalog ownerless server, platform administrator", namespace: catalog, principal: admin, allowed: true},

		{name: "team owned server, owner", namespace: ownerlessWriteTeamNamespace, owner: "user-1", principal: teamMember("user-1"), allowed: true},
		{name: "team owned server, other team member", namespace: ownerlessWriteTeamNamespace, owner: "user-1", principal: teamMember("user-2"), applyRefusal: applyNotOwned, deleteRefusal: deleteNotOwned},
		{name: "team ownerless server, team member", namespace: ownerlessWriteTeamNamespace, principal: teamMember("user-2"), allowed: true},
		{name: "team ownerless server, publisher outside the team", namespace: ownerlessWriteTeamNamespace, principal: publisher("user-2"), applyRefusal: forbiddenNS, deleteRefusal: forbiddenNS},
		{name: "team ownerless server, platform administrator", namespace: ownerlessWriteTeamNamespace, principal: admin, allowed: true},
	}
}

// imageRepository is the registry path the deploy-image rule accepts for the
// case's namespace: the team slug for a team namespace, the namespace otherwise.
func (c serverWriteCase) imageRepository() string {
	if c.namespace == ownerlessWriteTeamNamespace {
		return "registry.example.com/acme/demo"
	}
	return "registry.example.com/" + c.namespace + "/demo"
}

func (c serverWriteCase) existingServer() *mcpv1alpha1.MCPServer {
	server := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: c.namespace,
			UID:       types.UID(c.namespace + "-demo-uid"),
		},
		Spec: mcpv1alpha1.MCPServerSpec{
			Image:   c.imageRepository(),
			Gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(true)},
		},
	}
	if c.owner != "" {
		server.Labels = map[string]string{platformUserIDLabel: c.owner}
	}
	return server
}

func newServerWriteTestServer(t *testing.T, objects ...runtime.Object) (*RuntimeServer, *fakeAuditWriter) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	audit := &fakeAuditWriter{}
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic:   dynamicfake.NewSimpleDynamicClient(scheme, objects...),
			Clientset: kubernetesfake.NewSimpleClientset(),
		},
		audit: audit,
	}
	server.accessMgr = k8sstore.NewManager(server.k8sClients.Dynamic, server.k8sClients.Clientset).WithSessionBackend(newMemorySessionBackend())
	return server, audit
}

func deniedAuditMessages(audit *fakeAuditWriter, action string) []string {
	var messages []string
	for _, ev := range audit.events {
		if ev.Action == action && ev.Status == "denied" {
			messages = append(messages, ev.Message)
		}
	}
	return messages
}

func setServerWriteTestEnv(t *testing.T, mode string) {
	t.Helper()
	t.Setenv("PLATFORM_MODE", mode)
	t.Setenv("PLATFORM_TEAM_TRAEFIK_WATCH", "disabled")
	t.Setenv(envActiveServerLimit, "0")
	t.Setenv(envPushCooldown, "0s")
}

func TestServerWritableByPrincipalOwnershipMatrix(t *testing.T) {
	for _, mode := range []string{"org", "public"} {
		for _, tc := range serverWriteCases() {
			if tc.principal.Role == roleAdmin {
				// Handlers bypass the helper for administrators.
				continue
			}
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				setServerWriteTestEnv(t, mode)
				if got := serverWritableByPrincipal(*tc.existingServer(), tc.principal); got != tc.allowed {
					t.Fatalf("serverWritableByPrincipal = %v, want %v", got, tc.allowed)
				}
			})
		}
	}
}

func TestRuntimeServerRetireOwnershipMatrix(t *testing.T) {
	for _, mode := range []string{"org", "public"} {
		for _, tc := range serverWriteCases() {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				setServerWriteTestEnv(t, mode)
				server, audit := newServerWriteTestServer(t, tc.existingServer())
				request := httptest.NewRequest(http.MethodDelete, "/api/runtime/servers/"+tc.namespace+"/demo", nil)
				request = request.WithContext(withPrincipal(request.Context(), tc.principal))
				recorder := httptest.NewRecorder()

				server.HandleRuntimeServerItem(recorder, request)

				_, getErr := server.controlPlane().GetServer(context.Background(), tc.namespace, "demo")
				if tc.allowed {
					if recorder.Code != http.StatusOK {
						t.Fatalf("status = %d body = %s, want 200", recorder.Code, recorder.Body.String())
					}
					if getErr == nil {
						t.Fatal("server still exists after an allowed retire")
					}
					return
				}
				if recorder.Code != http.StatusForbidden {
					t.Fatalf("status = %d body = %s, want 403", recorder.Code, recorder.Body.String())
				}
				if !strings.Contains(recorder.Body.String(), tc.deleteRefusal) {
					t.Fatalf("body = %q, want %q", recorder.Body.String(), tc.deleteRefusal)
				}
				if getErr != nil {
					t.Fatalf("server must survive a refused retire: %v", getErr)
				}
				current, _ := server.controlPlane().GetServer(context.Background(), tc.namespace, "demo")
				if len(current.Annotations) != 0 {
					t.Fatalf("refused retire changed annotations: %v", current.Annotations)
				}
				if got := deniedAuditMessages(audit, "server_retire"); len(got) != 1 || got[0] != tc.deleteRefusal {
					t.Fatalf("denied server_retire audit = %v, want one %q", got, tc.deleteRefusal)
				}
			})
		}
	}
}

func TestRuntimeServerRedeployOwnershipMatrix(t *testing.T) {
	for _, mode := range []string{"org", "public"} {
		for _, tc := range serverWriteCases() {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				setServerWriteTestEnv(t, mode)
				server, audit := newServerWriteTestServer(t, tc.existingServer())
				body := fmt.Sprintf(`{"name":"demo","namespace":%q,"update":true,"spec":{"image":%q}}`, tc.namespace, tc.imageRepository()+":v2")
				request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(body)))
				request = request.WithContext(withPrincipal(request.Context(), tc.principal))
				recorder := httptest.NewRecorder()

				server.HandleRuntimeServers(recorder, request)

				current, err := server.controlPlane().GetServer(context.Background(), tc.namespace, "demo")
				if err != nil {
					t.Fatalf("GetServer: %v", err)
				}
				gotOwner := current.Labels[platformUserIDLabel]
				if tc.allowed {
					if recorder.Code != http.StatusOK {
						t.Fatalf("status = %d body = %s, want 200", recorder.Code, recorder.Body.String())
					}
					// A non-admin writer becomes the recorded owner; an
					// administrator preserves whatever was recorded.
					wantOwner := tc.principal.UserID()
					if tc.principal.Role == roleAdmin {
						wantOwner = tc.owner
					}
					if gotOwner != wantOwner {
						t.Fatalf("owner label = %q, want %q", gotOwner, wantOwner)
					}
					return
				}
				if recorder.Code != http.StatusForbidden {
					t.Fatalf("status = %d body = %s, want 403", recorder.Code, recorder.Body.String())
				}
				if !strings.Contains(recorder.Body.String(), tc.applyRefusal) {
					t.Fatalf("body = %q, want %q", recorder.Body.String(), tc.applyRefusal)
				}
				if gotOwner != tc.owner || strings.HasSuffix(current.Spec.Image, ":v2") {
					t.Fatalf("refused redeploy changed the server: owner=%q image=%q", gotOwner, current.Spec.Image)
				}
				// The namespace refusal on apply has never been audited; the
				// ownership refusal is.
				if tc.applyRefusal != "forbidden namespace" {
					if got := deniedAuditMessages(audit, "server_publish"); len(got) != 1 || got[0] != tc.applyRefusal {
						t.Fatalf("denied server_publish audit = %v, want one %q", got, tc.applyRefusal)
					}
				}
			})
		}
	}
}

// The publish quota counts servers through serverInfoOwnedByPrincipal. Tightening
// write authorization for ownerless shared-catalog servers must not move it.
func TestPublishQuotaCountForOwnerlessServersIsUnchanged(t *testing.T) {
	catalog := defaultOrgCatalogNamespace
	ownerless := func(name, namespace string) *mcpv1alpha1.MCPServer {
		return &mcpv1alpha1.MCPServer{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}}
	}
	objects := func() []runtime.Object {
		return []runtime.Object{
			ownerless("catalog-ownerless", catalog),
			ownedTestMCPServer("catalog-mine", catalog, "user-2"),
			ownedTestMCPServer("catalog-theirs", catalog, "user-1"),
			ownerless("personal-ownerless", "user-2"),
			ownedTestMCPServer("personal-mine", "user-2", "user-2"),
		}
	}
	publisher := principal{Role: roleUser, Subject: "user-2", Namespace: "user-2", AllowedNamespaces: []string{"user-2"}}
	catalogNamespaceOwner := principal{Role: roleUser, Subject: "user-2", Namespace: "user-2", AllowedNamespaces: []string{"user-2", catalog}}

	for _, mode := range []string{"org", "public"} {
		t.Run(mode, func(t *testing.T) {
			setServerWriteTestEnv(t, mode)
			server, _ := newServerWriteTestServer(t, objects()...)

			// catalog-mine, personal-ownerless, personal-mine: the ownerless
			// catalog server is not attributed to a plain publisher.
			if got, err := server.Deployments().countPrincipalActiveServers(context.Background(), publisher); err != nil || got != 3 {
				t.Fatalf("publisher count = %d err = %v, want 3", got, err)
			}
			// A principal who owns the catalog namespace is also charged for
			// its ownerless server.
			if got, err := server.Deployments().countPrincipalActiveServers(context.Background(), catalogNamespaceOwner); err != nil || got != 4 {
				t.Fatalf("catalog namespace owner count = %d err = %v, want 4", got, err)
			}

			// The quota predicate itself still attributes an ownerless
			// shared-catalog server to any publisher who is handed it.
			info := controlplane.ServerInfo{Name: "catalog-ownerless", Namespace: catalog}
			if !serverInfoOwnedByPrincipal(info, publisher) {
				t.Fatal("serverInfoOwnedByPrincipal(ownerless catalog server, publisher) = false, want true (quota predicate must not change)")
			}
			if serverInfoOwnedByPrincipal(controlplane.ServerInfo{Name: "catalog-theirs", Namespace: catalog, Labels: map[string]string{platformUserIDLabel: "user-1"}}, publisher) {
				t.Fatal("a server owned by another user must not count")
			}
		})
	}
}
