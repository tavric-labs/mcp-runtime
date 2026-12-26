package cluster

import (
	"bytes"
	"strings"
	"testing"

	"go.uber.org/zap"

	"mcp-runtime/internal/cli/core"
)

func captureCLIPrinter(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	orig := core.DefaultPrinter.Writer
	core.DefaultPrinter.Writer = &buf
	t.Cleanup(func() { core.DefaultPrinter.Writer = orig })
	return &buf
}

// TestClusterProvisionDryRunRunsNoCommands drives `cluster provision --dry-run`
// through cobra: it must print the plan and exit 0 without running kind,
// docker, kubectl or any cloud CLI.
func TestClusterProvisionDryRunRunsNoCommands(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantOutput []string
	}{
		{
			name:       "kind",
			args:       []string{"provision", "--provider", "kind", "--name", "qa-dry-run", "--nodes", "2", "--dry-run"},
			wantOutput: []string{"kind create cluster --name qa-dry-run", "role: control-plane", "role: worker", "no cluster created"},
		},
		{
			name:       "eks",
			args:       []string{"provision", "--provider", "eks", "--name", "qa-dry-run", "--region", "us-west-1", "--nodes", "1", "--dry-run"},
			wantOutput: []string{"eksctl", "qa-dry-run"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := captureCLIPrinter(t)
			mock := &core.MockExecutor{}
			mgr := NewClusterManager(core.NewTestKubectlClient(mock), mock, zap.NewNop())
			cmd := NewWithManager(mgr)
			cmd.SetArgs(tt.args)
			cmd.SilenceUsage = true
			cmd.SilenceErrors = true

			if err := cmd.Execute(); err != nil {
				t.Fatalf("dry-run provision returned error: %v", err)
			}
			if strings.TrimSpace(out.String()) == "" {
				t.Fatal("dry-run printed nothing")
			}
			for _, want := range tt.wantOutput {
				if !strings.Contains(out.String(), want) {
					t.Errorf("output missing %q:\n%s", want, out.String())
				}
			}
			if len(mock.Commands) != 0 {
				t.Fatalf("dry-run executed commands: %+v", mock.Commands)
			}
		})
	}
}
