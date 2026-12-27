package registry

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/zap"

	"mcp-runtime/internal/cli/core"
)

// TestRegistryProvisionDryRunChangesNothing drives `registry provision
// --dry-run` through cobra with credentials and an operator image: it must
// print the plan and exit 0 without docker login, make/docker build or push,
// kubectl, or writing the local registry config.
func TestRegistryProvisionDryRunChangesNothing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", filepath.Join(home, "mcp-config"))

	origConfig := core.DefaultCLIConfig
	t.Cleanup(func() { core.DefaultCLIConfig = origConfig })
	core.DefaultCLIConfig = &core.CLIConfig{}

	var out bytes.Buffer
	origWriter := core.DefaultPrinter.Writer
	core.DefaultPrinter.Writer = &out
	t.Cleanup(func() { core.DefaultPrinter.Writer = origWriter })

	mock := &core.MockExecutor{}
	t.Cleanup(core.SwapExecExecutor(mock))
	mgr := NewRegistryManager(core.NewTestKubectlClient(mock), mock, zap.NewNop())
	cmd := NewWithManager(mgr)
	cmd.SetArgs([]string{
		"provision",
		"--url", "registry.example.com",
		"--username", "e2e",
		"--password", "e2e",
		"--operator-image", "registry.example.com/operator:latest",
		"--dry-run",
	})
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true

	if err := cmd.Execute(); err != nil {
		t.Fatalf("dry-run provision returned error: %v", err)
	}
	for _, want := range []string{"would save registry config", "registry.example.com", "would docker login", "would build and push operator image", "no changes made"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q:\n%s", want, out.String())
		}
	}
	if len(mock.Commands) != 0 {
		t.Fatalf("dry-run executed commands: %+v", mock.Commands)
	}
	var written []string
	_ = filepath.Walk(home, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			written = append(written, p)
		}
		return nil
	})
	if len(written) != 0 {
		t.Fatalf("dry-run wrote files: %v", written)
	}
}
