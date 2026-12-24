package runtimeapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mcpv1alpha1 "mcp-runtime/api/v1alpha1"
	"mcp-runtime/pkg/openapi"
)

const emptyLokiBody = `{"status":"success","data":{"resultType":"streams","result":[]}}`

type logsResponseForTest struct {
	Entries []struct {
		Timestamp string `json:"timestamp"`
		Line      string `json:"line"`
		Container string `json:"container"`
		Pod       string `json:"pod"`
	} `json:"entries"`
	Start        string `json:"start"`
	End          string `json:"end"`
	Limit        int    `json:"limit"`
	Returned     int    `json:"returned"`
	LimitReached bool   `json:"limit_reached"`
}

func fakeLoki(t *testing.T, body string) (*atomic.Int32, *url.Values) {
	t.Helper()
	calls, got := &atomic.Int32{}, &url.Values{}
	loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		*got = r.URL.Query()
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(loki.Close)
	t.Setenv(envLokiAPIURL, loki.URL)
	return calls, got
}

func ownerPrincipal() principal {
	return principal{Role: roleUser, Subject: "user-1", Namespace: "user-1", AllowedNamespaces: []string{"user-1"}}
}

func serveAs(p principal, handler http.HandlerFunc, target string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, target, nil)
	r = r.WithContext(withPrincipal(r.Context(), p))
	w := httptest.NewRecorder()
	handler(w, r)
	return w
}

func queryLogs(t *testing.T, extra string) *httptest.ResponseRecorder {
	t.Helper()
	server := newRuntimeServerWithMCPServers(t, ownedTestMCPServer("demo", "user-1", "user-1"))
	return serveAs(ownerPrincipal(), server.HandleRuntimeObservabilityLogs,
		"/api/v1/runtime/observability/logs/query?namespace=user-1&server=demo"+extra)
}

func decodeLogs(t *testing.T, w *httptest.ResponseRecorder) logsResponseForTest {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	var out logsResponseForTest
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func mustTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		t.Fatalf("parse %q: %v", value, err)
	}
	return parsed
}

func standaloneServer(name, namespace, userID string) *mcpv1alpha1.MCPServer {
	target := ownedTestMCPServer(name, namespace, userID)
	target.Spec.Gateway = &mcpv1alpha1.GatewayConfig{Enabled: mcpv1alpha1.BoolPtr(false)}
	return target
}

func TestStandaloneLogsAllowOwnerTeamAndAdmin(t *testing.T) {
	calls, got := fakeLoki(t, emptyLokiBody)
	for name, tc := range map[string]struct {
		namespace, owner string
		p                principal
	}{
		"personal owner":         {"user-1", "user-1", ownerPrincipal()},
		"catalog publisher":      {defaultOrgCatalogNamespace, "user-1", ownerPrincipal()},
		"team member":            {"mcp-team-acme", "someone", principal{Role: roleUser, Subject: "user-2", Teams: []principalTeam{{Namespace: "mcp-team-acme"}}}},
		"platform administrator": {"tenant-b", "user-b", principal{Role: roleAdmin, Subject: "admin"}},
	} {
		t.Run(name, func(t *testing.T) {
			before := calls.Load()
			server := newRuntimeServerWithMCPServers(t, standaloneServer("demo", tc.namespace, tc.owner))
			w := serveAs(tc.p, server.HandleRuntimeObservabilityLogs, "/?namespace="+tc.namespace+"&server=demo")
			if w.Code != http.StatusOK || calls.Load() != before+1 {
				t.Fatalf("status=%d calls=%d: %s", w.Code, calls.Load()-before, w.Body.String())
			}
			want := observabilityLogSelector(tc.namespace, "demo", tc.namespace+"-demo-uid")
			if got.Get("query") != want {
				t.Fatalf("query = %q, want %q", got.Get("query"), want)
			}
		})
	}
}

func TestStandaloneLogsRejectMissingServerUID(t *testing.T) {
	calls, _ := fakeLoki(t, emptyLokiBody)
	target := standaloneServer("demo", "user-1", "user-1")
	target.UID = ""
	server := newRuntimeServerWithMCPServers(t, target)
	w := serveAs(ownerPrincipal(), server.HandleRuntimeObservabilityLogs, "/?namespace=user-1&server=demo")
	if w.Code != http.StatusServiceUnavailable || calls.Load() != 0 {
		t.Fatalf("status=%d calls=%d: %s", w.Code, calls.Load(), w.Body.String())
	}
}

func TestLogsDenyNonOwnersBeforeLoki(t *testing.T) {
	calls, _ := fakeLoki(t, emptyLokiBody)
	// A tool-call grant or catalog visibility adds nothing to the principal's
	// ownership, so both are represented by an unrelated signed-in user.
	outsider := principal{Role: roleUser, Subject: "user-a", Namespace: "tenant-a", AllowedNamespaces: []string{"tenant-a", defaultOrgCatalogNamespace}}
	for name, namespace := range map[string]string{"foreign tenant": "tenant-b", "shared catalog viewer or grantee": defaultOrgCatalogNamespace} {
		for kind, target := range map[string]*mcpv1alpha1.MCPServer{
			"standalone": standaloneServer("demo", namespace, "user-b"),
			"gateway":    ownedTestMCPServer("demo", namespace, "user-b"),
		} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				server := newRuntimeServerWithMCPServers(t, target)
				w := serveAs(outsider, server.HandleRuntimeObservabilityLogs, "/?namespace="+namespace+"&server=demo")
				if w.Code != http.StatusNotFound {
					t.Fatalf("status = %d: %s", w.Code, w.Body.String())
				}
			})
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("denied requests reached Loki %d times", calls.Load())
	}
}

func TestStandaloneServersKeepGatewayRequirementOutsideLogs(t *testing.T) {
	calls, _ := fakeLoki(t, emptyLokiBody)
	t.Setenv(envMCPPrometheusAPIURL, os.Getenv(envLokiAPIURL))
	server := newRuntimeServerWithMCPServers(t, standaloneServer("demo", "user-1", "user-1"))
	for name, handler := range map[string]http.HandlerFunc{
		"links":      server.HandleRuntimeObservabilityLinks,
		"metrics":    server.HandleRuntimeObservabilityMetrics,
		"prometheus": server.HandleRuntimeObservabilityPrometheusQuery,
		"traces":     server.HandleRuntimeObservabilityTraces,
	} {
		if w := serveAs(ownerPrincipal(), handler, "/?namespace=user-1&server=demo"); w.Code != http.StatusNotFound {
			t.Errorf("%s status = %d: %s", name, w.Code, w.Body.String())
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r = r.WithContext(withPrincipal(r.Context(), ownerPrincipal()))
	now := time.Now().UnixMilli()
	for name, query := range map[string]grafanaQuery{
		"grafana loki": {RefID: "A", Datasource: grafanaDataSource{UID: "loki", Type: "loki"},
			Expr: observabilityLogSelector("user-1", "demo", "user-1-demo-uid")},
		"grafana prometheus": {RefID: "A", Datasource: grafanaDataSource{UID: "prometheus", Type: "prometheus"},
			Expr: scopedPrometheusQueries("user-1", "demo", "user-1-demo-uid")[0].Query},
	} {
		payload := &grafanaQueryRequest{From: strconv.FormatInt(now-60_000, 10), To: strconv.FormatInt(now, 10), Queries: []grafanaQuery{query}}
		if err := server.authorizeGrafanaQueries(r, payload); err == nil {
			t.Errorf("%s admitted a standalone server", name)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("denied requests reached a backend %d times", calls.Load())
	}
}

func TestLogsDefaultWindowAndMetadata(t *testing.T) {
	_, got := fakeLoki(t, emptyLokiBody)
	before := time.Now()
	w := queryLogs(t, "")
	after := time.Now()
	out := decodeLogs(t, w)
	start, end := mustTime(t, out.Start), mustTime(t, out.End)
	if end.Before(before) || end.After(after) || end.Sub(start) != time.Hour {
		t.Fatalf("window = %s .. %s", out.Start, out.End)
	}
	if out.Limit != 100 || out.Returned != 0 || out.LimitReached || !strings.Contains(w.Body.String(), `"entries":[]`) {
		t.Fatalf("metadata = %s", w.Body.String())
	}
	if got.Get("start") != fmt.Sprint(start.UnixNano()) || got.Get("end") != fmt.Sprint(end.UnixNano()) || got.Get("limit") != "100" {
		t.Fatalf("Loki parameters = %#v", got)
	}
}

func TestLogsResolveRequestedWindow(t *testing.T) {
	_, got := fakeLoki(t, emptyLokiBody)
	base := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second).Add(123456789)
	stamp := func(at time.Time) string { return url.QueryEscape(at.Format(time.RFC3339Nano)) }
	offset := time.FixedZone("", 5*3600+1800)
	for name, tc := range map[string]struct {
		extra      string
		start, end time.Time
		limit      string
	}{
		"start and end":  {"&start=" + stamp(base.In(offset)) + "&end=" + stamp(base.Add(20*time.Minute)) + "&limit=300", base, base.Add(20 * time.Minute), "300"},
		"since and end":  {"&since=30m&end=" + stamp(base), base.Add(-30 * time.Minute), base, "100"},
		"end only":       {"&end=" + stamp(base), base.Add(-time.Hour), base, "100"},
		"maximum bounds": {"&since=24h&limit=500&end=" + stamp(base), base.Add(-24 * time.Hour), base, "500"},
		"minimum limit":  {"&limit=1&end=" + stamp(base), base.Add(-time.Hour), base, "1"},
	} {
		t.Run(name, func(t *testing.T) {
			out := decodeLogs(t, queryLogs(t, tc.extra))
			if !mustTime(t, out.Start).Equal(tc.start) || !mustTime(t, out.End).Equal(tc.end) || fmt.Sprint(out.Limit) != tc.limit {
				t.Fatalf("response window = %s .. %s limit %d", out.Start, out.End, out.Limit)
			}
			if got.Get("start") != fmt.Sprint(tc.start.UnixNano()) || got.Get("end") != fmt.Sprint(tc.end.UnixNano()) || got.Get("limit") != tc.limit {
				t.Fatalf("Loki parameters = %#v", got)
			}
		})
	}
}

func TestLogsClampNearFutureEndToNow(t *testing.T) {
	fakeLoki(t, emptyLokiBody)
	out := decodeLogs(t, queryLogs(t, "&end="+url.QueryEscape(time.Now().Add(4*time.Minute).Format(time.RFC3339Nano))))
	end := mustTime(t, out.End)
	if end.After(time.Now()) || end.Sub(mustTime(t, out.Start)) != time.Hour {
		t.Fatalf("window = %s .. %s", out.Start, out.End)
	}
}

func TestLogsRejectInvalidOptionsBeforeLoki(t *testing.T) {
	calls, _ := fakeLoki(t, emptyLokiBody)
	past := time.Now().UTC().Add(-2 * time.Hour)
	stamp := func(at time.Time) string { return url.QueryEscape(at.Format(time.RFC3339Nano)) }
	for _, extra := range []string{
		"&since=", "&since=1d", "&since=0s", "&since=-1h", "&since=24h1ns", "&since=99999999999h",
		"&start=", "&start=yesterday", "&start=2026-01-01T00:00:00", "&end=nope", "&end=",
		"&limit=", "&limit=0", "&limit=-1", "&limit=501", "&limit=1.5", "&limit=+5", "&limit=%2B5", "&limit=99999999999999999999",
		"&since=1h&since=1h", "&limit=1&limit=2", "&namespace=user-1", "&server=demo",
		"&since=1h&start=" + stamp(past),
		"&start=" + stamp(past) + "&end=" + stamp(past),
		"&start=" + stamp(past) + "&end=" + stamp(past.Add(-time.Minute)),
		"&start=" + stamp(past.Add(-25*time.Hour)) + "&end=" + stamp(past),
		"&start=" + stamp(time.Now().Add(-25*time.Hour)),
		"&start=" + stamp(time.Now().Add(time.Minute)) + "&end=" + stamp(time.Now().Add(2*time.Minute)),
		"&end=" + stamp(time.Now().Add(6*time.Minute)),
		"&end=1600-01-01T00:00:00Z", "&end=9999-01-01T00:00:00Z",
		"&end=1677-09-21T00:13:00Z",
		"&query=%7Bapp%3D~%22.%2B%22%7D", "&follow=true", "&bad=%zz", "&since=1h;limit=2",
	} {
		if w := queryLogs(t, extra); w.Code != http.StatusBadRequest {
			t.Errorf("%q status = %d: %s", extra, w.Code, w.Body.String())
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid requests reached Loki %d times", calls.Load())
	}
}

func TestLogsOrderNumericallyAndEnforceLimit(t *testing.T) {
	fakeLoki(t, `{"status":"success","data":{"result":[
		{"stream":{"pod":"b","container":"c"},"values":[["1000","b-line"],["999","older"]]},
		{"stream":{"pod":"a","container":"d"},"values":[["1000","a-d"]]},
		{"stream":{"pod":"a","container":"c"},"values":[["1000","z"],["1000","m"],["1720000000000000002","newest"],["1720000000000000001","second"]]}
	]}}`)
	out := decodeLogs(t, queryLogs(t, "&limit=6"))
	var lines []string
	for _, entry := range out.Entries {
		lines = append(lines, entry.Line)
	}
	if got := strings.Join(lines, ","); got != "newest,second,m,z,a-d,b-line" {
		t.Fatalf("order = %s", got)
	}
	if out.Returned != 6 || !out.LimitReached || out.Entries[0].Timestamp != "1720000000000000002" {
		t.Fatalf("metadata returned=%d reached=%v", out.Returned, out.LimitReached)
	}
}

func TestLogsRejectBadOrOversizedBackendResponses(t *testing.T) {
	pad := func(body string, size int) string { return body + strings.Repeat(" ", size-len(body)) }
	value := func(line string) string {
		return `{"status":"success","data":{"result":[{"stream":{},"values":[["1","` + line + `"]]}]}}`
	}
	for name, tc := range map[string]struct {
		body   string
		status int
		code   string
	}{
		"not json":            {"nope", 502, "loki_response_invalid"},
		"trailing data":       {emptyLokiBody + "{}", 502, "loki_response_invalid"},
		"failed status":       {`{"status":"error"}`, 502, "loki_response_invalid"},
		"missing result":      {`{"status":"success"}`, 502, "loki_response_invalid"},
		"matrix result":       {`{"status":"success","data":{"resultType":"matrix","result":[]}}`, 502, "loki_response_invalid"},
		"short value":         {`{"status":"success","data":{"result":[{"values":[["1"]]}]}}`, 502, "loki_response_invalid"},
		"null line":           {`{"status":"success","data":{"result":[{"values":[["1",null]]}]}}`, 502, "loki_response_invalid"},
		"bad timestamp":       {`{"status":"success","data":{"result":[{"values":[["soon","x"]]}]}}`, 502, "loki_response_invalid"},
		"negative timestamp":  {`{"status":"success","data":{"result":[{"values":[["-1","x"]]}]}}`, 502, "loki_response_invalid"},
		"one byte over cap":   {pad(emptyLokiBody, observabilityBodyLimit+1), 502, "loki_response_too_large"},
		"encoding over cap":   {value(strings.Repeat("<", 1<<20)), 413, "log_response_too_large"},
		"exactly at body cap": {pad(emptyLokiBody, observabilityBodyLimit), 200, ""},
	} {
		t.Run(name, func(t *testing.T) {
			fakeLoki(t, tc.body)
			w := queryLogs(t, "")
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) {
				t.Fatalf("status = %d, body = %.200s", w.Code, w.Body.String())
			}
			if strings.HasSuffix(tc.code, "too_large") && !strings.Contains(w.Body.String(), "smaller limit") {
				t.Fatalf("size error lacks guidance: %.200s", w.Body.String())
			}
		})
	}
}

func TestObservabilityResponsesMatchOpenAPISpec(t *testing.T) {
	data, err := os.ReadFile("../../openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := openapi.Load(data)
	if err != nil {
		t.Fatal(err)
	}
	fakeLoki(t, `{"status":"success","data":{"result":[{"stream":{"pod":"p","container":"c"},"values":[["1","line"]]}]}}`)
	t.Setenv(envMCPPrometheusAPIURL, "http://127.0.0.1:1")
	server := newRuntimeServerWithMCPServers(t, ownedTestMCPServer("demo", "user-1", "user-1"))
	for _, tc := range []struct {
		path, query string
		handler     http.HandlerFunc
		status      int
	}{
		{"logs/query", "namespace=user-1&server=demo", server.HandleRuntimeObservabilityLogs, 200},
		{"logs/query", "namespace=user-1&server=demo&limit=0", server.HandleRuntimeObservabilityLogs, 400},
		{"logs/query", "namespace=user-1&server=missing", server.HandleRuntimeObservabilityLogs, 404},
		{"metrics", "namespace=user-1&server=demo", server.HandleRuntimeObservabilityMetrics, 200},
		{"links", "namespace=user-1&server=demo", server.HandleRuntimeObservabilityLinks, 200},
		{"links", "", server.HandleRuntimeObservabilityLinks, 400},
	} {
		path := "/api/v1/runtime/observability/" + tc.path
		w := serveAs(ownerPrincipal(), tc.handler, path+"?"+tc.query)
		if w.Code != tc.status {
			t.Fatalf("%s?%s status = %d: %s", tc.path, tc.query, w.Code, w.Body.String())
		}
		if err := openapi.ValidateResponse(doc, http.MethodGet, path, w.Code, w.Body.Bytes(), "application/json"); err != nil {
			t.Error(err)
		}
	}
	for path, names := range map[string][]string{
		"logs/query": {"namespace", "server", "since", "start", "end", "limit"},
		"metrics":    {"namespace", "server"},
		"links":      {"namespace", "server"},
	} {
		item := doc.Paths.Find("/api/v1/runtime/observability/" + path)
		if item == nil || item.Get == nil {
			t.Errorf("%s is not documented", path)
			continue
		}
		for _, name := range names {
			if item.Get.Parameters.GetByInAndName("query", name) == nil {
				t.Errorf("%s lacks query parameter %s", path, name)
			}
		}
	}
}
