package server

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"mcp-runtime/internal/cli/authfile"
	"mcp-runtime/internal/cli/core"
)

func captureStderr(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	orig := os.Stderr
	f, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	os.Stderr = f
	t.Cleanup(func() { os.Stderr = orig })
	runErr := fn()
	os.Stderr = orig
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(data), runErr
}

func usabilityPlatform(t *testing.T, handler http.HandlerFunc) *ServerManager {
	t.Helper()
	api := httptest.NewServer(handler)
	t.Cleanup(api.Close)
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
	t.Setenv(authfile.EnvAPIToken, "token-1")
	t.Setenv(authfile.EnvAPIURL, api.URL)
	return NewServerManager(core.NewTestKubectlClient(&core.MockExecutor{}), zap.NewNop())
}

func TestListServersEmptyHint(t *testing.T) {
	mgr := usabilityPlatform(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"servers":[]}`))
	})
	for namespace, want := range map[string]string{
		"":                "No servers found. Publish one: mcp-runtime server init <name>",
		"mcp-servers-org": "No servers match these filters. Remove the filters to see all.",
	} {
		var stdout string
		stderr, err := captureStderr(t, func() error {
			stdout = captureStdout(t, func() error { return mgr.ListServers(namespace, "", "") })
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stderr, want) || strings.Contains(stdout, "No servers") {
			t.Fatalf("namespace %q: stdout=%q stderr=%q", namespace, stdout, stderr)
		}
	}
}

func TestDeployServerReportsWaitAndNextSteps(t *testing.T) {
	mgr := usabilityPlatform(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/runtime/teams/core":
			_, _ = w.Write([]byte(`{"team":{"slug":"core","namespace":"mcp-team-core"}}`))
		case r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"server":{"name":"demo","namespace":"mcp-team-core"}}`))
		default:
			_, _ = w.Write([]byte(`{"servers":[{"name":"demo","namespace":"mcp-team-core","ready":"True","status":"Ready"}]}`))
		}
	})
	origCfg := core.DefaultCLIConfig
	core.DefaultCLIConfig = &core.CLIConfig{DeploymentTimeout: 2 * time.Second}
	t.Cleanup(func() { core.DefaultCLIConfig = origCfg })
	var printed bytes.Buffer
	setDefaultPrinterWriter(t, &printed)

	stderr, err := captureStderr(t, func() error {
		return mgr.DeployServer("demo", "", "core", "tenant", "demo", "v1", 1, 8088, 80, "", ".mcp", false)
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Applied demo in mcp-team-core. Waiting for it to become ready (up to 2s)...",
		"Next: mcp-runtime server status --namespace mcp-team-core",
		"mcp-runtime server connect-config demo --namespace mcp-team-core --client claude",
		"mcp-runtime access grant init --help",
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr missing %q:\n%s", want, stderr)
		}
	}
}

func TestConnectConfigGuidance(t *testing.T) {
	t.Run("not found names team namespaces", func(t *testing.T) {
		mgr := usabilityPlatform(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"servers":[]}`))
		})
		err := mgr.ConnectConfig("demo", "mcp-servers-org", "claude", "text")
		if err == nil || !strings.Contains(err.Error(), `server "demo" not found in namespace "mcp-servers-org"`) ||
			!strings.Contains(err.Error(), "Team servers live in mcp-team-<slug>") {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("missing credentials keep the cause", func(t *testing.T) {
		t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
		t.Setenv(authfile.EnvAPIToken, "")
		t.Setenv(authfile.EnvAPIURL, "")
		mgr := NewServerManager(core.NewTestKubectlClient(&core.MockExecutor{}), zap.NewNop())
		err := mgr.ConnectConfig("demo", "", "claude", "text")
		if !errors.Is(err, authfile.ErrNotFound) || !strings.Contains(err.Error(), "mcp-runtime auth login") {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestMissingMetadataHint(t *testing.T) {
	const hint = "Run `mcp-runtime server init <name>` first, or pass --metadata-dir or --metadata-file"
	missing := filepath.Join(t.TempDir(), "absent")

	_, _, err := loadMetadataForValidate(missing, "")
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), hint) {
		t.Fatalf("validate error = %v", err)
	}

	mgr := NewServerManager(core.NewTestKubectlClient(&core.MockExecutor{}), zap.NewNop())
	err = mgr.GenerateManifests("", missing, t.TempDir())
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), hint) {
		t.Fatalf("generate error = %v", err)
	}

	var printed bytes.Buffer
	setDefaultPrinterWriter(t, &printed)
	err = mgr.GenerateManifests("", t.TempDir(), t.TempDir())
	if !errors.Is(err, core.ErrNoServersInMetadata) || !strings.Contains(err.Error(), hint) {
		t.Fatalf("empty metadata error = %v", err)
	}
}

func TestUntargetableImageWarning(t *testing.T) {
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
	t.Setenv(authfile.EnvAPIToken, "")
	var printed bytes.Buffer
	setDefaultPrinterWriter(t, &printed)

	warnIfInClusterRegistryWithoutLogin("registry.example.com")
	if printed.Len() != 0 {
		t.Fatalf("unexpected warning: %s", printed.String())
	}
	warnIfInClusterRegistryWithoutLogin("registry.registry.svc.cluster.local:5000")
	if !strings.Contains(printed.String(), "Not logged in") {
		t.Fatalf("warning missing: %q", printed.String())
	}
}

func TestNamespaceHintErrAddsTeamHintOnlyForDefaultNamespace(t *testing.T) {
	base := errors.New("API 404: server not found")
	got := namespaceHintErr(base, core.DefaultServerNamespace)
	if !errors.Is(got, base) {
		t.Fatalf("hinted error must keep the original in its chain: %v", got)
	}
	if !strings.Contains(got.Error(), "mcp-team-<slug>") || !strings.Contains(got.Error(), "server list") {
		t.Fatalf("expected the team namespace hint, got %q", got)
	}
	if other := namespaceHintErr(base, "mcp-team-acme"); other != base {
		t.Fatalf("non-default namespace must not be rewritten: %v", other)
	}
	server := errors.New("API 500: boom")
	if other := namespaceHintErr(server, core.DefaultServerNamespace); other != server {
		t.Fatalf("only 403/404 get the hint: %v", other)
	}
}

func TestGetServerNotFoundInDefaultNamespaceHintsTeamNamespace(t *testing.T) {
	mgr := usabilityPlatform(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"server not found"}`))
	})
	err := mgr.GetServer("payments", core.DefaultServerNamespace)
	if err == nil || !strings.Contains(err.Error(), "mcp-team-<slug>") {
		t.Fatalf("expected team namespace hint, got %v", err)
	}
}

func TestServerStatusNamedPrintsNextStepHint(t *testing.T) {
	mgr := usabilityPlatform(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"name":"payments","namespace":"mcp-team-acme","ready":"1/1","status":"Running"}`))
	})
	var stdout string
	stderr, err := captureStderr(t, func() error {
		var runErr error
		stdout = captureStdout(t, func() error { runErr = mgr.ServerStatus("mcp-team-acme", "payments"); return runErr })
		return runErr
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = stdout
	if !strings.Contains(stderr, "server logs payments --namespace mcp-team-acme") || !strings.Contains(stderr, "server metrics payments --namespace mcp-team-acme") {
		t.Fatalf("expected logs/metrics hint with real name and namespace, got %q", stderr)
	}
}

func TestCreateServerWithoutImageSaysHowToFixIt(t *testing.T) {
	err := newKubeTestServerManager(core.NewTestKubectlClient(&core.MockExecutor{})).CreateServer("my-server", "ns", "", "latest")
	if !errors.Is(err, core.ErrImageRequired) || !strings.Contains(err.Error(), "--image") || !strings.Contains(err.Error(), "--file") {
		t.Fatalf("got %v", err)
	}
}

func TestNoServersMessageExplainsTeamNamespaces(t *testing.T) {
	msg := noServersInNamespaceMessage("mcp-servers-org")
	for _, want := range []string{"mcp-servers-org", "mcp-team-<slug>", "server list", "--namespace"} {
		if !strings.Contains(msg, want) {
			t.Errorf("%q missing %q", msg, want)
		}
	}
}

func TestValidateCountsErrorsAndWarningsSeparately(t *testing.T) {
	dir := t.TempDir()
	meta := filepath.Join(dir, "servers.yaml")
	if err := os.WriteFile(meta, []byte("version: v1\nservers:\n  - name: payments\n    image: example/payments\n    port: 8080\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := newValidateCmd()
	cmd.SetArgs([]string{"--metadata-file", meta, "--grant-file", filepath.Join(dir, "missing.yaml")})
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	var err error
	captureStdout(t, func() error {
		_, _ = captureStderr(t, func() error { err = cmd.Execute(); return nil })
		return nil
	})
	want := "validation found 1 error(s) and 1 warning(s) - fix the errors before deploying"
	if err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
}

func TestServerLogsAndMetricsNotFoundHintTeamNamespace(t *testing.T) {
	mgr := usabilityPlatform(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"forbidden"}`))
	})
	err := mgr.viewServerLogsAPI(serverLogsRequest{Name: "payments", Namespace: core.DefaultServerNamespace})
	if err == nil || !strings.Contains(err.Error(), "mcp-team-<slug>") {
		t.Fatalf("logs: expected team hint, got %v", err)
	}
	err = mgr.ServerMetrics("payments", core.DefaultServerNamespace, "text", false)
	if err == nil || !strings.Contains(err.Error(), "mcp-team-<slug>") {
		t.Fatalf("metrics: expected team hint, got %v", err)
	}
}
