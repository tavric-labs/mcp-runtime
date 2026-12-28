package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"
	kubetesting "k8s.io/client-go/testing"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/pkg/k8sclient"
)

func TestListServersProjectsMCPServerInventoryAndDeploymentStatus(t *testing.T) {
	t.Setenv("MCP_PLATFORM_DOMAIN", "")
	t.Setenv("MCP_MCP_INGRESS_HOST", "")
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	replicas := int32(2)
	server := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "demo-one",
			Namespace:         "mcp-servers-org",
			CreationTimestamp: metav1.Now(),
		},
		Spec: mcpv1alpha1.MCPServerSpec{
			Description:      "Demo server",
			PublicPathPrefix: "demo-one",
			Prompts:          []mcpv1alpha1.InventoryItem{{Name: "summarize"}},
		},
	}
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo-one",
			Namespace: "mcp-servers-org",
			Labels: map[string]string{
				"app.kubernetes.io/managed-by":     "mcp-runtime",
				"mcpruntime.org/rollout-track":     "stable",
				"app.kubernetes.io/part-of":        "test",
				"app.kubernetes.io/component-test": "server",
			},
		},
		Spec:   appsv1.DeploymentSpec{Replicas: &replicas},
		Status: appsv1.DeploymentStatus{ReadyReplicas: 1},
	}
	mgr := New(&k8sclient.Clients{
		Dynamic:   fake.NewSimpleDynamicClient(scheme, server),
		Clientset: kubernetesfake.NewSimpleClientset(deployment),
	})

	result, err := mgr.ListServers(context.Background(), "mcp-servers-org")
	if err != nil {
		t.Fatalf("ListServers returned error: %v", err)
	}
	if result.UsedDeploymentFallback {
		t.Fatal("ListServers used deployment fallback unexpectedly")
	}
	if len(result.Servers) != 1 {
		t.Fatalf("servers = %d, want 1", len(result.Servers))
	}
	got := result.Servers[0]
	if got.Name != "demo-one" || got.Ready != "1/2" || got.Status != "Degraded" {
		t.Fatalf("server summary = %#v", got)
	}
	if got.Endpoint != "/demo-one/mcp" {
		t.Fatalf("endpoint = %q, want /demo-one/mcp", got.Endpoint)
	}
	if len(got.Prompts) != 1 || got.Prompts[0].Name != "summarize" {
		t.Fatalf("prompts = %#v", got.Prompts)
	}
}

func TestServerInfoProjectsOperatorErrorOverReadyDeployment(t *testing.T) {
	message := "analytics.ingestURL is required when spec.analytics is set"
	server := mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "mcp-team-core"},
		Status: mcpv1alpha1.MCPServerStatus{
			Phase:   "Error",
			Message: message,
			Conditions: []metav1.Condition{{
				Type: "DeploymentReady", Status: metav1.ConditionFalse,
				Reason: "Error", Message: message,
			}},
		},
	}
	got := ServerInfoFromMCPServer(server, ServerDeploymentStatus{Ready: "1/1", Status: "Ready"})
	if got.Status != "Error" || got.Ready != "1/1" || got.Message != message || len(got.Conditions) != 1 || got.Conditions[0].Reason != "Error" {
		t.Fatalf("operator error projection = %+v", got)
	}
}

func TestListServersEmptyCatalogDoesNotRequireDeploymentList(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	clientset := kubernetesfake.NewSimpleClientset()
	clientset.PrependReactor("list", "deployments", func(kubetesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "apps", Resource: "deployments"}, "", nil)
	})
	mgr := New(&k8sclient.Clients{
		Dynamic:   fake.NewSimpleDynamicClient(scheme),
		Clientset: clientset,
	})

	result, err := mgr.ListServers(context.Background(), "mcp-servers-org")
	if err != nil {
		t.Fatalf("ListServers returned error for empty catalog: %v", err)
	}
	if len(result.Servers) != 0 {
		t.Fatalf("servers = %#v, want empty", result.Servers)
	}
}

func TestListServersWithOptionsFiltersMCPServersByLabel(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	owned := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "owned",
			Namespace: "mcp-servers-org",
			Labels: map[string]string{
				"platform.mcpruntime.org/user-id": "user-1",
			},
		},
		Spec: mcpv1alpha1.MCPServerSpec{Image: "demo:latest"},
	}
	other := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "other",
			Namespace: "mcp-servers-org",
			Labels: map[string]string{
				"platform.mcpruntime.org/user-id": "user-2",
			},
		},
		Spec: mcpv1alpha1.MCPServerSpec{Image: "demo:latest"},
	}
	mgr := New(&k8sclient.Clients{
		Dynamic:   fake.NewSimpleDynamicClient(scheme, owned, other),
		Clientset: kubernetesfake.NewSimpleClientset(),
	})

	result, err := mgr.ListServersWithOptions(context.Background(), "mcp-servers-org", ListServersOptions{
		LabelSelector:        "platform.mcpruntime.org/user-id=user-1",
		SkipDeploymentStatus: true,
	})
	if err != nil {
		t.Fatalf("ListServersWithOptions returned error: %v", err)
	}
	if len(result.Servers) != 1 || result.Servers[0].Name != "owned" {
		t.Fatalf("servers = %#v, want only owned", result.Servers)
	}
}

func TestListServersFallsBackToDeploymentsWhenMCPServerListFails(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	replicas := int32(1)
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "legacy-demo",
			Namespace:         "mcp-servers-org",
			CreationTimestamp: metav1.Now(),
			Labels: map[string]string{
				"app.kubernetes.io/managed-by": "mcp-runtime",
				"mcpruntime.org/rollout-track": "stable",
			},
		},
		Spec:   appsv1.DeploymentSpec{Replicas: &replicas},
		Status: appsv1.DeploymentStatus{ReadyReplicas: 1},
	}
	dynamicClient := fake.NewSimpleDynamicClientWithCustomListKinds(scheme, map[schema.GroupVersionResource]string{
		MCPServerGVR: "MCPServerList",
	})
	dynamicClient.PrependReactor("list", "mcpservers", func(action kubetesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewNotFound(schema.GroupResource{Group: mcpv1alpha1.Group, Resource: mcpv1alpha1.MCPServerResource}, "")
	})
	mgr := New(&k8sclient.Clients{
		Dynamic:   dynamicClient,
		Clientset: kubernetesfake.NewSimpleClientset(deployment),
	})

	result, err := mgr.ListServers(context.Background(), "mcp-servers-org")
	if err != nil {
		t.Fatalf("ListServers returned error: %v", err)
	}
	if !result.UsedDeploymentFallback || result.CRDError == nil {
		t.Fatalf("fallback metadata = %#v", result)
	}
	if len(result.Servers) != 1 || result.Servers[0].Name != "legacy-demo" || result.Servers[0].Status != "Ready" {
		t.Fatalf("servers = %#v", result.Servers)
	}
}

func legacyStableDeployment() *appsv1.Deployment {
	replicas := int32(1)
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "legacy-demo",
			Namespace: "mcp-servers-org",
			Labels: map[string]string{
				"app.kubernetes.io/managed-by": "mcp-runtime",
				"mcpruntime.org/rollout-track": "stable",
			},
		},
		Spec:   appsv1.DeploymentSpec{Replicas: &replicas},
		Status: appsv1.DeploymentStatus{ReadyReplicas: 1},
	}
}

// A failed MCPServer read is not the same as "no MCPServer resource": callers
// such as the active-server quota must see the error instead of a
// Deployment-derived list that looks authoritative.
func TestListServersReturnsMCPServerListErrorsInsteadOfFallingBack(t *testing.T) {
	resource := schema.GroupResource{Group: mcpv1alpha1.Group, Resource: mcpv1alpha1.MCPServerResource}
	tests := []struct {
		name  string
		err   error
		check func(error) bool
	}{
		{"throttled", apierrors.NewTooManyRequests("slow down", 1), apierrors.IsTooManyRequests},
		{"unavailable", apierrors.NewServiceUnavailable("apiserver restarting"), apierrors.IsServiceUnavailable},
		{"forbidden", apierrors.NewForbidden(resource, "", errors.New("denied")), apierrors.IsForbidden},
		{"internal", apierrors.NewInternalError(errors.New("etcd timeout")), apierrors.IsInternalError},
		{"transport", errors.New("connection reset by peer"), func(err error) bool { return err != nil }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
				t.Fatalf("AddToScheme: %v", err)
			}
			dynamicClient := fake.NewSimpleDynamicClientWithCustomListKinds(scheme, map[schema.GroupVersionResource]string{
				MCPServerGVR: "MCPServerList",
			})
			dynamicClient.PrependReactor("list", "mcpservers", func(kubetesting.Action) (bool, runtime.Object, error) {
				return true, nil, tc.err
			})
			clientset := kubernetesfake.NewSimpleClientset(legacyStableDeployment())
			mgr := New(&k8sclient.Clients{Dynamic: dynamicClient, Clientset: clientset})

			result, err := mgr.ListServersWithOptions(context.Background(), "mcp-servers-org", ListServersOptions{
				LabelSelector: "platform.mcpruntime.org/user-id=u1",
			})
			if err == nil || !tc.check(err) {
				t.Fatalf("err = %v, want the MCPServer list error", err)
			}
			if len(result.Servers) != 0 || result.UsedDeploymentFallback {
				t.Fatalf("no Deployment fallback expected, got %#v", result)
			}
			if result.CRDError == nil {
				t.Fatal("CRDError must carry the list error")
			}
			for _, action := range clientset.Actions() {
				if action.GetResource().Resource == "deployments" {
					t.Fatalf("Deployments must not be listed after a failed MCPServer read: %v", action)
				}
			}
		})
	}
}

func TestListServersFallsBackToDeploymentsWhenMCPServerKindHasNoMatch(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	dynamicClient := fake.NewSimpleDynamicClientWithCustomListKinds(scheme, map[schema.GroupVersionResource]string{
		MCPServerGVR: "MCPServerList",
	})
	dynamicClient.PrependReactor("list", "mcpservers", func(kubetesting.Action) (bool, runtime.Object, error) {
		return true, nil, &meta.NoResourceMatchError{PartialResource: MCPServerGVR}
	})
	mgr := New(&k8sclient.Clients{
		Dynamic:   dynamicClient,
		Clientset: kubernetesfake.NewSimpleClientset(legacyStableDeployment()),
	})

	result, err := mgr.ListServers(context.Background(), "mcp-servers-org")
	if err != nil {
		t.Fatalf("ListServers returned error: %v", err)
	}
	if !result.UsedDeploymentFallback || len(result.Servers) != 1 || result.Servers[0].Name != "legacy-demo" {
		t.Fatalf("fallback result = %#v", result)
	}
}

func TestApplyServerCreatesAndUpdatesMCPServer(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	mgr := New(&k8sclient.Clients{
		Dynamic:   fake.NewSimpleDynamicClient(scheme),
		Clientset: kubernetesfake.NewSimpleClientset(),
	})

	created, err := mgr.ApplyServer(context.Background(), &mcpv1alpha1.MCPServer{
		TypeMeta: metav1.TypeMeta{APIVersion: mcpv1alpha1.GroupVersion.String(), Kind: "MCPServer"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "mcp-servers-org",
		},
		Spec: mcpv1alpha1.MCPServerSpec{Image: "registry.example.com/core/demo", Description: "before"},
	})
	if err != nil {
		t.Fatalf("ApplyServer create returned error: %v", err)
	}
	if created.Spec.Description != "before" {
		t.Fatalf("created description = %q", created.Spec.Description)
	}

	updated, err := mgr.ApplyServer(context.Background(), &mcpv1alpha1.MCPServer{
		TypeMeta: metav1.TypeMeta{APIVersion: mcpv1alpha1.GroupVersion.String(), Kind: "MCPServer"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "mcp-servers-org",
		},
		Spec: mcpv1alpha1.MCPServerSpec{Image: "registry.example.com/core/demo", Description: "after"},
	})
	if err != nil {
		t.Fatalf("ApplyServer update returned error: %v", err)
	}
	if updated.Spec.Description != "after" {
		t.Fatalf("updated description = %q", updated.Spec.Description)
	}
}

func TestPublicMCPEndpointHonorsPlatformDomain(t *testing.T) {
	t.Setenv("MCP_MCP_INGRESS_HOST", "")
	t.Setenv("MCP_PLATFORM_DOMAIN", "example.com")

	got := PublicMCPEndpoint(mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "demo-one", Namespace: "mcp-servers-org"},
	})
	if got != "https://mcp.example.com/demo-one/mcp" {
		t.Fatalf("endpoint = %q, want platform domain MCP URL", got)
	}
}

func TestPublicMCPEndpointPrefersOperatorPublishedURL(t *testing.T) {
	t.Setenv("MCP_MCP_INGRESS_HOST", "")
	t.Setenv("MCP_PLATFORM_DOMAIN", "example.com")

	got := PublicMCPEndpoint(mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "demo-one", Namespace: "mcp-servers-org"},
		Status:     mcpv1alpha1.MCPServerStatus{URL: "http://mcp.internal.example/demo-one/mcp"},
	})
	if got != "http://mcp.internal.example/demo-one/mcp" {
		t.Fatalf("endpoint = %q, want the operator-published status.url", got)
	}
}

// The ingress routes on publicPathPrefix when it is set, so the fallback must
// resolve the path the same way instead of preferring spec.ingressPath.
func TestPublicMCPEndpointFallbackFollowsIngressPathPrecedence(t *testing.T) {
	t.Setenv("MCP_MCP_INGRESS_HOST", "")
	t.Setenv("MCP_PLATFORM_DOMAIN", "example.com")

	got := PublicMCPEndpoint(mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "demo-one", Namespace: "mcp-servers-org"},
		Spec: mcpv1alpha1.MCPServerSpec{
			IngressPath:      "/demo-one/mcp",
			PublicPathPrefix: "tools/demo",
		},
	})
	if got != "https://mcp.example.com/tools/demo/mcp" {
		t.Fatalf("endpoint = %q, want the publicPathPrefix route", got)
	}
}

func TestMCPServerGVR(t *testing.T) {
	want := schema.GroupVersionResource{Group: "mcpruntime.org", Version: "v1alpha1", Resource: "mcpservers"}
	if MCPServerGVR != want {
		t.Fatalf("MCPServerGVR = %#v, want %#v", MCPServerGVR, want)
	}
}

func TestServerInfoProjectsGatewayEnabled(t *testing.T) {
	tests := []struct {
		name    string
		gateway *mcpv1alpha1.GatewayConfig
		want    bool
	}{
		{name: "omitted", want: true},
		{name: "empty", gateway: &mcpv1alpha1.GatewayConfig{}, want: true},
		{name: "disabled", gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(false)}},
		{name: "enabled", gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(true)}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ServerInfoFromMCPServer(mcpv1alpha1.MCPServer{
				ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team-demo"},
				Spec:       mcpv1alpha1.MCPServerSpec{Gateway: tt.gateway},
			}, ServerDeploymentStatus{})
			if got.GatewayEnabled != tt.want {
				t.Fatalf("GatewayEnabled = %t, want %t", got.GatewayEnabled, tt.want)
			}
			encoded, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			var payload map[string]any
			if err := json.Unmarshal(encoded, &payload); err != nil {
				t.Fatal(err)
			}
			if enabled, exists := payload["gateway_enabled"]; !exists || enabled != tt.want {
				t.Fatalf("JSON must report gateway state, including false: %s", encoded)
			}
		})
	}
}

func TestServerInfoStatusWaitsForOperatorPhaseWhenGatewayEnabled(t *testing.T) {
	deploymentReady := ServerDeploymentStatus{Ready: "1/1", Status: "Ready"}
	tests := []struct {
		name    string
		gateway *mcpv1alpha1.GatewayConfig
		phase   string
		want    string
	}{
		{name: "gateway on, phase Ready", gateway: &mcpv1alpha1.GatewayConfig{}, phase: "Ready", want: "Ready"},
		{name: "gateway on, phase PartiallyReady", gateway: &mcpv1alpha1.GatewayConfig{}, phase: "PartiallyReady", want: "PartiallyReady"},
		{name: "gateway on, phase empty", gateway: &mcpv1alpha1.GatewayConfig{}, phase: "", want: "Pending"},
		{name: "gateway off, phase empty", gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(false)}, phase: "", want: "Ready"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ServerInfoFromMCPServer(mcpv1alpha1.MCPServer{
				ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "team-demo"},
				Spec:       mcpv1alpha1.MCPServerSpec{Gateway: tt.gateway},
				Status:     mcpv1alpha1.MCPServerStatus{Phase: tt.phase},
			}, deploymentReady)
			if got.Status != tt.want {
				t.Fatalf("Status = %q, want %q", got.Status, tt.want)
			}
			if got.Ready != "1/1" {
				t.Fatalf("Ready = %q, want 1/1", got.Ready)
			}
		})
	}
}

func TestServerInfoAuthSupport(t *testing.T) {
	for _, tt := range []struct {
		name string
		spec mcpv1alpha1.MCPServerSpec
		want string
	}{
		{name: "gateway without OAuth configuration"},
		{name: "operator-defaulted OAuth issuer", spec: mcpv1alpha1.MCPServerSpec{Auth: &mcpv1alpha1.AuthConfig{}}, want: "oauth"},
		{name: "direct without declared auth", spec: mcpv1alpha1.MCPServerSpec{Gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(false)}}},
		{name: "direct OAuth", spec: mcpv1alpha1.MCPServerSpec{Gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(false)}, Auth: &mcpv1alpha1.AuthConfig{IssuerURL: "https://issuer.example"}}, want: "oauth"},
		{name: "delegated headers", spec: mcpv1alpha1.MCPServerSpec{Auth: &mcpv1alpha1.AuthConfig{Mode: "header", Headers: []string{"X-Token"}}}, want: "header"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := ServerInfoFromMCPServer(mcpv1alpha1.MCPServer{Spec: tt.spec}, ServerDeploymentStatus{})
			if got.AuthMode != tt.want {
				t.Fatalf("AuthMode = %q, want %q", got.AuthMode, tt.want)
			}
		})
	}
}

func TestServerInfoReportsEgressDeclarationAndApproval(t *testing.T) {
	declared := mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "youtube",
			Namespace:   "mcp-servers-org",
			Annotations: map[string]string{"mcpruntime.org/egress-approved": "true"},
		},
		Spec: mcpv1alpha1.MCPServerSpec{
			Image:  "registry.example.com/youtube",
			Egress: &mcpv1alpha1.EgressConfig{Hosts: []string{"www.googleapis.com"}},
		},
	}
	info := ServerInfoFromMCPServer(declared, ServerDeploymentStatus{})
	if info.Egress == nil {
		t.Fatal("egress was not reported")
	}
	if len(info.Egress.Hosts) != 1 || info.Egress.Hosts[0] != "www.googleapis.com" {
		t.Fatalf("hosts = %v", info.Egress.Hosts)
	}
	if len(info.Egress.Ports) != 1 || info.Egress.Ports[0] != 443 {
		t.Fatalf("ports = %v, want the default 443 spelled out", info.Egress.Ports)
	}
	if !info.Egress.Approved {
		t.Fatal("approved = false, want true for an annotated server")
	}

	declared.Annotations = nil
	if got := ServerInfoFromMCPServer(declared, ServerDeploymentStatus{}).Egress; got == nil || got.Approved {
		t.Fatalf("egress = %+v, want declared but not approved", got)
	}

	declared.Spec.Egress = nil
	declared.Annotations = map[string]string{"mcpruntime.org/egress-approved": "true"}
	if got := ServerInfoFromMCPServer(declared, ServerDeploymentStatus{}).Egress; got != nil {
		t.Fatalf("egress = %+v, want none when nothing is declared (a stray annotation approves nothing)", got)
	}
}

// unconvertibleMCPServer returns an MCPServer object whose spec cannot be
// decoded into the typed API struct (servicePort holds a string).
func unconvertibleMCPServer(name, namespace string, labels map[string]string) *unstructured.Unstructured {
	labelValues := map[string]any{}
	for key, value := range labels {
		labelValues[key] = value
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": mcpv1alpha1.GroupVersion.String(),
		"kind":       "MCPServer",
		"metadata": map[string]any{
			"name":              name,
			"namespace":         namespace,
			"uid":               "uid-" + name,
			"generation":        int64(3),
			"creationTimestamp": "2026-12-01T10:00:00Z",
			"labels":            labelValues,
		},
		"spec": map[string]any{
			"image":       "registry.example.com/private/" + name,
			"servicePort": "not-a-port",
		},
	}}
}

// An MCPServer that cannot be decoded must stay visible: dropping it hides a
// broken object from operators and lets the active-server quota under-count.
func TestListServersReportsUnconvertibleMCPServerAsInvalid(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	labels := map[string]string{"platform.mcpruntime.org/user-id": "user-1"}
	healthy := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{Name: "healthy", Namespace: "mcp-servers-org", Labels: labels},
	}
	replicas := int32(1)
	deployment := legacyStableDeployment()
	deployment.Name = "broken"
	deployment.Labels["platform.mcpruntime.org/user-id"] = "user-1"
	deployment.Spec.Replicas = &replicas
	mgr := New(&k8sclient.Clients{
		Dynamic:   fake.NewSimpleDynamicClient(scheme, healthy, unconvertibleMCPServer("broken", "mcp-servers-org", labels)),
		Clientset: kubernetesfake.NewSimpleClientset(deployment),
	})
	conversionErr := runtime.DefaultUnstructuredConverter.FromUnstructured(
		unconvertibleMCPServer("broken", "mcp-servers-org", labels).Object, &mcpv1alpha1.MCPServer{})
	if conversionErr == nil {
		t.Fatal("fixture must not convert to an MCPServer")
	}
	var logs bytes.Buffer
	previousOutput, previousFlags := log.Writer(), log.Flags()
	log.SetOutput(&logs)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(previousOutput)
		log.SetFlags(previousFlags)
	})

	for _, opts := range []ListServersOptions{{}, {LabelSelector: "platform.mcpruntime.org/user-id=user-1", SkipDeploymentStatus: true}} {
		logs.Reset()
		result, err := mgr.ListServersWithOptions(context.Background(), "mcp-servers-org", opts)
		if err != nil {
			t.Fatalf("ListServersWithOptions(%+v) returned error: %v", opts, err)
		}
		if len(result.Servers) != 2 {
			t.Fatalf("servers = %#v, want the healthy and the unconvertible server", result.Servers)
		}
		var broken *ServerInfo
		for i := range result.Servers {
			if result.Servers[i].Name == "broken" {
				broken = &result.Servers[i]
			} else if result.Servers[i].Status == ServerStatusInvalid {
				t.Fatalf("readable server reported as invalid: %#v", result.Servers[i])
			}
		}
		if broken == nil {
			t.Fatalf("unconvertible MCPServer was dropped from the list: %#v", result.Servers)
		}
		if ServerStatusInvalid != "Invalid" || broken.Status != ServerStatusInvalid {
			t.Fatalf("status = %q, want Invalid", broken.Status)
		}
		if !strings.Contains(broken.Message, "spec could not be read") {
			t.Fatalf("message = %q, want it to say the spec could not be read", broken.Message)
		}
		if strings.Contains(broken.Message, "not-a-port") {
			t.Fatalf("message leaked a spec value: %q", broken.Message)
		}
		if broken.Namespace != "mcp-servers-org" || broken.UID != "uid-broken" || broken.Generation != 3 ||
			broken.CreatedAt != "2026-12-01T10:00:00Z" || broken.Labels["platform.mcpruntime.org/user-id"] != "user-1" {
			t.Fatalf("metadata = %#v", *broken)
		}
		// Nothing from the unreadable spec may be reported, and the entry must
		// never look connectable or ready even when its old workload still runs.
		if broken.Image != "" || broken.Endpoint != "" || broken.GatewayEnabled || broken.ServicePort != 0 || broken.Egress != nil {
			t.Fatalf("spec-derived fields set on metadata-only entry: %#v", *broken)
		}
		if broken.RuntimeStatus.ConnectionState != "not_ready" || broken.RuntimeStatus.Transport != "unknown" {
			t.Fatalf("runtime status = %#v", broken.RuntimeStatus)
		}
		wantReady := "1/1"
		if opts.SkipDeploymentStatus {
			wantReady = "0/0"
		}
		if broken.Ready != wantReady {
			t.Fatalf("ready = %q, want %q", broken.Ready, wantReady)
		}
		if broken.Prompts == nil || broken.Resources == nil || broken.Tasks == nil {
			t.Fatalf("inventory slices must encode as empty arrays: %#v", *broken)
		}
		if got := strings.Count(logs.String(), "\n"); got != 1 {
			t.Fatalf("log lines = %d, want exactly one per unconvertible object: %q", got, logs.String())
		}
		for _, want := range []string{`namespace "mcp-servers-org"`, `name "broken"`, conversionErr.Error()} {
			if !strings.Contains(logs.String(), want) {
				t.Fatalf("log %q missing %q", logs.String(), want)
			}
		}
	}
}
