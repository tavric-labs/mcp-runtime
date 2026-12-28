package runtimeapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
	"mcp-runtime-api/internal/k8sstore"
	"mcp-runtime-api/internal/platformstack"
	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/pkg/k8sclient"
)

func TestRuntimeServerApplyPublicModeDefaultsOrgNamespace(t *testing.T) {
	t.Setenv("PLATFORM_MODE", "public")
	t.Setenv("PLATFORM_TEAM_TRAEFIK_WATCH", "disabled")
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
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "demo",
		"spec": {"image":"registry.example.com/org/demo"}
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "user-1",
		AllowedNamespaces: []string{
			"user-1",
		},
	}))
	recorder := httptest.NewRecorder()
	server.HandleRuntimeServers(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}

	var payload struct {
		Server serverInfo `json:"server"`
	}
	if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if payload.Server.Namespace != defaultOrgCatalogNamespace {
		t.Fatalf("namespace = %q, want %q", payload.Server.Namespace, defaultOrgCatalogNamespace)
	}
	if _, err := server.k8sClients.Clientset.CoreV1().Namespaces().Get(request.Context(), defaultOrgCatalogNamespace, metav1.GetOptions{}); err != nil {
		t.Fatalf("expected org catalog namespace to be created: %v", err)
	}
}

func TestRuntimeServerApplyOrgScopeResolvesCatalogNamespace(t *testing.T) {
	t.Setenv("PLATFORM_MODE", "public")
	t.Setenv("PLATFORM_TEAM_TRAEFIK_WATCH", "disabled")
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
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "demo",
		"scope": "org",
		"spec": {"image":"registry.example.com/org/demo"}
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "user-1",
		AllowedNamespaces: []string{
			"user-1",
		},
	}))
	recorder := httptest.NewRecorder()
	server.HandleRuntimeServers(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	current, err := server.controlPlane().GetServer(context.Background(), defaultOrgCatalogNamespace, "demo")
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	if current.Labels[platformScopeLabel] != "org" {
		t.Fatalf("scope label = %q, want org", current.Labels[platformScopeLabel])
	}
}

func TestRuntimeServerApplyDefaultsGatewayAndExplicitAnalyticsSecret(t *testing.T) {
	t.Setenv("PLATFORM_MODE", "public")
	t.Setenv("PLATFORM_TEAM_TRAEFIK_WATCH", "disabled")
	t.Setenv("MCP_ANALYTICS_INGEST_URL", "http://mcp-ingest.mcp-observability.svc.cluster.local:8081/events")
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic: dynamicfake.NewSimpleDynamicClient(scheme),
			Clientset: kubernetesfake.NewSimpleClientset(&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: defaultAnalyticsCredentialSourceSecretName, Namespace: platformstack.PlatformNamespace},
				Data: map[string][]byte{
					defaultAnalyticsCredentialSourceKey: []byte("ingest-key-1,ingest-key-2"),
				},
			}),
		},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "demo",
		"scope": "org",
		"spec": {
			"image":"registry.example.com/org/demo",
			"analytics":{"ingestURL":"http://custom-ingest.example/events"}
		}
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "mcp-team-acme",
	}))
	recorder := httptest.NewRecorder()

	server.HandleRuntimeServers(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	current, err := server.controlPlane().GetServer(context.Background(), defaultOrgCatalogNamespace, "demo")
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	if !mcpv1alpha1.GatewayIsEnabled(current.Spec.Gateway) {
		t.Fatalf("gateway = %#v, want enabled", current.Spec.Gateway)
	}
	if current.Spec.Analytics == nil || current.Spec.Analytics.APIKeySecretRef == nil {
		t.Fatalf("analytics = %#v, want api key secret ref", current.Spec.Analytics)
	}
	if got := current.Spec.Analytics.IngestURL; got != "http://custom-ingest.example/events" {
		t.Fatalf("analytics ingest URL = %q, want explicit URL", got)
	}
	if current.Spec.Analytics.APIKeySecretRef.Name != "demo-analytics-creds" || current.Spec.Analytics.APIKeySecretRef.Key != "api-key" {
		t.Fatalf("analytics secret ref = %#v", current.Spec.Analytics.APIKeySecretRef)
	}
	secret, err := server.k8sClients.Clientset.CoreV1().Secrets(defaultOrgCatalogNamespace).Get(context.Background(), "demo-analytics-creds", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("analytics secret missing: %v", err)
	}
	if got := string(secret.Data["api-key"]); got != "ingest-key-1" {
		t.Fatalf("analytics secret api-key = %q, want ingest-key-1", got)
	}
}

func TestRuntimeServerApplyEnablesAnalyticsByDefault(t *testing.T) {
	t.Setenv("PLATFORM_MODE", "public")
	t.Setenv("PLATFORM_TEAM_TRAEFIK_WATCH", "disabled")
	t.Setenv("MCP_ANALYTICS_INGEST_URL", "http://mcp-ingest.mcp-observability.svc.cluster.local:8081/events")
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic: dynamicfake.NewSimpleDynamicClient(scheme),
			Clientset: kubernetesfake.NewSimpleClientset(&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: defaultAnalyticsCredentialSourceSecretName, Namespace: platformstack.PlatformNamespace},
				Data: map[string][]byte{
					defaultAnalyticsCredentialSourceKey: []byte("ingest-key-1"),
				},
			}),
		},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "demo",
		"scope": "org",
		"spec": {"image":"registry.example.com/org/demo"}
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "mcp-team-acme",
	}))
	recorder := httptest.NewRecorder()

	server.HandleRuntimeServers(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	current, err := server.controlPlane().GetServer(context.Background(), defaultOrgCatalogNamespace, "demo")
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	if !mcpv1alpha1.GatewayIsEnabled(current.Spec.Gateway) {
		t.Fatalf("gateway = %#v, want enabled", current.Spec.Gateway)
	}
	if current.Spec.Analytics == nil || current.Spec.Analytics.APIKeySecretRef == nil {
		t.Fatalf("analytics = %#v, want default api key secret ref", current.Spec.Analytics)
	}
	if got := current.Spec.Analytics.IngestURL; got != "http://mcp-ingest.mcp-observability.svc.cluster.local:8081/events" {
		t.Fatalf("analytics ingest URL = %q, want configured default", got)
	}
	if _, err := server.k8sClients.Clientset.CoreV1().Secrets(defaultOrgCatalogNamespace).Get(context.Background(), "demo-analytics-creds", metav1.GetOptions{}); err != nil {
		t.Fatalf("analytics secret lookup err = %v, want created", err)
	}
}

func TestRuntimeServerApplyDefaultsAnalyticsSecretNameFitsDNSLabelLimit(t *testing.T) {
	t.Setenv("PLATFORM_MODE", "public")
	t.Setenv("PLATFORM_TEAM_TRAEFIK_WATCH", "disabled")
	t.Setenv("MCP_ANALYTICS_INGEST_URL", "http://mcp-ingest.mcp-observability.svc.cluster.local:8081/events")
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic: dynamicfake.NewSimpleDynamicClient(scheme),
			Clientset: kubernetesfake.NewSimpleClientset(&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: defaultAnalyticsCredentialSourceSecretName, Namespace: platformstack.PlatformNamespace},
				Data: map[string][]byte{
					defaultAnalyticsCredentialSourceKey: []byte("ingest-key-1"),
				},
			}),
		},
	}
	longName := strings.Repeat("demo", 16)
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "`+longName+`",
		"scope": "org",
		"spec": {
			"image":"registry.example.com/org/demo",
			"analytics":{"ingestURL":"http://mcp-ingest.mcp-observability.svc.cluster.local:8081/events"}
		}
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "mcp-team-acme",
	}))
	recorder := httptest.NewRecorder()

	server.HandleRuntimeServers(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	current, err := server.controlPlane().GetServer(context.Background(), defaultOrgCatalogNamespace, longName)
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	if current.Spec.Analytics == nil || current.Spec.Analytics.APIKeySecretRef == nil {
		t.Fatalf("analytics = %#v, want api key secret ref", current.Spec.Analytics)
	}
	got := current.Spec.Analytics.APIKeySecretRef.Name
	if len(got) > 63 {
		t.Fatalf("analytics secret name len = %d, want <= 63 (%q)", len(got), got)
	}
}

func TestRuntimeServerApplyAllowsMissingDefaultAnalyticsSecret(t *testing.T) {
	t.Setenv("PLATFORM_MODE", "public")
	t.Setenv("PLATFORM_TEAM_TRAEFIK_WATCH", "disabled")
	t.Setenv("MCP_ANALYTICS_INGEST_URL", "")
	t.Setenv("MCP_SENTINEL_INGEST_URL", "http://mcp-ingest.mcp-observability.svc.cluster.local:8081/events")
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
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "demo",
		"scope": "org",
		"spec": {"image":"registry.example.com/org/demo"}
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "mcp-team-acme",
	}))
	recorder := httptest.NewRecorder()

	server.HandleRuntimeServers(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	current, err := server.controlPlane().GetServer(context.Background(), defaultOrgCatalogNamespace, "demo")
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	if !mcpv1alpha1.GatewayIsEnabled(current.Spec.Gateway) {
		t.Fatalf("gateway = %#v, want enabled", current.Spec.Gateway)
	}
	if current.Spec.Analytics != nil && current.Spec.Analytics.APIKeySecretRef != nil {
		t.Fatalf("analytics api key ref = %#v, want nil when source secret is missing", current.Spec.Analytics.APIKeySecretRef)
	}
	if current.Spec.Analytics == nil || current.Spec.Analytics.IngestURL != "http://mcp-ingest.mcp-observability.svc.cluster.local:8081/events" {
		t.Fatalf("analytics = %#v, want legacy ingest URL", current.Spec.Analytics)
	}
}

func TestApplyPublishedServerDefaultsSkipsAnalyticsSecretWhenRBACRestricted(t *testing.T) {
	t.Setenv("MCP_ANALYTICS_INGEST_URL", "http://mcp-ingest.mcp-observability.svc.cluster.local:8081/events")
	client := kubernetesfake.NewSimpleClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: defaultAnalyticsCredentialSourceSecretName, Namespace: platformstack.PlatformNamespace},
		Data: map[string][]byte{
			defaultAnalyticsCredentialSourceKey: []byte("ingest-key-1"),
		},
	})
	client.Fake.PrependReactor("create", "secrets", func(action ktesting.Action) (bool, runtime.Object, error) {
		create := action.(ktesting.CreateAction)
		if create.GetNamespace() == defaultOrgCatalogNamespace {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "demo-analytics-creds", errors.New("blocked"))
		}
		return false, nil, nil
	})
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{Clientset: client},
	}
	spec := &mcpv1alpha1.MCPServerSpec{
		Gateway:   &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(true)},
		Analytics: &mcpv1alpha1.AnalyticsConfig{IngestURL: "http://mcp-ingest.mcp-observability.svc.cluster.local:8081/events"},
	}

	if err := server.applyPublishedServerDefaults(context.Background(), defaultOrgCatalogNamespace, "demo", spec); err != nil {
		t.Fatalf("applyPublishedServerDefaults() error = %v", err)
	}
	if spec.Analytics != nil && spec.Analytics.APIKeySecretRef != nil {
		t.Fatalf("analytics api key ref = %#v, want nil when namespace secret writes are forbidden", spec.Analytics.APIKeySecretRef)
	}
}

func TestRuntimeServerApplyPreservesExplicitGatewaySettings(t *testing.T) {
	t.Setenv("PLATFORM_MODE", "public")
	t.Setenv("PLATFORM_TEAM_TRAEFIK_WATCH", "disabled")
	t.Setenv("MCP_ANALYTICS_INGEST_URL", "http://mcp-ingest.mcp-observability.svc.cluster.local:8081/events")
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic: dynamicfake.NewSimpleDynamicClient(scheme),
			Clientset: kubernetesfake.NewSimpleClientset(&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: defaultAnalyticsCredentialSourceSecretName, Namespace: platformstack.PlatformNamespace},
				Data: map[string][]byte{
					defaultAnalyticsCredentialSourceKey: []byte("ingest-key-1"),
				},
			}),
		},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "demo",
		"scope": "org",
		"spec": {
			"image":"registry.example.com/org/demo",
			"gateway":{"enabled":false}
		}
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "mcp-team-acme",
	}))
	recorder := httptest.NewRecorder()

	server.HandleRuntimeServers(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	current, err := server.controlPlane().GetServer(context.Background(), defaultOrgCatalogNamespace, "demo")
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	if mcpv1alpha1.GatewayIsEnabled(current.Spec.Gateway) {
		t.Fatalf("gateway = %#v, want explicitly disabled", current.Spec.Gateway)
	}
	if current.Spec.Analytics != nil && current.Spec.Analytics.APIKeySecretRef != nil {
		t.Fatalf("analytics api key ref = %#v, want nil when gateway disabled", current.Spec.Analytics.APIKeySecretRef)
	}
}

func TestRuntimeServerApplyPreservesExplicitAnalyticsDisable(t *testing.T) {
	t.Setenv("PLATFORM_MODE", "public")
	t.Setenv("PLATFORM_TEAM_TRAEFIK_WATCH", "disabled")
	t.Setenv("MCP_ANALYTICS_INGEST_URL", "http://mcp-ingest.mcp-observability.svc.cluster.local:8081/events")
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic: dynamicfake.NewSimpleDynamicClient(scheme),
			Clientset: kubernetesfake.NewSimpleClientset(&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: defaultAnalyticsCredentialSourceSecretName, Namespace: platformstack.PlatformNamespace},
				Data: map[string][]byte{
					defaultAnalyticsCredentialSourceKey: []byte("ingest-key-1"),
				},
			}),
		},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "demo",
		"scope": "org",
		"spec": {
			"image":"registry.example.com/org/demo",
			"analytics":{"disabled":true}
		}
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "mcp-team-acme",
	}))
	recorder := httptest.NewRecorder()

	server.HandleRuntimeServers(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	current, err := server.controlPlane().GetServer(context.Background(), defaultOrgCatalogNamespace, "demo")
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	if !mcpv1alpha1.GatewayIsEnabled(current.Spec.Gateway) {
		t.Fatalf("gateway = %#v, want enabled", current.Spec.Gateway)
	}
	if current.Spec.Analytics == nil || !current.Spec.Analytics.Disabled {
		t.Fatalf("analytics = %#v, want disabled", current.Spec.Analytics)
	}
	if current.Spec.Analytics.APIKeySecretRef != nil {
		t.Fatalf("analytics api key ref = %#v, want nil when analytics disabled", current.Spec.Analytics.APIKeySecretRef)
	}
}

func TestRuntimeServerApplyOrgScopeExpandsShortImage(t *testing.T) {
	t.Setenv("PLATFORM_MODE", "public")
	t.Setenv("PLATFORM_TEAM_TRAEFIK_WATCH", "disabled")
	t.Setenv("MCP_REGISTRY_ENDPOINT", "10.96.223.152:5000")
	t.Setenv("MCP_REGISTRY_INGRESS_HOST", "registry.mcpruntime.org")
	t.Setenv("UI_API_KEY", "test-registry-pull-key")
	t.Setenv("MCP_MCP_INGRESS_HOST", "mcp.mcpruntime.org")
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
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "go-example",
		"scope": "org",
		"spec": {"image":"go-example"}
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "mcp-team-acme",
	}))
	recorder := httptest.NewRecorder()

	server.HandleRuntimeServers(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	current, err := server.controlPlane().GetServer(context.Background(), defaultOrgCatalogNamespace, "go-example")
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	if got, want := current.Spec.Image, "10.96.223.152:5000/org/go-example"; got != want {
		t.Fatalf("image = %q, want %q", got, want)
	}
	if got := envValue(current.Spec.EnvVars, "MCP_PATH"); got != "" {
		t.Fatalf("MCP_PATH = %q, want it omitted for operator derivation", got)
	}
	if got := current.Spec.IngressHost; got != "mcp.mcpruntime.org" {
		t.Fatalf("ingressHost = %q, want mcp.mcpruntime.org", got)
	}
}

func TestRuntimeServerApplyTenantScopeExpandsShortImageToTeamSlug(t *testing.T) {
	t.Setenv("PLATFORM_MODE", "org")
	t.Setenv("PLATFORM_TEAM_TRAEFIK_WATCH", "disabled")
	t.Setenv("MCP_REGISTRY_ENDPOINT", "10.96.223.152:5000")
	t.Setenv("MCP_REGISTRY_INGRESS_HOST", "registry.mcpruntime.org")
	t.Setenv("UI_API_KEY", "test-registry-pull-key")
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
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "go-example",
		"scope": "tenant",
		"spec": {"image":"go-example"}
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:    roleUser,
		Subject: "user-1",
		Teams: []principalTeam{
			{ID: "team-acme", Slug: "acme", Name: "Acme", Namespace: "mcp-team-acme", Role: "owner"},
		},
	}))
	recorder := httptest.NewRecorder()

	server.HandleRuntimeServers(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	current, err := server.controlPlane().GetServer(context.Background(), "mcp-team-acme", "go-example")
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	if got, want := current.Spec.Image, "10.96.223.152:5000/acme/go-example"; got != want {
		t.Fatalf("image = %q, want %q", got, want)
	}
	if got := current.Spec.TeamID; got != "team-acme" {
		t.Fatalf("teamID = %q, want team-acme", got)
	}
	if got := envValue(current.Spec.EnvVars, "MCP_PATH"); got != "" {
		t.Fatalf("MCP_PATH = %q, want it omitted for operator derivation", got)
	}
}

func TestRuntimeServerApplyTenantScopeUsesTeamNamespaceInOrgMode(t *testing.T) {
	t.Setenv("PLATFORM_MODE", "org")
	t.Setenv("PLATFORM_TEAM_TRAEFIK_WATCH", "disabled")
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
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "demo",
		"scope": "tenant",
		"spec": {"image":"registry.example.com/acme/demo"}
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-id",
		Namespace: "mcp-team-acme",
		AllowedNamespaces: []string{
			"mcp-team-acme",
		},
		Teams: []principalTeam{
			{ID: "team-acme-id", Slug: "acme", Name: "Acme", Namespace: "mcp-team-acme"},
		},
	}))
	recorder := httptest.NewRecorder()
	server.HandleRuntimeServers(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	current, err := server.controlPlane().GetServer(context.Background(), "mcp-team-acme", "demo")
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	if current.Labels[platformScopeLabel] != "tenant" {
		t.Fatalf("scope label = %q, want tenant", current.Labels[platformScopeLabel])
	}
	if current.Spec.TeamID != "team-acme-id" {
		t.Fatalf("teamID = %q, want team-acme-id", current.Spec.TeamID)
	}
	ns, err := server.k8sClients.Clientset.CoreV1().Namespaces().Get(context.Background(), "mcp-team-acme", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("expected team namespace to be created: %v", err)
	}
	if ns.Labels[platformManagedLabel] != "true" || ns.Labels[platformTeamSlugLabel] != "acme" {
		t.Fatalf("team namespace labels = %#v", ns.Labels)
	}
}

func TestRuntimeServerApplyTenantScopeRejectsUserNamespace(t *testing.T) {
	t.Setenv("PLATFORM_MODE", "org")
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
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "demo",
		"scope": "tenant",
		"spec": {"image":"registry.example.com/user-1/demo"}
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-id",
		Namespace: "user-1",
		AllowedNamespaces: []string{
			"user-1",
		},
	}))
	recorder := httptest.NewRecorder()
	server.HandleRuntimeServers(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d body = %s, want 403", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "tenant scope requires team membership") {
		t.Fatalf("body = %s, want team membership error", recorder.Body.String())
	}
}

func TestRuntimeServerApplyDefaultsTeamIDFromPrincipalNamespace(t *testing.T) {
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
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "demo",
		"namespace": "mcp-team-acme",
		"spec": {"image":"registry.example.com/acme/demo"}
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
	recorder := httptest.NewRecorder()
	server.HandleRuntimeServers(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Server serverInfo `json:"server"`
	}
	if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if payload.Server.TeamID != "team-acme-id" {
		t.Fatalf("teamID = %q, want team-acme-id", payload.Server.TeamID)
	}
}

func TestRuntimeServerApplyRejectsMismatchedTeamID(t *testing.T) {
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
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "demo",
		"namespace": "mcp-team-acme",
		"spec": {"teamID":"team-other","image":"registry.example.com/acme/demo"}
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
	recorder := httptest.NewRecorder()
	server.HandleRuntimeServers(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestRuntimeServerApplyAdminPreservesExistingOwnerLabels(t *testing.T) {
	t.Setenv(envPushCooldown, "0s")
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	existing := ownedTestMCPServer("demo", "user-1", "user-1")
	existing.Labels[createdByLabel] = "user-1"
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic:   dynamicfake.NewSimpleDynamicClient(scheme, existing),
			Clientset: kubernetesfake.NewSimpleClientset(),
		},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "demo",
		"namespace": "user-1",
		"update": true,
		"spec": {"image":"registry.example.com/user-1/demo"}
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:    roleAdmin,
		Subject: "admin-1",
	}))
	recorder := httptest.NewRecorder()

	server.HandleRuntimeServers(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	current, err := server.controlPlane().GetServer(context.Background(), "user-1", "demo")
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	if current.Labels[platformUserIDLabel] != "user-1" {
		t.Fatalf("owner label = %q, want user-1", current.Labels[platformUserIDLabel])
	}
	if current.Labels[createdByLabel] != "user-1" {
		t.Fatalf("created-by label = %q, want user-1", current.Labels[createdByLabel])
	}
}

func TestRuntimeServerApplyRejectsExistingOwnedServerWithoutUpdate(t *testing.T) {
	t.Setenv(envActiveServerLimit, "0")
	t.Setenv(envPushCooldown, "0s")
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic:   dynamicfake.NewSimpleDynamicClient(scheme, ownedTestMCPServer("demo", "user-1", "user-1")),
			Clientset: kubernetesfake.NewSimpleClientset(),
		},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "demo",
		"namespace": "user-1",
		"spec": {"image":"registry.example.com/user-1/demo"}
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "user-1",
		AllowedNamespaces: []string{
			"user-1",
		},
	}))
	recorder := httptest.NewRecorder()

	server.HandleRuntimeServers(recorder, request)

	if recorder.Code != http.StatusConflict {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "use --update") {
		t.Fatalf("body = %q, want --update guidance", recorder.Body.String())
	}
}

// A publisher used to adopt an unlabeled shared-catalog server by redeploying
// it (#185). Publish permission is not ownership (#1110): only a platform
// administrator or a namespace owner may write a server with no recorded owner.
func TestRuntimeServerApplyRejectsPublisherAdoptingUnlabeledOrgCatalogServer(t *testing.T) {
	t.Setenv("PLATFORM_MODE", "public")
	t.Setenv("PLATFORM_TEAM_TRAEFIK_WATCH", "disabled")
	t.Setenv(envActiveServerLimit, "0")
	t.Setenv(envPushCooldown, "0s")
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	existing := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: defaultOrgCatalogNamespace,
		},
		Spec: mcpv1alpha1.MCPServerSpec{
			Image: "registry.example.com/" + defaultOrgCatalogNamespace + "/demo",
		},
	}
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic:   dynamicfake.NewSimpleDynamicClient(scheme, existing),
			Clientset: kubernetesfake.NewSimpleClientset(),
		},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "demo",
		"namespace": "mcp-servers-org",
		"update": true,
		"spec": {"image":"registry.example.com/mcp-servers-org/demo"}
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "user-1",
		AllowedNamespaces: []string{
			"user-1",
		},
	}))
	recorder := httptest.NewRecorder()

	server.HandleRuntimeServers(recorder, request)

	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d body = %s, want 403", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "server already exists and is not owned by this user") {
		t.Fatalf("body = %q, want the not-owned refusal", recorder.Body.String())
	}
	current, err := server.controlPlane().GetServer(context.Background(), defaultOrgCatalogNamespace, "demo")
	if err != nil {
		t.Fatalf("GetServer: %v", err)
	}
	if owner := current.Labels[platformUserIDLabel]; owner != "" {
		t.Fatalf("owner label = %q, want the server left ownerless", owner)
	}
}

// The active-server quota must fail closed when MCPServers cannot be read: a
// throttled list is not evidence that the user has no servers.
func TestEvaluateServerPublishPolicyFailsClosedWhenMCPServerListIsThrottled(t *testing.T) {
	t.Setenv(envActiveServerLimit, "2")
	t.Setenv(envPushCooldown, "0s")
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	dynamicClient := dynamicfake.NewSimpleDynamicClient(scheme,
		ownedTestMCPServer("one", "user-1", "user-1"),
		ownedTestMCPServer("two", "user-1", "user-1"),
	)
	dynamicClient.Fake.PrependReactor("list", "mcpservers", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewTooManyRequests("apiserver is throttling", 1)
	})
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{Dynamic: dynamicClient, Clientset: kubernetesfake.NewSimpleClientset()},
	}
	p := principal{Role: roleUser, Subject: "user-1", Namespace: "user-1", AllowedNamespaces: []string{"user-1"}}

	rejection, err := server.Deployments().evaluateServerPublishPolicy(context.Background(), p, "user-1", "three", nil, time.Now())
	if err == nil {
		t.Fatalf("a throttled MCPServer list must fail the quota check, got rejection=%+v err=nil (publish allowed)", rejection)
	}
	if !apierrors.IsTooManyRequests(err) {
		t.Fatalf("err = %v, want the MCPServer list error", err)
	}
	if status := server.Deployments().publishPolicyStatusForPrincipal(context.Background(), p); status.CanPublish {
		t.Fatalf("publish status must not report can-publish when the count is unknown: %+v", status)
	}
}

// unconvertibleTestMCPServer is an owned MCPServer whose spec cannot be decoded
// into the typed API struct.
func unconvertibleTestMCPServer(name, namespace, userID string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": mcpv1alpha1.GroupVersion.String(),
		"kind":       "MCPServer",
		"metadata": map[string]any{
			"name":      name,
			"namespace": namespace,
			"uid":       namespace + "-" + name + "-uid",
			"labels":    map[string]any{platformUserIDLabel: userID},
		},
		"spec": map[string]any{"servicePort": "not-a-port"},
	}}
}

// An MCPServer whose spec cannot be read still occupies a quota slot: it must
// count exactly like a readable server owned by the same user.
func TestPublishQuotaCountsUnconvertibleMCPServer(t *testing.T) {
	t.Setenv(envActiveServerLimit, "2")
	t.Setenv(envPushCooldown, "0s")
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	for _, tc := range []struct {
		name      string
		namespace string
		principal principal
	}{
		{
			name:      "owned namespace",
			namespace: "user-1",
			principal: principal{Role: roleUser, Subject: "user-1", Namespace: "user-1", AllowedNamespaces: []string{"user-1"}},
		},
		{
			// Outside the caller's own namespace the count uses the owner label
			// selector, so ownership has to come from object metadata.
			name:      "shared catalog namespace",
			namespace: defaultOrgCatalogNamespace,
			principal: principal{Role: roleUser, Subject: "user-1"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := &RuntimeServer{
				k8sClients: &k8sclient.Clients{
					Dynamic: dynamicfake.NewSimpleDynamicClient(scheme,
						ownedTestMCPServer("one", tc.namespace, "user-1"),
						unconvertibleTestMCPServer("broken", tc.namespace, "user-1"),
						unconvertibleTestMCPServer("other-broken", tc.namespace, "user-2"),
					),
					Clientset: kubernetesfake.NewSimpleClientset(),
				},
			}
			count, err := server.Deployments().countPrincipalActiveServers(context.Background(), tc.principal)
			if err != nil {
				t.Fatalf("countPrincipalActiveServers: %v", err)
			}
			if count != 2 {
				t.Fatalf("active server count = %d, want 2 (one readable, one unconvertible)", count)
			}
			rejection, err := server.Deployments().evaluateServerPublishPolicy(context.Background(), tc.principal, tc.namespace, "three", nil, time.Now())
			if err != nil {
				t.Fatalf("evaluateServerPublishPolicy: %v", err)
			}
			if rejection == nil || rejection.code != "active_server_limit_reached" || rejection.count != 2 {
				t.Fatalf("rejection = %+v, want active_server_limit_reached with count 2", rejection)
			}
			status := server.Deployments().publishPolicyStatusForPrincipal(context.Background(), tc.principal)
			if status.CanPublish || status.ActiveServerCount != 2 {
				t.Fatalf("publish status = %+v, want count 2 and can-publish false", status)
			}
		})
	}
}

func TestRuntimeServerApplyRejectsActiveServerLimit(t *testing.T) {
	t.Setenv(envActiveServerLimit, "2")
	t.Setenv(envPushCooldown, "0s")
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic: dynamicfake.NewSimpleDynamicClient(scheme,
				ownedTestMCPServer("one", "user-1", "user-1"),
				ownedTestMCPServer("two", "user-1", "user-1"),
			),
			Clientset: kubernetesfake.NewSimpleClientset(),
		},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "three",
		"namespace": "user-1",
		"spec": {"image":"registry.example.com/user-1/three"}
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "user-1",
		AllowedNamespaces: []string{
			"user-1",
		},
	}))
	recorder := httptest.NewRecorder()

	server.HandleRuntimeServers(recorder, request)

	if recorder.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "retire an existing server") {
		t.Fatalf("body = %q, want retire guidance", recorder.Body.String())
	}
}

func TestRuntimeServerApplyAllowsDisabledActiveServerLimit(t *testing.T) {
	t.Setenv(envActiveServerLimit, "0")
	t.Setenv(envPushCooldown, "0s")
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic: dynamicfake.NewSimpleDynamicClient(scheme,
				ownedTestMCPServer("one", "user-1", "user-1"),
				ownedTestMCPServer("two", "user-1", "user-1"),
			),
			Clientset: kubernetesfake.NewSimpleClientset(),
		},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "three",
		"namespace": "user-1",
		"spec": {"image":"registry.example.com/user-1/three"}
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "user-1",
		AllowedNamespaces: []string{
			"user-1",
		},
	}))
	recorder := httptest.NewRecorder()

	server.HandleRuntimeServers(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestRuntimeServerApplyRejectsPushInsideCooldown(t *testing.T) {
	t.Setenv(envActiveServerLimit, "0")
	t.Setenv(envPushCooldown, "1h")
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	existing := ownedTestMCPServer("demo", "user-1", "user-1")
	existing.SetAnnotations(map[string]string{
		platformLastPushAtAnnotation: time.Now().UTC().Format(time.RFC3339),
	})
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic:   dynamicfake.NewSimpleDynamicClient(scheme, existing),
			Clientset: kubernetesfake.NewSimpleClientset(),
		},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/runtime/servers", bytes.NewReader([]byte(`{
		"name": "demo",
		"namespace": "user-1",
		"update": true,
		"spec": {"image":"registry.example.com/user-1/demo"}
	}`)))
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "user-1",
		AllowedNamespaces: []string{
			"user-1",
		},
	}))
	recorder := httptest.NewRecorder()

	server.HandleRuntimeServers(recorder, request)

	if recorder.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "next allowed push at") {
		t.Fatalf("body = %q, want next allowed time", recorder.Body.String())
	}
	if recorder.Header().Get("retry-after") == "" {
		t.Fatal("retry-after header missing")
	}
}

func TestRuntimeServerRetireDeletesOwnedServer(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic:   dynamicfake.NewSimpleDynamicClient(scheme, ownedTestMCPServer("demo", "user-1", "user-1")),
			Clientset: kubernetesfake.NewSimpleClientset(),
		},
	}
	server.accessMgr = k8sstore.NewManager(server.k8sClients.Dynamic, server.k8sClients.Clientset).WithSessionBackend(newMemorySessionBackend())
	request := httptest.NewRequest(http.MethodDelete, "/api/runtime/servers/user-1/demo", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "user-1",
		AllowedNamespaces: []string{
			"user-1",
		},
	}))
	recorder := httptest.NewRecorder()

	server.HandleRuntimeServerItem(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if _, err := server.controlPlane().GetServer(context.Background(), "user-1", "demo"); err == nil {
		t.Fatal("server still exists after retire")
	}
}

func envValue(envVars []mcpv1alpha1.EnvVar, name string) string {
	for _, envVar := range envVars {
		if envVar.Name == name {
			return envVar.Value
		}
	}
	return ""
}

// A metadata-only entry must reach API clients as an attention state: listed
// with the Invalid status, never probed for live inventory and reported among
// the administrator overview failures.
func TestRuntimeServerListAndOverviewReportUnconvertibleMCPServer(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	prober := &countingLiveInventoryProber{}
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic:   dynamicfake.NewSimpleDynamicClient(scheme, unconvertibleTestMCPServer("broken", "user-1", "user-1")),
			Clientset: kubernetesfake.NewSimpleClientset(),
		},
		liveInventoryProbe: prober,
	}
	admin := principal{Role: roleAdmin, Subject: "admin"}

	request := httptest.NewRequest(http.MethodGet, "/api/runtime/servers", nil)
	request = request.WithContext(withPrincipal(request.Context(), admin))
	recorder := httptest.NewRecorder()
	server.HandleRuntimeServers(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("list status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	var listed struct {
		Servers []struct {
			Name               string                      `json:"name"`
			Status             string                      `json:"status"`
			Message            string                      `json:"message"`
			Ready              string                      `json:"ready"`
			Prompts            []mcpv1alpha1.InventoryItem `json:"prompts"`
			AccessJSON         map[string]any              `json:"access_json"`
			LiveInventory      *liveInventory              `json:"live_inventory"`
			LiveInventoryError string                      `json:"live_inventory_error"`
		} `json:"servers"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode list: %v body = %s", err, recorder.Body.String())
	}
	if len(listed.Servers) != 1 {
		t.Fatalf("servers = %+v, want the unconvertible server listed", listed.Servers)
	}
	got := listed.Servers[0]
	if got.Name != "broken" || got.Status != "Invalid" || got.Ready != "0/0" || !strings.Contains(got.Message, "spec could not be read") {
		t.Fatalf("server = %+v", got)
	}
	if got.Prompts == nil || got.AccessJSON != nil || got.LiveInventory != nil {
		t.Fatalf("metadata-only server must have empty inventory and no connect snippet: %+v", got)
	}
	if got.LiveInventoryError != liveInventoryInvalidServerReason {
		t.Fatalf("live inventory error = %q, want %q", got.LiveInventoryError, liveInventoryInvalidServerReason)
	}
	if calls := prober.calls.Load(); calls != 0 {
		t.Fatalf("live inventory probes = %d, want none for an unreadable spec", calls)
	}

	request = httptest.NewRequest(http.MethodGet, "/admin/overview/servers", nil)
	request = request.WithContext(withPrincipal(request.Context(), admin))
	recorder = httptest.NewRecorder()
	server.HandleOverviewServers(recorder, request)
	var overview struct {
		Servers  int               `json:"servers"`
		Failures []workspaceServer `json:"failures"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &overview); err != nil {
		t.Fatalf("decode overview: %v body = %s", err, recorder.Body.String())
	}
	if overview.Servers != 1 || len(overview.Failures) != 1 || overview.Failures[0].Name != "broken" || overview.Failures[0].Status != "Invalid" {
		t.Fatalf("overview = %+v, want the invalid server counted and reported as a failure", overview)
	}
}
