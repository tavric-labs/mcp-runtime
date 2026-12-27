package runtimeapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"
	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	chpkg "mcp-runtime/pkg/clickhouse"
	"mcp-runtime/pkg/k8sclient"
)

func TestRuntimeServersObservabilityLinksOnlyForObservableServers(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	private := ownedTestMCPServer("private-demo", "user-1", "user-1")
	shared := &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "shared-demo",
			Namespace: defaultOrgCatalogNamespace,
		},
		Spec: mcpv1alpha1.MCPServerSpec{Image: "registry.example.com/shared-demo"},
	}
	server := &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic:   dynamicfake.NewSimpleDynamicClient(scheme, private, shared),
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
		},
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
	if len(payload.Servers) != 2 {
		t.Fatalf("servers = %#v, want private and shared", payload.Servers)
	}
	for _, got := range payload.Servers {
		switch got.Name {
		case "private-demo":
			if got.Observability == nil || len(got.Observability.Prometheus.Queries) == 0 {
				t.Fatalf("private server observability missing: %#v", got.Observability)
			}
		case "shared-demo":
			if got.Observability != nil {
				t.Fatalf("shared server should not expose user observability links: %#v", got.Observability)
			}
		}
	}
}

func TestRuntimeObservabilityLinksAllowOwnedNamespace(t *testing.T) {
	tests := []struct {
		name       string
		source     string
		wantPrefix string
	}{
		// The UI session proxy marks its requests; browser links go back
		// through it so the session cookie authenticates them.
		{name: "ui session proxy", source: "ui", wantPrefix: "https://platform.example.test/api/ui/v1/runtime/observability/"},
		// Direct callers get runtime-api paths they can call with their own
		// API key or bearer token.
		{name: "direct api", source: "", wantPrefix: "https://platform.example.test/api/v1/runtime/observability/"},
		{name: "cli", source: "cli", wantPrefix: "https://platform.example.test/api/v1/runtime/observability/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newRuntimeServerWithMCPServers(t, ownedTestMCPServer("demo", "user-1", "user-1"))
			request := httptest.NewRequest(http.MethodGet, "/api/v1/runtime/observability/links?namespace=user-1&server=demo", nil)
			request.Header.Set("X-Forwarded-Host", "platform.example.test")
			request.Header.Set("X-Forwarded-Proto", "https")
			if tt.source != "" {
				request.Header.Set("x-mcp-source", tt.source)
			}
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

			server.HandleRuntimeObservabilityLinks(recorder, request)

			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
			}
			var payload observabilityLinksResponse
			if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if payload.Namespace != "user-1" || payload.Server != "demo" {
				t.Fatalf("target = %s/%s, want user-1/demo", payload.Namespace, payload.Server)
			}
			if len(payload.Prometheus.Queries) == 0 {
				t.Fatalf("prometheus queries missing: %#v", payload.Prometheus)
			}
			if got := payload.Prometheus.Queries[0].URL; !strings.HasPrefix(got, tt.wantPrefix+"prometheus/query?") {
				t.Fatalf("prometheus URL = %q, want prefix %q", got, tt.wantPrefix+"prometheus/query?")
			}
			if payload.Grafana.Available || !payload.Grafana.DirectAdminOnly {
				t.Fatalf("bundled Grafana must remain admin-only: %#v", payload.Grafana)
			}
			if got := payload.Prometheus.Queries[0].GrafanaURL; got != "" {
				t.Fatalf("non-admin Grafana panel URL = %q, want none", got)
			}
		})
	}
}

func TestRuntimeObservabilityLinksUseScopedGrafanaForTeamMembers(t *testing.T) {
	t.Setenv(envGrafanaServerDashboardURL, "/grafana/d/server/mcp-server?var-namespace={namespace}&var-server={server}")
	// Hardened setup routes Grafana through the authenticated fixed-query proxy.
	t.Setenv("GRAFANA_SCOPED_USER_ACCESS", "true")
	server := newRuntimeServerWithMCPServers(t, &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "team-demo",
			Namespace: "mcp-team-acme",
			UID:       types.UID("team-demo-uid"),
		},
		Spec: mcpv1alpha1.MCPServerSpec{
			Image:   "registry.example.com/acme/team-demo",
			TeamID:  "team-acme-id",
			Gateway: &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(true)},
		},
	})
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/observability/links?namespace=mcp-team-acme&server=team-demo", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "user-1",
		Namespace: "user-1",
		AllowedNamespaces: []string{
			"user-1",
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

	server.HandleRuntimeObservabilityLinks(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var payload observabilityLinksResponse
	if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !payload.Grafana.Available || payload.Grafana.DirectAdminOnly || !strings.Contains(payload.Grafana.URL, "var-server_uid=team-demo-uid") {
		t.Fatalf("tenant Grafana must use the current immutable server scope: %#v", payload.Grafana)
	}
	for _, query := range payload.Prometheus.Queries {
		if !strings.Contains(query.GrafanaURL, "var-server_uid=team-demo-uid") {
			t.Fatalf("tenant query %q omitted current immutable identity: %q", query.ID, query.GrafanaURL)
		}
	}
}

func TestRuntimeObservabilityRejectsCrossTenantServer(t *testing.T) {
	server := newRuntimeServerWithMCPServers(t, ownedTestMCPServer("demo", "tenant-b", "tenant-b-user"))
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/observability/links?namespace=tenant-b&server=demo", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:      roleUser,
		Subject:   "tenant-a-user",
		Namespace: "tenant-a",
		AllowedNamespaces: []string{
			"tenant-a",
			defaultOrgCatalogNamespace,
		},
	}))
	recorder := httptest.NewRecorder()

	server.HandleRuntimeObservabilityLinks(recorder, request)

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d; body = %s", recorder.Code, http.StatusNotFound, recorder.Body.String())
	}
}

func TestRuntimeObservabilityRejectsUnownedSharedCatalogServer(t *testing.T) {
	server := newRuntimeServerWithMCPServers(t, &mcpv1alpha1.MCPServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "shared-demo",
			Namespace: defaultOrgCatalogNamespace,
		},
		Spec: mcpv1alpha1.MCPServerSpec{Image: "registry.example.com/shared-demo"},
	})
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/observability/links?namespace=mcp-servers-org&server=shared-demo", nil)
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

	server.HandleRuntimeObservabilityLinks(recorder, request)

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d; body = %s", recorder.Code, http.StatusNotFound, recorder.Body.String())
	}
}

func TestRuntimeObservabilityPrometheusProxyScopesQuery(t *testing.T) {
	var gotPath, gotQuery string
	prometheus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.Query().Get("query")
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
	}))
	defer prometheus.Close()
	t.Setenv(envMCPPrometheusAPIURL, prometheus.URL+"/prometheus")

	server := newRuntimeServerWithMCPServers(t, ownedTestMCPServer("demo", "user-1", "user-1"))
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/observability/prometheus/query?namespace=user-1&server=demo&query_id=request_rate", nil)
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

	server.HandleRuntimeObservabilityPrometheusQuery(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if gotPath != "/prometheus/api/v1/query" {
		t.Fatalf("prometheus path = %q, want /prometheus/api/v1/query", gotPath)
	}
	wantQuery := `sum(rate(mcp_gateway_requests_total{namespace="user-1",server="demo",server_uid="user-1-demo-uid",rpc_method="tools/call"}[1h]))`
	if gotQuery != wantQuery {
		t.Fatalf("prometheus query = %q, want %q", gotQuery, wantQuery)
	}
	if strings.Contains(recorder.Body.String(), "tenant-b") {
		t.Fatalf("response leaked foreign tenant marker: %s", recorder.Body.String())
	}
}

func TestRuntimeObservabilityPrometheusProxyLogsBoundedFailureBody(t *testing.T) {
	failureBody := strings.Repeat("x", prometheusErrorBodyLimit+200) + "\nsecret-after-limit"
	prometheus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, failureBody, http.StatusUnprocessableEntity)
	}))
	defer prometheus.Close()
	t.Setenv(envMCPPrometheusAPIURL, prometheus.URL)

	var logs bytes.Buffer
	originalWriter := log.Writer()
	originalFlags := log.Flags()
	log.SetOutput(&logs)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(originalWriter)
		log.SetFlags(originalFlags)
	})

	server := newRuntimeServerWithMCPServers(t, ownedTestMCPServer("demo", "user-1", "user-1"))
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/observability/prometheus/query?namespace=user-1&server=demo&query_id=up", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:              roleUser,
		Subject:           "user-1",
		Namespace:         "user-1",
		AllowedNamespaces: []string{"user-1"},
	}))
	recorder := httptest.NewRecorder()

	server.HandleRuntimeObservabilityPrometheusQuery(recorder, request)

	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusBadGateway)
	}
	got := logs.String()
	if !strings.Contains(got, `status=422 body="`) {
		t.Fatalf("log missing upstream status/body: %q", got)
	}
	if strings.Contains(got, "secret-after-limit") {
		t.Fatalf("log included content beyond %d-byte limit: %q", prometheusErrorBodyLimit, got)
	}
}

func TestRuntimeObservabilityMetricsReturnsScopedFixedSummary(t *testing.T) {
	var mu sync.Mutex
	queries := make([]string, 0, 5)
	prometheus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query().Get("query")
		mu.Lock()
		queries = append(queries, query)
		mu.Unlock()
		tool := ""
		value := "0.25"
		switch {
		case strings.Contains(query, "mcp_gateway_tool_call_duration_seconds_bucket"):
			tool, value = "search", "1.25"
		case strings.Contains(query, "mcp_gateway_policy_decisions_total"):
			value = "3"
		case strings.Contains(query, "status=~"):
			value = "0.02"
		case strings.Contains(query, "request_duration_seconds_bucket"):
			value = "0.4"
		}
		labels := "{}"
		if tool != "" {
			labels = `{"tool":"search"}`
		}
		w.Header().Set("content-type", "application/json")
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"result":[{"metric":%s,"value":["1","%s"]}]}}`, labels, value)
	}))
	defer prometheus.Close()
	t.Setenv(envMCPPrometheusAPIURL, prometheus.URL)

	server := newRuntimeServerWithMCPServers(t, ownedTestMCPServer("demo", "user-1", "user-1"))
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/observability/metrics?namespace=user-1&server=demo", nil)
	server.db = &chpkg.Client{DBName: "mcp", Conn: &observedToolConn{rows: &observedToolRows{tool: "search"}}}
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role: roleUser, Subject: "user-1", Namespace: "user-1", AllowedNamespaces: []string{"user-1"},
	}))
	recorder := httptest.NewRecorder()
	server.HandleRuntimeObservabilityMetrics(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var summary observabilityMetricsSummary
	if err := json.NewDecoder(recorder.Body).Decode(&summary); err != nil {
		t.Fatal(err)
	}
	if summary.Window != "1h" || summary.ToolCallRate == nil || *summary.ToolCallRate != .25 || summary.ToolCallP95 == nil || *summary.ToolCallP95 != .4 || summary.Upstream5xxRate == nil || *summary.Upstream5xxRate != .02 || summary.PolicyDenyCount == nil || *summary.PolicyDenyCount != 3 || summary.SlowestTool != "search" {
		t.Fatalf("unexpected metrics summary: %#v", summary)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(queries) != 4 {
		t.Fatalf("got %d Prometheus queries, want four fixed queries and separate ClickHouse evidence: %#v", len(queries), queries)
	}
	for _, query := range queries {
		if !strings.Contains(query, `namespace="user-1",server="demo",server_uid="user-1-demo-uid"`) {
			t.Errorf("query is not scoped to the authorized server: %q", query)
		}
		if strings.Contains(query, "tenant-b") || strings.Contains(query, "caller") {
			t.Errorf("query contains caller-controlled or foreign scope: %q", query)
		}
	}
}

func TestRuntimeObservabilityMetricsRejectsCrossTenantBeforeQuery(t *testing.T) {
	called := false
	prometheus := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer prometheus.Close()
	t.Setenv(envMCPPrometheusAPIURL, prometheus.URL)
	server := newRuntimeServerWithMCPServers(t, ownedTestMCPServer("demo", "tenant-b", "tenant-b"))
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/observability/metrics?namespace=tenant-b&server=demo", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role: roleUser, Subject: "tenant-a", Namespace: "tenant-a", AllowedNamespaces: []string{"tenant-a"},
	}))
	recorder := httptest.NewRecorder()
	server.HandleRuntimeObservabilityMetrics(recorder, request)
	if recorder.Code != http.StatusNotFound || called {
		t.Fatalf("status=%d prometheus_called=%v body=%s", recorder.Code, called, recorder.Body.String())
	}
}

func TestRuntimeObservabilityLogsProxyScopesQuery(t *testing.T) {
	var gotPath string
	var got url.Values
	loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		got = r.URL.Query()
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"result":[{"stream":{"namespace":"user-1","app":"demo","container":"server","pod":"demo-abc"},"values":[["1720000000000000000","started"]]}]}}`))
	}))
	defer loki.Close()
	t.Setenv(envLokiAPIURL, loki.URL)

	server := newRuntimeServerWithMCPServers(t, ownedTestMCPServer("demo", "user-1", "user-1"))
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/observability/logs/query?namespace=user-1&server=demo", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:              roleUser,
		Subject:           "user-1",
		Namespace:         "user-1",
		AllowedNamespaces: []string{"user-1", defaultOrgCatalogNamespace},
	}))
	recorder := httptest.NewRecorder()
	server.HandleRuntimeObservabilityLogs(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if gotPath != "/loki/api/v1/query_range" {
		t.Fatalf("Loki path = %q, want /loki/api/v1/query_range", gotPath)
	}
	if got.Get("query") != `{namespace="user-1",app="demo",server_uid="user-1-demo-uid"}` || got.Get("limit") != fmt.Sprint(observabilityLogLimit) || got.Get("direction") != "backward" {
		t.Fatalf("Loki query parameters = %#v", got)
	}
	var payload struct {
		Entries []struct {
			Line      string `json:"line"`
			Container string `json:"container"`
			Pod       string `json:"pod"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Entries) != 1 || payload.Entries[0].Line != "started" || payload.Entries[0].Container != "server" || payload.Entries[0].Pod != "demo-abc" {
		t.Fatalf("entries = %#v", payload.Entries)
	}
	if strings.Contains(recorder.Body.String(), "tenant-b") {
		t.Fatalf("response leaked foreign tenant marker: %s", recorder.Body.String())
	}
}

func TestRuntimeObservabilityLogsRejectsCrossTenantServer(t *testing.T) {
	var lokiCalls int
	loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		lokiCalls++
		_, _ = w.Write([]byte(`{"status":"success","data":{"result":[]}}`))
	}))
	defer loki.Close()
	t.Setenv(envLokiAPIURL, loki.URL)
	server := newRuntimeServerWithMCPServers(t, ownedTestMCPServer("demo", "tenant-b", "user-b"))
	request := httptest.NewRequest(http.MethodGet, "/api/runtime/observability/logs/query?namespace=tenant-b&server=demo", nil)
	request = request.WithContext(withPrincipal(request.Context(), principal{
		Role:              roleUser,
		Subject:           "user-a",
		Namespace:         "tenant-a",
		AllowedNamespaces: []string{"tenant-a", defaultOrgCatalogNamespace},
	}))
	recorder := httptest.NewRecorder()
	server.HandleRuntimeObservabilityLogs(recorder, request)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", recorder.Code, recorder.Body.String())
	}
	if lokiCalls != 0 {
		t.Fatalf("cross-tenant request reached Loki %d times", lokiCalls)
	}
}

func newRuntimeServerWithMCPServers(t *testing.T, servers ...*mcpv1alpha1.MCPServer) *RuntimeServer {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := mcpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	objects := make([]runtime.Object, 0, len(servers))
	for _, server := range servers {
		objects = append(objects, server)
	}
	return &RuntimeServer{
		k8sClients: &k8sclient.Clients{
			Dynamic:   dynamicfake.NewSimpleDynamicClient(scheme, objects...),
			Clientset: kubernetesfake.NewSimpleClientset(),
		},
	}
}
