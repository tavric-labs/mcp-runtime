package platformapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"mcp-runtime/pkg/openapi"
)

func TestObservabilityClientCallsDocumentedRuntimeAPIOperations(t *testing.T) {
	isolatePlatformTestEnv(t)
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	specPath := filepath.Join(filepath.Dir(file), "..", "..", "..", "services", "runtime-api", "openapi.yaml")
	data, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("read runtime-api openapi.yaml: %v", err)
	}
	doc, err := openapi.Load(data)
	if err != nil {
		t.Fatalf("load runtime-api openapi.yaml: %v", err)
	}

	want := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/runtime/observability/logs/query"},
		{http.MethodGet, "/api/v1/runtime/observability/metrics"},
		{http.MethodGet, "/api/v1/runtime/observability/links"},
	}
	for _, op := range want {
		item := doc.Paths.Value(op.path)
		if item == nil || item.GetOperation(op.method) == nil {
			t.Fatalf("provider spec missing %s %s", op.method, op.path)
		}
	}

	limit := 10
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		item := doc.Paths.Value(r.URL.Path)
		if item == nil || item.GetOperation(r.Method) == nil {
			t.Errorf("undocumented client call: %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/api/v1/runtime/observability/logs/query":
			_, _ = io.WriteString(w, `{"namespace":"ns","server":"demo","start":"2026-12-24T09:00:00Z","end":"2026-12-24T10:00:00Z","limit":10,"returned":0,"limit_reached":false,"entries":[]}`)
		case "/api/v1/runtime/observability/metrics":
			_, _ = io.WriteString(w, `{"window":"1h","tools_call_rate_per_second":null,"tools_call_p95_seconds":null,"upstream_5xx_rate_per_second":null,"policy_deny_count":null}`)
		case "/api/v1/runtime/observability/links":
			_, _ = io.WriteString(w, `{"namespace":"ns","server":"demo","prometheus":{"queries":[],"direct_admin_only":true},"grafana":{"available":false,"direct_admin_only":true,"reason":"unavailable"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := &PlatformClient{baseURL: server.URL, token: "token-1", http: server.Client(), apiPrefix: "/api/v1"}
	if _, err := client.QueryRuntimeLogs(context.Background(), RuntimeLogsQuery{Namespace: "ns", Server: "demo", Limit: &limit}); err != nil {
		t.Fatalf("QueryRuntimeLogs: %v", err)
	}
	if _, err := client.GetRuntimeObservabilityMetrics(context.Background(), "ns", "demo"); err != nil {
		t.Fatalf("GetRuntimeObservabilityMetrics: %v", err)
	}
	if _, err := client.GetRuntimeObservabilityLinks(context.Background(), "ns", "demo"); err != nil {
		t.Fatalf("GetRuntimeObservabilityLinks: %v", err)
	}
}
