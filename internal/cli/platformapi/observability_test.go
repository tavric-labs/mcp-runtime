package platformapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func isolatePlatformTestEnv(t *testing.T) {
	t.Helper()
	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(kubeconfig, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", kubeconfig)
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
}

func observabilityTestClient(rt http.RoundTripper) *PlatformClient {
	return &PlatformClient{
		baseURL:   "https://platform.example.com",
		token:     "token-1",
		http:      &http.Client{Transport: rt},
		apiPrefix: "/api/v1",
	}
}

func TestQueryRuntimeLogsSendsAuthAndQuery(t *testing.T) {
	isolatePlatformTestEnv(t)
	limit := 50
	var seen *http.Request
	client := observabilityTestClient(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		seen = r
		if r.Header.Get("x-api-key") != "token-1" {
			t.Fatalf("x-api-key = %q, want token-1", r.Header.Get("x-api-key"))
		}
		if r.Header.Get("authorization") != "Bearer token-1" {
			t.Fatalf("authorization = %q, want Bearer token-1", r.Header.Get("authorization"))
		}
		if r.Header.Get("x-mcp-source") != "cli" {
			t.Fatalf("x-mcp-source = %q, want cli", r.Header.Get("x-mcp-source"))
		}
		if strings.Contains(r.URL.String(), "token-1") {
			t.Fatalf("credentials leaked into URL %q", r.URL.String())
		}
		body := `{"namespace":"mcp-team-acme","server":"demo","start":"2026-12-24T09:00:00Z","end":"2026-12-24T10:00:00Z","limit":50,"returned":1,"limit_reached":false,"entries":[{"timestamp":"1735030800000000000","line":"hello","pod":"demo-1","container":"server"}]}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	}))

	got, err := client.QueryRuntimeLogs(context.Background(), RuntimeLogsQuery{
		Namespace: "mcp-team-acme",
		Server:    "demo",
		Since:     "30m",
		Limit:     &limit,
	})
	if err != nil {
		t.Fatalf("QueryRuntimeLogs() error = %v", err)
	}
	if seen == nil {
		t.Fatal("expected a request")
	}
	if seen.Method != http.MethodGet || seen.URL.Path != "/api/v1/runtime/observability/logs/query" {
		t.Fatalf("request = %s %s", seen.Method, seen.URL.Path)
	}
	q := seen.URL.Query()
	if q.Get("namespace") != "mcp-team-acme" || q.Get("server") != "demo" || q.Get("since") != "30m" || q.Get("limit") != "50" {
		t.Fatalf("query = %s", seen.URL.RawQuery)
	}
	if q.Get("end") != "" {
		t.Fatalf("unspecified end must be omitted, query = %s", seen.URL.RawQuery)
	}
	if q.Get("start") != "" {
		t.Fatalf("unspecified start must be omitted, query = %s", seen.URL.RawQuery)
	}
	if got.Start == "" || got.End == "" || got.Limit != 50 || got.Returned != 1 || got.LimitReached {
		t.Fatalf("bounded metadata = %#v", got)
	}
	if len(got.Entries) != 1 || got.Entries[0].Line != "hello" {
		t.Fatalf("entries = %#v", got.Entries)
	}
}

func TestQueryRuntimeLogsForwardsStartAndEnd(t *testing.T) {
	isolatePlatformTestEnv(t)
	client := observabilityTestClient(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if q.Get("start") != "2026-12-24T10:00:00Z" || q.Get("end") != "2026-12-24T10:20:00Z" {
			t.Fatalf("query = %s", r.URL.RawQuery)
		}
		if q.Get("since") != "" {
			t.Fatalf("since should be omitted when start is set, query = %s", r.URL.RawQuery)
		}
		body := `{"namespace":"ns","server":"demo","start":"2026-12-24T10:00:00Z","end":"2026-12-24T10:20:00Z","limit":100,"returned":0,"limit_reached":false,"entries":[]}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	}))
	if _, err := client.QueryRuntimeLogs(context.Background(), RuntimeLogsQuery{
		Namespace: "ns",
		Server:    "demo",
		Start:     "2026-12-24T10:00:00Z",
		End:       "2026-12-24T10:20:00Z",
	}); err != nil {
		t.Fatalf("QueryRuntimeLogs() error = %v", err)
	}
}

func TestQueryRuntimeLogsRejectsMissingBoundedMetadata(t *testing.T) {
	isolatePlatformTestEnv(t)
	client := observabilityTestClient(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `{"namespace":"ns","server":"demo","entries":[{"timestamp":"1","line":"secret-line"}]}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	}))
	_, err := client.QueryRuntimeLogs(context.Background(), RuntimeLogsQuery{Namespace: "ns", Server: "demo"})
	if err == nil {
		t.Fatal("expected missing bounded metadata error")
	}
	if !strings.Contains(err.Error(), "bounded log support") {
		t.Fatalf("error = %v, want bounded log support guidance", err)
	}
	if strings.Contains(err.Error(), "secret-line") {
		t.Fatalf("error leaked log line: %v", err)
	}
}

func TestQueryRuntimeLogsPropagatesAPIError(t *testing.T) {
	isolatePlatformTestEnv(t)
	client := observabilityTestClient(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{"error":"server not found"}`)), Header: make(http.Header)}, nil
	}))
	_, err := client.QueryRuntimeLogs(context.Background(), RuntimeLogsQuery{Namespace: "ns", Server: "demo"})
	if err == nil {
		t.Fatal("expected API error")
	}
	if !strings.Contains(err.Error(), "API 404") {
		t.Fatalf("error = %v, want API 404", err)
	}
}

func TestObservabilityHelpersRejectOversizedBody(t *testing.T) {
	isolatePlatformTestEnv(t)
	oversized := bytes.Repeat([]byte("a"), maxAPIBodyRead+1)
	client := observabilityTestClient(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(oversized)), Header: make(http.Header)}, nil
	}))
	_, err := client.QueryRuntimeLogs(context.Background(), RuntimeLogsQuery{Namespace: "ns", Server: "demo"})
	if err == nil {
		t.Fatal("expected oversized body error")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "too large") && !strings.Contains(err.Error(), "4 MiB") {
		t.Fatalf("error = %v, want size error", err)
	}
}

func TestGetRuntimeObservabilityMetricsAndLinks(t *testing.T) {
	isolatePlatformTestEnv(t)
	var paths []string
	client := observabilityTestClient(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.URL.Path+"?"+r.URL.RawQuery)
		if r.Header.Get("x-api-key") != "token-1" {
			t.Fatalf("missing auth on %s", r.URL.Path)
		}
		switch r.URL.Path {
		case "/api/v1/runtime/observability/metrics":
			body := `{"window":"1h","tools_call_rate_per_second":1.5,"tools_call_p95_seconds":null,"upstream_5xx_rate_per_second":0,"policy_deny_count":2,"slowest_tool":"echo"}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		case "/api/v1/runtime/observability/links":
			body := `{"namespace":"ns","server":"demo","prometheus":{"direct_admin_only":true,"queries":[{"id":"tools_call_rate","name":"tools/call rate","description":"rate","url":"/api/v1/runtime/observability/prometheus/query?namespace=ns&server=demo&query_id=tools_call_rate"}]},"grafana":{"available":false,"direct_admin_only":true,"reason":"Grafana requires an admin account unless tenant-aware dashboard access is configured"}}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
			return nil, nil
		}
	}))
	metrics, err := client.GetRuntimeObservabilityMetrics(context.Background(), "ns", "demo")
	if err != nil {
		t.Fatalf("GetRuntimeObservabilityMetrics() error = %v", err)
	}
	if metrics.Window != "1h" || metrics.ToolCallRate == nil || *metrics.ToolCallRate != 1.5 || metrics.ToolCallP95 != nil {
		t.Fatalf("metrics = %#v", metrics)
	}
	links, err := client.GetRuntimeObservabilityLinks(context.Background(), "ns", "demo")
	if err != nil {
		t.Fatalf("GetRuntimeObservabilityLinks() error = %v", err)
	}
	if links.Grafana.Available || links.Grafana.Reason == "" || !links.Grafana.DirectAdminOnly {
		t.Fatalf("grafana = %#v", links.Grafana)
	}
	if len(paths) != 2 {
		t.Fatalf("paths = %v", paths)
	}
}

func TestResolvePublicObservabilityURL(t *testing.T) {
	isolatePlatformTestEnv(t)
	got, err := ResolvePublicObservabilityURL("https://platform.example.com/prefix", "/prefix/grafana/d/mcp-server")
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://platform.example.com/prefix/grafana/d/mcp-server" {
		t.Fatalf("resolved = %q", got)
	}
	got, err = ResolvePublicObservabilityURL("https://platform.example.com", "https://platform.example.com/grafana/d/mcp-server")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "https://platform.example.com/") {
		t.Fatalf("absolute same-origin = %q", got)
	}
	if _, err := ResolvePublicObservabilityURL("https://platform.example.com", "http://prometheus.mcp-observability.svc:9090/prometheus"); err == nil {
		t.Fatal("expected raw Prometheus backend URL to be rejected")
	}
	if _, err := ResolvePublicObservabilityURL("https://platform.example.com", "https://user:token-1@platform.example.com/grafana"); err == nil {
		t.Fatal("expected credentialed URL to be rejected")
	}
}

func TestObservabilityLinksHonorExactPublicOrigin(t *testing.T) {
	for _, origin := range []string{"https://loki-platform.example.com", "https://platform.svcs.example.com"} {
		got, err := ResolvePublicObservabilityURL(origin, origin+"/grafana")
		if err != nil || got != origin+"/grafana" {
			t.Fatalf("valid public hostname was rejected: %s %v", got, err)
		}
	}
	if _, err := ResolvePublicObservabilityURL("https://platform.example.com", "http://platform.example.com/grafana"); err == nil {
		t.Fatal("accepted an observability link that downgraded the saved HTTPS origin")
	}
}

func TestObservabilityJSONRoundTripKeepsNullMetrics(t *testing.T) {
	isolatePlatformTestEnv(t)
	var summary RuntimeMetricsSummary
	if err := json.Unmarshal([]byte(`{"window":"1h","tools_call_rate_per_second":null}`), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.ToolCallRate != nil {
		t.Fatalf("null metric decoded as %v", summary.ToolCallRate)
	}
}
