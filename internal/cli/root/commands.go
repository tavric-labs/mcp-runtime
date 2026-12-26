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

// Help groups for the root command; they only affect how --help lists commands.
const (
	groupStart    = "start"
	groupPublish  = "publish"
	groupAccounts = "accounts"
	groupPlatform = "platform"
	groupHelp     = "help"
)

// AddCommands registers every top-level mcp-runtime command on root.
func AddCommands(root *cobra.Command, logger *zap.Logger) {
	runtime := core.NewRuntime(logger)
	clusterMgr := cluster.DefaultClusterManager(logger)

	root.AddGroup(
		&cobra.Group{ID: groupStart, Title: "Get started:"},
		&cobra.Group{ID: groupPublish, Title: "Publish and govern:"},
		&cobra.Group{ID: groupAccounts, Title: "Teams and accounts:"},
		&cobra.Group{ID: groupPlatform, Title: "Platform administration:"},
		&cobra.Group{ID: groupHelp, Title: "Help and shell completion:"},
	)
	root.SetHelpCommandGroupID(groupHelp)
	root.SetCompletionCommandGroupID(groupHelp)
	add := func(group string, commands ...*cobra.Command) {
		for _, cmd := range commands {
			cmd.GroupID = group
			root.AddCommand(cmd)
		}
	}

	add(groupStart, auth.New(runtime), status.New(runtime))
	add(groupPublish, server.New(runtime), catalog.New(runtime), access.New(runtime), agent.New(runtime), adapter.New(runtime))
	add(groupAccounts, team.New(runtime), user.New(runtime), credential.New())
	add(groupPlatform, bootstrap.New(runtime), setup.New(runtime, clusterMgr), update.New(runtime),
		cluster.NewWithManager(clusterMgr), registry.New(runtime), cluster.NewGateway(), ops.New(runtime))
	root.AddCommand(admin.New(runtime)) // hidden, so it needs no group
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
