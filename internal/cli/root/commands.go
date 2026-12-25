package root

import (
	"fmt"

	"github.com/spf13/cobra"
	"go.uber.org/zap"

	"mcp-runtime/internal/cli/access"
	"mcp-runtime/internal/cli/adapter"
	"mcp-runtime/internal/cli/admin"
	"mcp-runtime/internal/cli/agent"
	"mcp-runtime/internal/cli/auth"
	"mcp-runtime/internal/cli/bootstrap"
	"mcp-runtime/internal/cli/catalog"
	"mcp-runtime/internal/cli/cluster"
	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/cli/credential"
	"mcp-runtime/internal/cli/kubebinding"
	"mcp-runtime/internal/cli/ops"
	"mcp-runtime/internal/cli/registry"
	"mcp-runtime/internal/cli/server"
	"mcp-runtime/internal/cli/setup"
	"mcp-runtime/internal/cli/status"
	"mcp-runtime/internal/cli/team"
	"mcp-runtime/internal/cli/update"
	"mcp-runtime/internal/cli/user"
)

// AddCommands registers every top-level mcp-runtime command on root.
func AddCommands(root *cobra.Command, logger *zap.Logger) {
	runtime := core.NewRuntime(logger)
	clusterMgr := cluster.DefaultClusterManager(logger)

	root.AddCommand(cluster.NewWithManager(clusterMgr))
	root.AddCommand(cluster.NewGateway())
	root.AddCommand(catalog.New(runtime))
	root.AddCommand(registry.New(runtime))
	root.AddCommand(server.New(runtime))
	root.AddCommand(access.New(runtime))
	root.AddCommand(agent.New(runtime))
	root.AddCommand(adapter.New(runtime))
	root.AddCommand(admin.New(runtime))
	root.AddCommand(auth.New(runtime))
	root.AddCommand(bootstrap.New(runtime))
	root.AddCommand(setup.New(runtime, clusterMgr))
	root.AddCommand(update.New(runtime))
	root.AddCommand(status.New(runtime))
	root.AddCommand(ops.New(runtime))
	root.AddCommand(team.New(runtime))
	root.AddCommand(user.New(runtime))
	root.AddCommand(credential.New())
	wrapKubeBinding(root, runtime.KubectlClient())
}

// Apply the saved target only to explicit --use-kube invocations. Wrapping RunE
// preserves command-specific pre-run hooks and leaves API/setup workflows alone.
func wrapKubeBinding(cmd *cobra.Command, client *core.KubectlClient) {
	if cmd.RunE != nil {
		run := cmd.RunE
		cmd.RunE = func(cmd *cobra.Command, args []string) error {
			flag := cmd.Flags().Lookup("use-kube")
			if flag == nil || flag.Value.String() != "true" {
				return run(cmd, args)
			}
			b, err := kubebinding.Load()
			if err != nil {
				return err
			}
			if b == nil {
				return run(cmd, args)
			}
			if err := b.Validate(); err != nil {
				return fmt.Errorf("invalid Kubernetes binding: %w", err)
			}
			restore := client.WithKubeTarget(b.Kubeconfig, b.Context)
			defer restore()
			fmt.Fprintf(cmd.ErrOrStderr(), "Kubernetes target: %s (kubeconfig %s)\n", b.Context, b.Kubeconfig)
			return run(cmd, args)
		}
	}
	for _, child := range cmd.Commands() {
		wrapKubeBinding(child, client)
	}
}
