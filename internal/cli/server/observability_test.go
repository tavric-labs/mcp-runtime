package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"go.uber.org/zap"

	"mcp-runtime/internal/cli/authfile"
	"mcp-runtime/internal/cli/core"
)

func isolateServerTestEnv(t *testing.T) {
	t.Helper()
	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(kubeconfig, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", kubeconfig)
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
	t.Setenv(authfile.EnvAPIToken, "")
	t.Setenv(authfile.EnvAPIURL, "")
}

func executeServerCommand(t *testing.T, mgr *ServerManager, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := NewWithManager(mgr)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(args)

	origOut, origErr := os.Stdout, os.Stderr
	rOut, wOut, pipeErr := os.Pipe()
	if pipeErr != nil {
		t.Fatal(pipeErr)
	}
	rErr, wErr, pipeErr := os.Pipe()
	if pipeErr != nil {
		t.Fatal(pipeErr)
	}
	os.Stdout = wOut
	os.Stderr = wErr
	err = cmd.Execute()
	_ = wOut.Close()
	_ = wErr.Close()
	os.Stdout, os.Stderr = origOut, origErr
	capturedOut, _ := io.ReadAll(rOut)
	capturedErr, _ := io.ReadAll(rErr)
	_ = rOut.Close()
	_ = rErr.Close()
	return outBuf.String() + string(capturedOut), errBuf.String() + string(capturedErr), err
}

func TestServerStatusCommandAcceptsOptionalName(t *testing.T) {
	isolateServerTestEnv(t)
	cmd := NewWithManager(NewServerManager(core.NewTestKubectlClient(&core.MockExecutor{}), zap.NewNop()))
	var status *cobra.Command
	for _, child := range cmd.Commands() {
		if child.Name() == "status" {
			status = child
			break
		}
	}
	if status == nil {
		t.Fatal("missing status command")
	}
	if status.Args == nil {
		t.Fatal("status must validate positional arguments")
	}
	if err := status.Args(status, []string{"one", "two"}); err == nil {
		t.Fatal("status accepted extra positional arguments")
	}
	if err := status.Args(status, []string{"demo"}); err != nil {
		t.Fatalf("status rejected a single name: %v", err)
	}
}

func TestNamedAPIServerStatusUsesGetRuntimeServer(t *testing.T) {
	isolateServerTestEnv(t)
	var paths []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Header.Get("x-api-key") != "token-1" {
			t.Fatalf("x-api-key = %q", r.Header.Get("x-api-key"))
		}
		if r.URL.Path != "/api/v1/runtime/servers/mcp-servers-org/demo" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"server":{"name":"demo","namespace":"mcp-servers-org","ready":"True","status":"Ready","created_at":"1m","runtime_status":{"connection_state":"ready","last_session_state":"none"}}}`))
	}))
	defer api.Close()
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, api.URL)

	mock := &core.MockExecutor{}
	mgr := NewServerManager(core.NewTestKubectlClient(mock), zap.NewNop())
	stdout, _, err := executeServerCommand(t, mgr, "status", "demo")
	if err != nil {
		t.Fatalf("status demo: %v", err)
	}
	if !strings.Contains(stdout, "demo") || !strings.Contains(stdout, "Ready") {
		t.Fatalf("named status output = %q", stdout)
	}
	if strings.Contains(stdout, "other-server") {
		t.Fatalf("named status leaked another server: %q", stdout)
	}
	if len(mock.Commands) != 0 {
		t.Fatalf("named API status called kubectl: %v", mock.Commands)
	}
	if len(paths) != 1 {
		t.Fatalf("API paths = %v", paths)
	}
}

func TestUnnamedAPIServerStatusKeepsListOutput(t *testing.T) {
	isolateServerTestEnv(t)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/runtime/servers" {
			t.Fatalf("unnamed status used %s", r.URL.Path)
		}
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"servers":[{"name":"alpha","namespace":"mcp-servers-org","ready":"True","status":"Ready","created_at":"2m"},{"name":"beta","namespace":"mcp-servers-org","ready":"False","status":"Pending","created_at":"3m"}]}`))
	}))
	defer api.Close()
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, api.URL)

	mock := &core.MockExecutor{}
	mgr := NewServerManager(core.NewTestKubectlClient(mock), zap.NewNop())
	stdout, _, err := executeServerCommand(t, mgr, "status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(stdout, "alpha") || !strings.Contains(stdout, "beta") {
		t.Fatalf("unnamed status output = %q", stdout)
	}
	if len(mock.Commands) != 0 {
		t.Fatalf("unnamed API status called kubectl: %v", mock.Commands)
	}
}

func TestNamedAPIServerStatusDenialDoesNotFallBackToKube(t *testing.T) {
	isolateServerTestEnv(t)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"server not found"}`, http.StatusNotFound)
	}))
	defer api.Close()
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, api.URL)

	mock := &core.MockExecutor{}
	mgr := NewServerManager(core.NewTestKubectlClient(mock), zap.NewNop())
	_, _, err := executeServerCommand(t, mgr, "status", "secret")
	if err == nil {
		t.Fatal("expected named status denial")
	}
	if len(mock.Commands) != 0 {
		t.Fatalf("API denial fell back to kubectl: %v", mock.Commands)
	}
}

func TestKubeNamedServerStatusNarrowsQueries(t *testing.T) {
	isolateServerTestEnv(t)
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if contains(spec.Args, "mcpserver") {
				cmd.OutputData = []byte("demo|image:tag|1|/demo|false\n")
			} else if contains(spec.Args, "pods") {
				cmd.OutputData = []byte("NAME READY STATUS RESTARTS\ndemo-1 true Running 0\n")
			}
			return cmd
		},
	}
	mgr := newKubeTestServerManager(core.NewTestKubectlClient(mock))
	if _, _, err := executeServerCommand(t, mgr, "status", "demo", "--namespace", "test-ns", "--use-kube"); err != nil {
		t.Fatalf("kube named status: %v", err)
	}
	var sawServer, sawPods bool
	for _, c := range mock.Commands {
		joined := strings.Join(c.Args, " ")
		if contains(c.Args, "mcpserver") {
			sawServer = true
			if !strings.Contains(joined, "--field-selector") || !strings.Contains(joined, "metadata.name=demo") {
				t.Fatalf("named mcpserver query = %v", c.Args)
			}
			if !strings.Contains(joined, ".items") {
				t.Fatalf("named mcpserver query dropped .items JSONPath: %v", c.Args)
			}
		}
		if contains(c.Args, "pods") {
			sawPods = true
			if !contains(c.Args, core.SelectorManagedBy+",app=demo") && !(contains(c.Args, core.SelectorManagedBy) && contains(c.Args, "app=demo")) {
				t.Fatalf("named pod selector = %v", c.Args)
			}
		}
	}
	if !sawServer || !sawPods {
		t.Fatalf("missing kube queries: %v", mock.Commands)
	}
}

func TestKubeNamedServerStatusMissingNameErrors(t *testing.T) {
	isolateServerTestEnv(t)
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			return &core.MockCommand{Args: spec.Args, OutputData: []byte("")}
		},
	}
	mgr := newKubeTestServerManager(core.NewTestKubectlClient(mock))
	_, _, err := executeServerCommand(t, mgr, "status", "missing", "--namespace", "test-ns", "--use-kube")
	if err == nil {
		t.Fatal("expected missing named server error")
	}
	if !strings.Contains(err.Error(), "missing") && !strings.Contains(strings.ToLower(err.Error()), "not found") {
		t.Fatalf("error = %v", err)
	}
	for _, c := range mock.Commands {
		if contains(c.Args, "-n") && !contains(c.Args, "test-ns") {
			t.Fatalf("named status fell back to another namespace: %v", c.Args)
		}
	}
}

func TestAPIServerLogsDefaultWindowAndNoKubeFallback(t *testing.T) {
	isolateServerTestEnv(t)
	var seen urlQuery
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/runtime/observability/logs/query" {
			t.Fatalf("path = %s", r.URL.Path)
		}
		seen = urlQuery(r.URL.Query())
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"namespace":"mcp-servers-org","server":"demo","start":"2026-12-24T09:00:00Z","end":"2026-12-24T10:00:00Z","limit":100,"returned":2,"limit_reached":false,"entries":[{"timestamp":"200","line":"second","pod":"p2","container":"c"},{"timestamp":"100","line":"first","pod":"p1","container":"c"}]}`))
	}))
	defer api.Close()
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, api.URL)

	mock := &core.MockExecutor{}
	mgr := NewServerManager(core.NewTestKubectlClient(mock), zap.NewNop())
	stdout, stderr, err := executeServerCommand(t, mgr, "logs", "demo")
	if err != nil {
		t.Fatalf("logs: %v\nstderr=%s", err, stderr)
	}
	if seen.Get("end") != "" {
		t.Fatalf("unspecified end was sent: %v", seen)
	}
	if seen.Get("limit") == "200" {
		t.Fatalf("kube default tail overrode API default: %v", seen)
	}
	first := strings.Index(stdout, "first")
	second := strings.Index(stdout, "second")
	if first < 0 || second < 0 || first > second {
		t.Fatalf("text logs not oldest-first: %q", stdout)
	}
	if !strings.Contains(stdout, "p1") || !strings.Contains(stdout, "100") {
		t.Fatalf("text logs missing timestamp/pod: %q", stdout)
	}
	if len(mock.Commands) != 0 {
		t.Fatalf("API logs called kubectl: %v", mock.Commands)
	}
}

type urlQuery interface {
	Get(string) string
}

func TestAPIServerLogsMissingMetadataDoesNotPrintLines(t *testing.T) {
	isolateServerTestEnv(t)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"namespace":"mcp-servers-org","server":"demo","entries":[{"timestamp":"1","line":"should-not-print"}]}`))
	}))
	defer api.Close()
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, api.URL)
	mgr := NewServerManager(core.NewTestKubectlClient(&core.MockExecutor{}), zap.NewNop())
	stdout, _, err := executeServerCommand(t, mgr, "logs", "demo")
	if err == nil {
		t.Fatal("expected bounded log support error")
	}
	if !strings.Contains(err.Error(), "bounded log support") {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(stdout, "should-not-print") {
		t.Fatalf("printed logs before contract check: %q", stdout)
	}
}

func TestAPIServerLogsFlagRules(t *testing.T) {
	isolateServerTestEnv(t)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("API should not be called for invalid flags: %s", r.URL.RawQuery)
	}))
	defer api.Close()
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, api.URL)
	mgr := NewServerManager(core.NewTestKubectlClient(&core.MockExecutor{}), zap.NewNop())

	if _, _, err := executeServerCommand(t, mgr, "logs", "demo", "--follow"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "follow") {
		t.Fatalf("follow error = %v", err)
	}
	if _, _, err := executeServerCommand(t, mgr, "logs", "demo", "--previous"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "previous") {
		t.Fatalf("previous error = %v", err)
	}
	if _, _, err := executeServerCommand(t, mgr, "logs", "demo", "--tail", "-1"); err == nil {
		t.Fatal("expected --tail=-1 rejection")
	}
	if _, _, err := executeServerCommand(t, mgr, "logs", "demo", "--tail", "20", "--limit", "30"); err == nil {
		t.Fatal("expected --tail and --limit to be mutually exclusive")
	}
}

func TestAPILogOptionsRejectExplicitEmptyValues(t *testing.T) {
	for _, req := range []serverLogsRequest{
		{SinceChanged: true, Since: ""}, {StartChanged: true, Start: " "},
		{EndChanged: true, End: ""}, {OutputChanged: true, Output: " "},
	} {
		if _, _, err := buildAPILogsQuery(req, "team", "demo"); err == nil {
			t.Fatalf("explicit empty flag silently selected default: %+v", req)
		}
	}
}

func TestNamedStatusRejectsEmptyArgumentWithoutListingNamespace(t *testing.T) {
	isolateServerTestEnv(t)
	mock := &core.MockExecutor{}
	mgr := newKubeTestServerManager(core.NewTestKubectlClient(mock))
	if _, _, err := executeServerCommand(t, mgr, "status", " ", "--use-kube"); err == nil {
		t.Fatal("empty server name fell back to namespace status")
	}
	if len(mock.Commands) != 0 {
		t.Fatal("invalid named status reached Kubernetes")
	}
}

func TestAPIServerLogsMapsExplicitTailAndJSON(t *testing.T) {
	isolateServerTestEnv(t)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("limit") != "25" {
			t.Fatalf("limit = %q", r.URL.Query().Get("limit"))
		}
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"namespace":"mcp-servers-org","server":"demo","start":"2026-12-24T09:00:00Z","end":"2026-12-24T10:00:00Z","limit":25,"returned":1,"limit_reached":true,"entries":[{"timestamp":"1","line":"hello\u0007world","pod":"p","container":"c"}]}`))
	}))
	defer api.Close()
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, api.URL)
	mgr := NewServerManager(core.NewTestKubectlClient(&core.MockExecutor{}), zap.NewNop())

	stdout, stderr, err := executeServerCommand(t, mgr, "logs", "demo", "--tail", "25", "--output", "json")
	if err != nil {
		t.Fatalf("json logs: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("JSON stdout = %q: %v", stdout, err)
	}
	if payload["limit_reached"] != true {
		t.Fatalf("json payload = %#v", payload)
	}
	if strings.Contains(stdout, "Window") {
		t.Fatalf("JSON stdout contained notices: %q", stdout)
	}
	_ = stderr

	stdout, _, err = executeServerCommand(t, mgr, "logs", "demo", "--tail", "25")
	if err != nil {
		t.Fatalf("text logs: %v", err)
	}
	if strings.Contains(stdout, "\u0007") {
		t.Fatalf("control character survived text output: %q", stdout)
	}
}

func TestKubeServerLogsRejectAPIOnlyFlags(t *testing.T) {
	isolateServerTestEnv(t)
	mock := &core.MockExecutor{}
	mgr := newKubeTestServerManager(core.NewTestKubectlClient(mock))
	if _, _, err := executeServerCommand(t, mgr, "logs", "demo", "--use-kube", "--start", "2026-12-24T10:00:00Z"); err == nil {
		t.Fatal("expected kube rejection of --start")
	}
	if len(mock.Commands) != 0 {
		t.Fatalf("rejected kube flags still called kubectl: %v", mock.Commands)
	}
	if _, _, err := executeServerCommand(t, mgr, "logs", "demo", "--use-kube", "--tail", "200"); err != nil {
		t.Fatalf("kube logs: %v", err)
	}
	if !contains(mock.LastCommand().Args, "--tail") || !contains(mock.LastCommand().Args, "200") {
		t.Fatalf("kube tail args = %v", mock.LastCommand().Args)
	}
}

func TestAPILogsAndMetricsDenialDoesNotFallBackToKube(t *testing.T) {
	isolateServerTestEnv(t)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"server not found"}`, http.StatusNotFound)
	}))
	defer api.Close()
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, api.URL)

	mock := &core.MockExecutor{}
	mgr := NewServerManager(core.NewTestKubectlClient(mock), zap.NewNop())
	if _, _, err := executeServerCommand(t, mgr, "logs", "secret"); err == nil {
		t.Fatal("expected logs denial")
	}
	if _, _, err := executeServerCommand(t, mgr, "metrics", "secret"); err == nil {
		t.Fatal("expected metrics denial")
	}
	if len(mock.Commands) != 0 {
		t.Fatalf("API denial fell back to kubectl: %v", mock.Commands)
	}
}

func TestServerMetricsAPIAndKubeGuidance(t *testing.T) {
	isolateServerTestEnv(t)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/api/v1/runtime/observability/metrics":
			_, _ = w.Write([]byte(`{"window":"1h","tools_call_rate_per_second":1.25,"tools_call_p95_seconds":null,"upstream_5xx_rate_per_second":0.1,"policy_deny_count":4,"slowest_tool":"echo"}`))
		case "/api/v1/runtime/observability/links":
			_, _ = w.Write([]byte(`{"namespace":"mcp-servers-org","server":"demo","prometheus":{"direct_admin_only":true,"queries":[{"id":"tools_call_rate","name":"tools/call rate","description":"Gateway tools/call rate","url":"/api/v1/runtime/observability/prometheus/query?query_id=tools_call_rate"}]},"grafana":{"available":false,"direct_admin_only":true,"reason":"Grafana requires an admin account unless tenant-aware dashboard access is configured"}}`))
		default:
			t.Fatalf("unexpected metrics path %s", r.URL.Path)
		}
	}))
	defer api.Close()
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, api.URL)
	mock := &core.MockExecutor{}
	mgr := NewServerManager(core.NewTestKubectlClient(mock), zap.NewNop())

	stdout, stderr, err := executeServerCommand(t, mgr, "metrics", "demo")
	if err != nil {
		t.Fatalf("metrics: %v", err)
	}
	if !strings.Contains(stdout, "1h") || !strings.Contains(stdout, "1.25") || !strings.Contains(strings.ToLower(stdout), "unavailable") {
		t.Fatalf("metrics text = %q", stdout)
	}
	if strings.Contains(strings.ToLower(stdout+stderr), "prometheus.mcp-observability") {
		t.Fatalf("raw prometheus backend exposed: %q %q", stdout, stderr)
	}
	if !strings.Contains(stdout, "Grafana requires an admin account") {
		t.Fatalf("grafana reason missing: %q", stdout)
	}

	stdout, _, err = executeServerCommand(t, mgr, "metrics", "demo", "--links-only", "--output", "json")
	if err != nil {
		t.Fatalf("links json: %v", err)
	}
	if !strings.Contains(stdout, api.URL) && !strings.Contains(stdout, "/api/v1/runtime/observability/prometheus/query") {
		t.Fatalf("resolved links missing: %q", stdout)
	}

	if _, _, err := executeServerCommand(t, mgr, "metrics", "demo", "--use-kube"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "platform api") {
		t.Fatalf("kube metrics error = %v", err)
	}
	if len(mock.Commands) != 0 {
		t.Fatalf("metrics used kubectl: %v", mock.Commands)
	}
}

func TestSanitizeLogTextPreservesTabAndLongLines(t *testing.T) {
	isolateServerTestEnv(t)
	long := strings.Repeat("x", 4096)
	got := sanitizeLogText("a\tb\u0007c\u0085d\u007fe\n" + long)
	if !strings.Contains(got, "a\tb") {
		t.Fatalf("tab was removed: %q", got)
	}
	if strings.ContainsAny(got, "\u0007\u0085\u007f") {
		t.Fatalf("control characters remain: %q", got)
	}
	if !strings.Contains(got, long) {
		t.Fatal("long log line was truncated")
	}
}
