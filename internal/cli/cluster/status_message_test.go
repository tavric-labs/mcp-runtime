package cluster

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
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

func statusMockFailing(failing ...string) *core.MockExecutor {
	return &core.MockExecutor{
		DefaultOutput: []byte("ok"),
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args, OutputData: []byte("ok")}
			for _, f := range failing {
				if strings.Contains(strings.Join(spec.Args, " "), f) {
					cmd.RunErr = errors.New("NotFound")
				}
			}
			return cmd
		},
	}
}

func TestCheckClusterStatusFailsWhenCRDOrOperatorMissing(t *testing.T) {
	cases := []struct {
		name    string
		failing []string
		want    []string
	}{
		{"crd", []string{"get crd"}, []string{"MCPServer CRD"}},
		{"operator", []string{"get pods"}, []string{"operator pods"}},
		{"both", []string{"get crd", "get pods"}, []string{"MCPServer CRD", "operator pods"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mock := statusMockFailing(tc.failing...)
			mgr := NewClusterManager(core.NewTestKubectlClient(mock), mock, zap.NewNop())
			err := mgr.CheckClusterStatus()
			if err == nil {
				t.Fatal("expected error")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Fatalf("error %q missing %q", err, w)
				}
			}
		})
	}
}

func TestCheckClusterStatusHealthyReturnsNil(t *testing.T) {
	mock := statusMockFailing()
	mgr := NewClusterManager(core.NewTestKubectlClient(mock), mock, zap.NewNop())
	if err := mgr.CheckClusterStatus(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestClusterDoctorAndDiagnosticsAcceptKubeTarget(t *testing.T) {
	for _, name := range []string{"doctor", "diagnostics"} {
		t.Run(name, func(t *testing.T) {
			kc := filepath.Join(t.TempDir(), "kubeconfig")
			if err := os.WriteFile(kc, []byte("apiVersion: v1\nkind: Config\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("KUBECONFIG", "")
			// Fail use-context so the command stops before running any checks.
			mock := &core.MockExecutor{DefaultRunErr: errors.New("stop after context selection")}
			mgr := NewClusterManager(core.NewTestKubectlClient(mock), mock, zap.NewNop())
			var cmd *cobra.Command
			if name == "doctor" {
				cmd = newClusterDoctorCmd(mgr)
			} else {
				cmd = newClusterDiagnosticsCmd(mgr)
			}
			for _, f := range []string{"kubeconfig", "context"} {
				if cmd.Flags().Lookup(f) == nil {
					t.Fatalf("%s missing --%s", name, f)
				}
			}
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs([]string{"--kubeconfig", kc, "--context", "kind-test"})
			if err := cmd.Execute(); !errors.Is(err, core.ErrSetContextFailed) {
				t.Fatalf("error = %v", err)
			}
			if got := os.Getenv("KUBECONFIG"); got != kc {
				t.Fatalf("KUBECONFIG = %q, want %q", got, kc)
			}
			if !hasCommand(mock.Commands, "kubectl", "config", "use-context", "kind-test") {
				t.Fatalf("context not selected: %v", mock.Commands)
			}
		})
	}
}

func TestClusterDoctorRejectsUnreadableKubeconfig(t *testing.T) {
	mock := &core.MockExecutor{DefaultOutput: []byte("ok")}
	mgr := NewClusterManager(core.NewTestKubectlClient(mock), mock, zap.NewNop())
	cmd := newClusterDoctorCmd(mgr)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"--kubeconfig", filepath.Join(t.TempDir(), "missing")})
	err := cmd.Execute()
	if !errors.Is(err, core.ErrKubeconfigNotReadable) {
		t.Fatalf("error = %v", err)
	}
	if len(mock.Commands) != 0 {
		t.Fatalf("no checks should run: %v", mock.Commands)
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
