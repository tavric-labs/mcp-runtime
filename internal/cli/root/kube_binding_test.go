package root

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"go.uber.org/zap"
	"mcp-runtime/internal/cli/core"
)

func TestKubeBindingAcrossInvocations(t *testing.T) {
	t.Setenv("MCP_RUNTIME_CONFIG_DIR", t.TempDir())
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "ambient"))
	path := filepath.Join(t.TempDir(), "production")
	fixture := "apiVersion: v1\nkind: Config\ncurrent-context: local\nclusters:\n- name: prod\n  cluster:\n    server: https://production.invalid\ncontexts:\n- name: production\n  context:\n    cluster: prod\n- name: local\n  context:\n    cluster: prod\n"
	if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	exec := &core.MockExecutor{}
	client, err := core.NewKubectlClient(exec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(core.SwapDefaultKubectlClient(client))
	run := func(args ...string) (string, error) {
		cmd := &cobra.Command{Use: "mcp-runtime", SilenceUsage: true, SilenceErrors: true}
		var output bytes.Buffer
		cmd.SetOut(&output)
		cmd.SetErr(&output)
		AddCommands(cmd, zap.NewNop())
		cmd.SetArgs(args)
		err := cmd.Execute()
		return output.String(), err
	}
	if _, err := run("cluster", "bind", "--kubeconfig", path, "--context", "production"); err != nil {
		t.Fatal(err)
	}
	if len(exec.Commands) != 0 {
		t.Fatal("binding must not contact or mutate a cluster")
	}
	if _, err := run("server", "list", "--use-kube"); err != nil {
		t.Fatal(err)
	}
	args := strings.Join(exec.LastCommand().Args, " ")
	if !strings.Contains(args, "--kubeconfig="+path) || !strings.Contains(args, "--context=production") {
		t.Fatalf("bound command used wrong target: %s", args)
	}
	if _, err := run("access", "grant", "list", "--use-kube"); err != nil {
		t.Fatal(err)
	}
	args = strings.Join(exec.LastCommand().Args, " ")
	if !strings.Contains(args, "--kubeconfig="+path) || !strings.Contains(args, "--context=production") {
		t.Fatalf("nested access command used wrong target: %s", args)
	}
	// The per-invocation override must not leak into other kubectl workflows.
	exec.Reset()
	if err := client.Run([]string{"get", "nodes"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(exec.LastCommand().Args, " "), "--kubeconfig") {
		t.Fatal("binding leaked outside --use-kube")
	}
	// Binding never changes the kubeconfig's own current-context.
	data, err := os.ReadFile(path)
	if err != nil || string(data) != fixture {
		t.Fatal("binding modified the source kubeconfig")
	}
	if _, err := run("cluster", "bind", "--kubeconfig", path, "--context", "missing"); err == nil {
		t.Fatal("accepted missing context")
	}
	if output, err := run("cluster", "binding"); err != nil || !strings.Contains(output, "production") {
		t.Fatalf("binding lost: %s %v", output, err)
	}
	exec.Reset()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := run("server", "list", "--use-kube"); err == nil {
		t.Fatal("missing bound kubeconfig silently fell back")
	}
	if len(exec.Commands) != 0 {
		t.Fatal("invalid binding reached kubectl")
	}
	if _, err := run("server", "list"); err != nil && strings.Contains(err.Error(), "binding") {
		t.Fatalf("platform mode loaded binding: %v", err)
	}
	if _, err := run("cluster", "unbind"); err != nil {
		t.Fatal(err)
	}
	if _, err := run("server", "list", "--use-kube"); err != nil {
		t.Fatal(err)
	}
	args = strings.Join(exec.LastCommand().Args, " ")
	if strings.Contains(args, "--kubeconfig") || strings.Contains(args, "--context") {
		t.Fatalf("unbind retained target: %s", args)
	}
}
