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
			stdout = captureStdout(t, func() error { return mgr.ListServers(namespace, "") })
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
