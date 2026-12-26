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
//
// The flag values are passed to InitServer directly, not through the binary.
// The flag defaults themselves (--default-decision deny, --policy-mode
// allow-list, --scope tenant, --session-required true) are pinned by the
// server_init_help golden under test/golden/cli/testdata. The "required: true"
// and "enabled: true" checks are substring matches, as the old grep was.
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
