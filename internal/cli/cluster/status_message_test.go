package cluster

import (
	"errors"
	"strings"
	"testing"

	"go.uber.org/zap"

	"mcp-runtime/internal/cli/core"
)

func TestCheckClusterStatusExplainsUnreachableCluster(t *testing.T) {
	mock := &core.MockExecutor{
		DefaultOutput: []byte("E0101 noise\nThe connection to the server 127.0.0.1:1 was refused\n"),
		DefaultErr:    errors.New("exit status 1"),
	}
	mgr := NewClusterManager(core.NewTestKubectlClient(mock), mock, zap.NewNop())

	err := mgr.CheckClusterStatus()
	if !errors.Is(err, core.ErrClusterNotAccessible) {
		t.Fatalf("error = %v", err)
	}
	for _, want := range []string{
		"cluster not accessible",
		"127.0.0.1:1 was refused",
		"mcp-runtime cluster doctor",
		"mcp-runtime status",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not contain %q", err, want)
		}
	}
}

func TestStatusWarningNamesNextStep(t *testing.T) {
	got := statusWarning("Failed to get MCP CRD", errors.New("exit status 1"), "run setup")
	for _, want := range []string{"Failed to get MCP CRD: exit status 1", "run setup"} {
		if !strings.Contains(got, want) {
			t.Fatalf("statusWarning() = %q, want %q", got, want)
		}
	}
}
