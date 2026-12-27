package runtimeapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"
	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/pkg/controlplane"
	"mcp-runtime/pkg/k8sclient"
)

func TestRuntimeServersIncludesMCPServerInventory(t *testing.T) {
	t.Setenv("MCP_PLATFORM_DOMAIN", "")
	t.Setenv("MCP_MCP_INGRESS_HOST", "")
	t.Setenv("MCP_REGISTRY_ENDPOINT", "10.43.69.247:5000")
	t.Setenv("MCP_REGISTRY_INGRESS_HOST", "registry.mcpruntime.org")
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	srv := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "demo-one",
			Namespace:         "mcp-servers-org",
			CreationTimestamp: metav1.Now(),
		},
		Spec: mcpv1alpha1.MCPServerSpec{
			Description:      "Demo server for basic arithmetic and text tools.",
			Image:            "10.43.69.247:5000/org/demo:latest",
			PublicPathPrefix: "demo-one",
			Tools: []mcpv1alpha1.ToolConfig{
				{Name: "add", Description: "Add two numbers", RequiredTrust: mcpv1alpha1.TrustLevelLow},
			},
			Prompts: []mcpv1alpha1.InventoryItem{
				{Name: "summarize"},
			},
			MCPResources: []mcpv1alpha1.InventoryItem{
				{Name: "repo://README.md"},
			},
			Tasks: []mcpv1alpha1.InventoryItem{
				{Name: "triage-incident"},
			},
		},
	}
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic:   dynamicfake.NewSimpleDynamicClient(scheme, srv),
			Clientset: kubernetesfake.NewSimpleClientset(),
		},
	}

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/servers?namespace=mcp-servers-org", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{Role: roleAdmin, Subject: "admin-1"}))
	server.HandleRuntimeServers(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Servers []serverInfo `json:"servers"`
	}
	if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Servers) != 1 {
		t.Fatalf("servers = %d, want 1", len(payload.Servers))
	}
	got := payload.Servers[0]
	if got.Name != "demo-one" || len(got.Tools) != 1 || got.Tools[0].Name != "add" {
		t.Fatalf("server inventory = %#v", got)
	}
	if got.Description != "Demo server for basic arithmetic and text tools." {
		t.Fatalf("description = %q", got.Description)
	}
	if got.Image != "registry.mcpruntime.org/org/demo:latest" {
		t.Fatalf("image = %q", got.Image)
	}
	if len(got.Prompts) != 1 || got.Prompts[0].Name != "summarize" {
		t.Fatalf("prompts = %#v", got.Prompts)
	}
	if len(got.Resources) != 1 || got.Resources[0].Name != "repo://README.md" {
		t.Fatalf("resources = %#v", got.Resources)
	}
	if len(got.Tasks) != 1 || got.Tasks[0].Name != "triage-incident" {
		t.Fatalf("tasks = %#v", got.Tasks)
	}
	if got.Endpoint != "/demo-one/mcp" {
		t.Fatalf("endpoint = %q, want /demo-one/mcp", got.Endpoint)
	}
	if got.AccessJSON == nil {
		t.Fatalf("access_json missing: %#v", got)
	}
	rawServers, ok := got.AccessJSON["mcpServers"].(map[string]any)
	if !ok {
		t.Fatalf("access_json.mcpServers = %#v", got.AccessJSON["mcpServers"])
	}
	rawServer, ok := rawServers["demo-one"].(map[string]any)
	if !ok {
		t.Fatalf("access_json.mcpServers.demo-one = %#v", rawServers["demo-one"])
	}
	if rawServer["type"] != "http" || rawServer["url"] != "/demo-one/mcp" {
		t.Fatalf("access_json server payload = %#v", rawServer)
	}
	if _, ok := rawServer["headers"]; ok {
		t.Fatalf("access_json should not include headers: %#v", rawServer)
	}
}

func TestRuntimeToolsCatalogScopesFiltersAndComputesRisk(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	srv := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "payments",
			Namespace:         "mcp-team-acme",
			CreationTimestamp: metav1.Now(),
		},
		Spec: mcpv1alpha1.MCPServerSpec{
			TeamID:           "acme",
			Image:            "payments:latest",
			PublicPathPrefix: "payments",
			Tools: []mcpv1alpha1.ToolConfig{
				{
					Name:          "refund_invoice",
					Description:   "Refund an invoice.",
					RequiredTrust: mcpv1alpha1.TrustLevelHigh,
					SideEffect:    mcpv1alpha1.ToolSideEffectDestructive,
					Labels:        map[string]string{"domain": "billing"},
				},
			},
		},
	}
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic:   dynamicfake.NewSimpleDynamicClient(scheme, srv),
			Clientset: kubernetesfake.NewSimpleClientset(),
		},
		liveInventoryProbe: staticLiveInventoryProber{inventory: &liveInventory{
			Tools: []liveInventoryTool{
				{Name: "refund_invoice", Description: "Refund an invoice."},
				{Name: "lookup_invoice", Description: "Look up invoice status."},
			},
		}},
	}
	waitForCachedInventory(t, server.Inventory().liveInventory(), controlplane.ServerInfoFromMCPServer(*srv, controlplane.ServerDeploymentStatus{}))

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/tools?namespace=mcp-team-acme&risk=high", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{Role: roleAdmin, Subject: "admin-1"}))
	server.Inventory().HandleRuntimeTools(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Tools []runtimeToolRow `json:"tools"`
	}
	if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Tools) != 1 {
		t.Fatalf("tools = %#v, want one high-risk declared tool", payload.Tools)
	}
	got := payload.Tools[0]
	if got.ToolName != "refund_invoice" || got.RiskLevel != "high" || got.DriftStatus != "declared" || !got.Declared || !got.Live {
		t.Fatalf("tool row = %#v", got)
	}
	if got.ConnectConfig == nil {
		t.Fatalf("connect_config missing: %#v", got)
	}

	recorder = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodGet, "/api/runtime/tools?namespace=mcp-team-acme&drift=ungoverned", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{Role: roleAdmin, Subject: "admin-1"}))
	server.Inventory().HandleRuntimeTools(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	payload.Tools = nil
	if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Tools) != 1 || payload.Tools[0].ToolName != "lookup_invoice" || payload.Tools[0].DriftStatus != "ungoverned" {
		t.Fatalf("ungoverned tools = %#v", payload.Tools)
	}
	if payload.Tools[0].RequiredTrust != "" || payload.Tools[0].RiskLevel != "" {
		t.Fatalf("ungoverned tool risk metadata = %#v, want empty trust and risk", payload.Tools[0])
	}
}

func TestHandleRuntimeToolsReturnsForbiddenForUnreadableNamespace(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic:   dynamicfake.NewSimpleDynamicClient(scheme),
			Clientset: kubernetesfake.NewSimpleClientset(),
		},
	}

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/tools?namespace=other-team", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{Role: roleUser, Subject: "user-1"}))
	server.Inventory().HandleRuntimeTools(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "forbidden namespace") {
		t.Fatalf("body = %s, want forbidden namespace", recorder.Body.String())
	}
}

type staticLiveInventoryProber struct {
	inventory *liveInventory
}

func (p staticLiveInventoryProber) probe(context.Context, controlplane.ServerInfo) (*liveInventory, error) {
	return p.inventory, nil
}

func TestPublicMCPEndpointHonorsPlatformDomain(t *testing.T) {
	t.Setenv("MCP_MCP_INGRESS_HOST", "")
	t.Setenv("MCP_PLATFORM_DOMAIN", "example.com")

	mcpServer := mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "demo-one", Namespace: "mcp-servers-org"},
	}
	endpoint := publicMCPEndpoint(mcpServer)
	if endpoint != "https://mcp.example.com/demo-one/mcp" {
		t.Fatalf("endpoint = %q, want platform domain MCP URL", endpoint)
	}
}

func TestRuntimeServerAccessJSONUsesForwardedLocalOrigin(t *testing.T) {
	t.Setenv("MCP_MCP_INGRESS_HOST", "")
	t.Setenv("MCP_PLATFORM_DOMAIN", "")

	mcpServer := mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "demo-one", Namespace: "mcp-servers-org"},
	}
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/servers", nil)
	request.Header.Set("X-Forwarded-Host", "localhost:18080")
	request.Header.Set("X-Forwarded-Proto", "http")

	got := serverInfoFromMCPServer(mcpServer, serverDeploymentStatus{}, request)
	if got.Endpoint != "/demo-one/mcp" {
		t.Fatalf("endpoint = %q, want local path", got.Endpoint)
	}
	if url := accessJSONServerURL(t, got, "demo-one"); url != "http://localhost:18080/demo-one/mcp" {
		t.Fatalf("access_json url = %q, want local origin URL", url)
	}
}

func TestRuntimeServerAccessJSONMapsForwardedPlatformOrigin(t *testing.T) {
	t.Setenv("MCP_MCP_INGRESS_HOST", "")
	t.Setenv("MCP_PLATFORM_DOMAIN", "")

	mcpServer := mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "demo-one", Namespace: "mcp-servers-org"},
	}
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/servers", nil)
	request.Header.Set("X-Forwarded-Host", "platform.mcpruntime.org")
	request.Header.Set("X-Forwarded-Proto", "https")

	got := serverInfoFromMCPServer(mcpServer, serverDeploymentStatus{}, request)
	if url := accessJSONServerURL(t, got, "demo-one"); url != "https://mcp.mcpruntime.org/demo-one/mcp" {
		t.Fatalf("access_json url = %q, want production MCP URL", url)
	}
}

func TestRuntimeServerAccessJSONIncludesHeaderAuthNames(t *testing.T) {
	mcpServer := mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "gitlab", Namespace: "mcp-team-tools"},
		Spec: mcpv1alpha1.MCPServerSpec{
			Auth: &mcpv1alpha1.AuthConfig{
				Mode:               "header",
				CredentialPresence: "any",
				Headers:            []string{"X-Example-Credential", "Private-Token", " Authorization "},
			},
		},
		Status: mcpv1alpha1.MCPServerStatus{URL: "https://mcp.example.com/gitlab/mcp"},
	}
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/servers", nil)
	got := serverInfoFromMCPServer(mcpServer, serverDeploymentStatus{}, request)
	if got.AuthMode != "header" || got.CredentialPresence != "any" {
		t.Fatalf("auth summary = %q %q", got.AuthMode, got.CredentialPresence)
	}
	if url := accessJSONServerURL(t, got, "gitlab"); url != "https://mcp.example.com/gitlab/mcp" {
		t.Fatalf("access_json url = %q", url)
	}
	rawServers := got.AccessJSON["mcpServers"].(map[string]any)
	rawServer := rawServers["gitlab"].(map[string]any)
	headers, ok := rawServer["headers"].(map[string]any)
	if !ok {
		t.Fatalf("access_json headers = %#v", rawServer["headers"])
	}
	if headers["X-Example-Credential"] != "" || headers["Private-Token"] != "" || headers["Authorization"] != "" {
		t.Fatalf("headers = %#v, want empty fill-in values", headers)
	}
	for _, key := range []string{"credential_presence", "credentialPresence"} {
		if _, ok := rawServer[key]; ok {
			t.Fatalf("client snippet must not add %s: %#v", key, rawServer)
		}
	}
}

func accessJSONServerURL(t *testing.T, info serverInfo, name string) string {
	t.Helper()
	rawServers, ok := info.AccessJSON["mcpServers"].(map[string]any)
	if !ok {
		t.Fatalf("access_json.mcpServers = %#v", info.AccessJSON["mcpServers"])
	}
	rawServer, ok := rawServers[name].(map[string]any)
	if !ok {
		t.Fatalf("access_json.mcpServers.%s = %#v", name, rawServers[name])
	}
	url, _ := rawServer["url"].(string)
	return url
}

func TestRuntimeServersAdminDefaultsToAllNamespaces(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	team := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "team-server",
			Namespace: "mcp-team-acme",
		},
		Spec: mcpv1alpha1.MCPServerSpec{Image: "demo:latest"},
	}
	org := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "org-server",
			Namespace: defaultOrgCatalogNamespace,
		},
		Spec: mcpv1alpha1.MCPServerSpec{Image: "demo:latest"},
	}
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic:   dynamicfake.NewSimpleDynamicClient(scheme, team, org),
			Clientset: kubernetesfake.NewSimpleClientset(),
		},
	}

	request := httptest.NewRequest(http.MethodGet, "/api/runtime/servers", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{Role: roleAdmin, Subject: "admin-1"}))
	recorder := httptest.NewRecorder()
	server.HandleRuntimeServers(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}

	var payload struct {
		Servers []serverInfo `json:"servers"`
	}
	if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(payload.Servers) != 2 {
		t.Fatalf("servers = %#v, want both namespaces", payload.Servers)
	}
	if payload.Servers[0].Namespace != defaultOrgCatalogNamespace || payload.Servers[0].Name != "org-server" {
		t.Fatalf("first server = %#v, want org-server sorted by namespace", payload.Servers[0])
	}
	if payload.Servers[1].Namespace != "mcp-team-acme" || payload.Servers[1].Name != "team-server" {
		t.Fatalf("second server = %#v, want team-server", payload.Servers[1])
	}
}

func TestRuntimeServersNonAdminDefaultsToAccessibleCatalog(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	shared := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "shared-server",
			Namespace: "mcp-servers-org",
		},
		Spec: mcpv1alpha1.MCPServerSpec{
			Image: "demo:latest",
		},
	}
	private := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "private-server",
			Namespace: "user-1",
		},
		Spec: mcpv1alpha1.MCPServerSpec{
			Image: "demo:latest",
		},
	}
	team := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "team-server",
			Namespace: "mcp-team-acme",
		},
		Spec: mcpv1alpha1.MCPServerSpec{
			Image:  "demo:latest",
			TeamID: "team-acme-id",
		},
	}
	otherTeam := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "other-team-server",
			Namespace: "mcp-team-other",
		},
		Spec: mcpv1alpha1.MCPServerSpec{
			Image:  "demo:latest",
			TeamID: "team-other-id",
		},
	}
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic:   dynamicfake.NewSimpleDynamicClient(scheme, shared, private, team, otherTeam),
			Clientset: kubernetesfake.NewSimpleClientset(),
		},
	}

	request := httptest.NewRequest(http.MethodGet, "/api/runtime/servers", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "user-1",
		AllowedNamespaces: []string{
			"user-1",
			defaultOrgCatalogNamespace,
			"mcp-team-acme",
		},
		Teams: []principalTeam{{
			ID:        "team-acme-id",
			Slug:      "acme",
			Namespace: "mcp-team-acme",
			Role:      teamRoleMember,
		}},
	}))
	recorder := httptest.NewRecorder()
	server.HandleRuntimeServers(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}

	var payload struct {
		Servers []serverInfo `json:"servers"`
	}
	if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	got := make([]string, 0, len(payload.Servers))
	for _, server := range payload.Servers {
		got = append(got, server.Namespace+"/"+server.Name)
	}
	want := []string{"mcp-servers-org/shared-server", "mcp-team-acme/team-server", "user-1/private-server"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("servers = %#v, want %v", got, want)
	}
}

func TestRuntimeServersAnonymousRequestRejected(t *testing.T) {
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic:   dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()),
			Clientset: kubernetesfake.NewSimpleClientset(),
		},
	}
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/servers", nil)
	recorder := httptest.NewRecorder()

	server.HandleRuntimeServers(recorder, request)

	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestRuntimeServersNonAdminRejectsOtherNamespace(t *testing.T) {
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic:   dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()),
			Clientset: kubernetesfake.NewSimpleClientset(),
		},
	}
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/servers?namespace=another-ns", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "user-1",
		AllowedNamespaces: []string{
			"user-1",
			defaultOrgCatalogNamespace,
		},
	}))
	recorder := httptest.NewRecorder()
	server.HandleRuntimeServers(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}
