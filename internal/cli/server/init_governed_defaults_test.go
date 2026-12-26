package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/zap"

	"mcp-runtime/internal/cli/core"
)

// TestInitServerWritesGovernedDefaultsToYAML asserts the raw servers.yaml that
// `server init` writes with its flag defaults (policy-mode allow-list,
// default-decision deny). It replaces the grep-based check that used to run in
// test/e2e/qa-e2e.sh.
func TestInitServerWritesGovernedDefaultsToYAML(t *testing.T) {
	dir := t.TempDir()
	mgr := NewServerManager(core.NewTestKubectlClient(&core.MockExecutor{}), zap.NewNop())

	if err := mgr.InitServer("e2e-init-check", dir, "", "v0.0.1", "tenant", "allow-list", "deny", true, 8088,
		[]string{"aaa-ping"}, []string{"slugify:medium:read"}, "", true); err != nil {
		t.Fatalf("InitServer() error = %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "servers.yaml"))
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	for _, want := range []string{
		"defaultDecision: deny",
		"required: true",
		"enabled: true",
		"sideEffect: read",
		"requiredTrust: low",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("servers.yaml missing %q:\n%s", want, raw)
		}
	}
}
