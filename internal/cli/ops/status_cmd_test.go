package ops_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"go.uber.org/zap"

	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/cli/ops"
	"mcp-runtime/internal/cli/platformstatus"
)

func runOpsCommand(t *testing.T, mock *core.MockExecutor, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	orig := core.DefaultPrinter.Writer
	core.DefaultPrinter.Writer = &out
	t.Cleanup(func() { core.DefaultPrinter.Writer = orig })

	mgr := ops.NewManager(core.NewTestKubectlClient(mock), zap.NewNop())
	cmd := ops.NewWithManager(mgr)
	cmd.SetArgs(args)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	err := cmd.Execute()
	return out.String(), err
}

// healthyKubectl answers every probe `ops status` makes as a ready platform.
func healthyKubectl() *core.MockExecutor {
	return &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			out := "1/1"
			if contains(spec.Args, "namespace") {
				out = core.ComponentNamespace("analytics-api")
			}
			return &core.MockCommand{Args: spec.Args, OutputData: []byte(out)}
		},
	}
}

func TestOpsStatusCommandListsEveryWorkloadWithReadiness(t *testing.T) {
	mock := healthyKubectl()
	out, err := runOpsCommand(t, mock, "status")
	if err != nil {
		t.Fatalf("ops status: %v", err)
	}
	if !strings.Contains(out, "MCP Platform Stack Status") {
		t.Errorf("missing status header:\n%s", out)
	}
	for _, w := range platformstatus.DefaultPlatformStatusWorkloads {
		if !strings.Contains(out, w.Component) {
			t.Errorf("status table missing component %q:\n%s", w.Component, out)
		}
	}
	if !strings.Contains(out, "Ready: 1/1") {
		t.Errorf("status table missing readiness detail:\n%s", out)
	}
	var workloadProbes int
	for _, c := range mock.Commands {
		if len(c.Args) > 0 && c.Args[0] == "get" && !contains(c.Args, "namespace") {
			workloadProbes++
		}
		if len(c.Args) > 0 && (c.Args[0] == "delete" || c.Args[0] == "apply" || c.Args[0] == "patch" || c.Args[0] == "rollout") {
			t.Errorf("ops status must be read-only, ran %v", c.Args)
		}
	}
	if want := len(platformstatus.DefaultPlatformStatusWorkloads); workloadProbes != want {
		t.Errorf("workload readiness probes = %d, want %d", workloadProbes, want)
	}
}

func TestOpsStatusCommandReportsPendingWorkload(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			out := "0/1"
			if contains(spec.Args, "namespace") {
				out = core.ComponentNamespace("analytics-api")
			}
			return &core.MockCommand{Args: spec.Args, OutputData: []byte(out)}
		},
	}
	out, err := runOpsCommand(t, mock, "status")
	if err != nil {
		t.Fatalf("ops status: %v", err)
	}
	if !strings.Contains(out, "PENDING") || !strings.Contains(out, "Ready: 0/1") {
		t.Errorf("unready workloads must show PENDING:\n%s", out)
	}
}

func TestOpsStatusCommandFailsWithoutAdminClusterAccess(t *testing.T) {
	mock := &core.MockExecutor{DefaultErr: errors.New("connection refused")}
	_, err := runOpsCommand(t, mock, "status")
	if err == nil || !strings.Contains(err.Error(), "ops commands require admin cluster access") {
		t.Fatalf("error = %v, want admin cluster access guidance", err)
	}
}

func TestOpsEventsAndLogsCommandsBuildKubectlReadQueries(t *testing.T) {
	t.Run("events", func(t *testing.T) {
		mock := &core.MockExecutor{}
		if _, err := runOpsCommand(t, mock, "events"); err != nil {
			t.Fatalf("ops events: %v", err)
		}
		var events int
		for _, c := range mock.Commands {
			if len(c.Args) >= 2 && c.Args[0] == "get" && c.Args[1] == "events" {
				events++
				if !contains(c.Args, "--sort-by=.lastTimestamp") {
					t.Errorf("events not sorted oldest first: %v", c.Args)
				}
			}
		}
		if events == 0 {
			t.Fatalf("no kubectl get events issued: %+v", mock.Commands)
		}
	})
	t.Run("logs api --tail 20", func(t *testing.T) {
		mock := &core.MockExecutor{}
		if _, err := runOpsCommand(t, mock, "logs", "api", "--tail", "20"); err != nil {
			t.Fatalf("ops logs: %v", err)
		}
		last := mock.LastCommand()
		for _, want := range []string{"logs", "-n", core.ComponentNamespace("platform-api"), "app=mcp-platform-api", "--tail", "20"} {
			if !contains(last.Args, want) {
				t.Errorf("logs args missing %q: %v", want, last.Args)
			}
		}
		if contains(last.Args, "-f") {
			t.Errorf("logs must not follow unless asked: %v", last.Args)
		}
	})
	t.Run("logs unknown component", func(t *testing.T) {
		mock := &core.MockExecutor{}
		_, err := runOpsCommand(t, mock, "logs", "nope")
		if err == nil || !strings.Contains(err.Error(), "unknown platform component") {
			t.Fatalf("error = %v, want unknown component", err)
		}
	})
}
