package admin

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"go.uber.org/zap"

	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/cli/registry"
)

func TestAdminRegistryPushRequiresClusterAccess(t *testing.T) {
	mock := &core.MockExecutor{
		CommandFunc: func(spec core.ExecSpec) *core.MockCommand {
			cmd := &core.MockCommand{Args: spec.Args}
			if spec.Name == "kubectl" {
				cmd.OutputData = []byte("Unable to connect to the server")
				cmd.OutputErr = context.Canceled
			}
			return cmd
		},
	}
	mgr := registry.NewRegistryManager(core.NewTestKubectlClient(mock), mock, zap.NewNop())
	err := registry.RunAdminRegistryPush(context.Background(), mgr, "source:tag", "registry.example.com", "demo", "", "direct", "registry")
	if err == nil {
		t.Fatal("expected admin cluster access error")
	}
	if !strings.Contains(err.Error(), "admin registry push requires admin cluster access") {
		t.Fatalf("error = %v", err)
	}
}

func newTestAdminCommand(t *testing.T, kubectlOutput string, kubectlErr error) *cobra.Command {
	t.Helper()
	mock := &core.MockExecutor{DefaultOutput: []byte(kubectlOutput), DefaultErr: kubectlErr}
	mgr := registry.NewRegistryManager(core.NewTestKubectlClient(mock), mock, zap.NewNop())
	return NewWithManager(mgr)
}

func TestAdminCommandTree(t *testing.T) {
	root := newTestAdminCommand(t, "", nil)
	if root.Use != "admin" || !root.Hidden {
		t.Fatalf("admin command = Use %q Hidden %v, want hidden \"admin\"", root.Use, root.Hidden)
	}
	var subs []string
	for _, c := range root.Commands() {
		subs = append(subs, c.Name())
	}
	if strings.Join(subs, ",") != "registry" {
		t.Fatalf("admin subcommands = %v, want [registry]", subs)
	}

	push, _, err := root.Find([]string{"registry", "push"})
	if err != nil || push.Name() != "push" {
		t.Fatalf("registry push not found: %v", err)
	}
	wantDefaults := map[string]string{
		"image":     "",
		"name":      "",
		"scope":     "",
		"mode":      "in-cluster",
		"namespace": core.NamespaceRegistry,
	}
	for flag, want := range wantDefaults {
		f := push.Flags().Lookup(flag)
		if f == nil {
			t.Errorf("flag --%s missing", flag)
			continue
		}
		if f.DefValue != want {
			t.Errorf("flag --%s default = %q, want %q", flag, f.DefValue, want)
		}
	}
}

func TestAdminRegistryPushCommandFailsClosedWithoutClusterAccess(t *testing.T) {
	root := newTestAdminCommand(t, "Unable to connect to the server", context.Canceled)
	root.SetArgs([]string{"registry", "push", "--image", "demo:latest", "--mode", "direct"})
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	err := root.ExecuteContext(context.Background())
	if err == nil {
		t.Fatal("expected cluster access error from admin registry push")
	}
	if !strings.Contains(err.Error(), "admin registry push requires admin cluster access") {
		t.Fatalf("error = %v", err)
	}
}

func TestAdminRegistryPushCommandRejectsUnknownFlag(t *testing.T) {
	root := newTestAdminCommand(t, "", nil)
	root.SetArgs([]string{"registry", "push", "--bogus"})
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "unknown flag") {
		t.Fatalf("error = %v, want unknown flag", err)
	}
}
