package cluster

import (
	"fmt"

	"github.com/spf13/cobra"
	"mcp-runtime/internal/cli/kubebinding"
)

func newClusterBindCmd() *cobra.Command {
	var path, context string
	cmd := &cobra.Command{
		Use: "bind", Short: "Save the target for direct Kubernetes (--use-kube) commands",
		Long: `Save an explicit kubeconfig file and context for future --use-kube commands. The saved target overrides ambient KUBECONFIG and current-context for those commands only. No cluster resources or source kubeconfig files are changed. Admin only. Check the result with 'mcp-runtime cluster binding'.

The saved target is used only by commands run with --use-kube. cluster doctor, cluster status, cluster diagnostics and setup use the current kube context (see: kubectl config current-context).`,
		Example: `  mcp-runtime cluster bind --kubeconfig ~/.kube/config --context kind-mcp-runtime
  mcp-runtime cluster binding
  mcp-runtime cluster unbind`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			b, err := kubebinding.Save(path, context)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Bound --use-kube to context %s (kubeconfig %s)\n", b.Context, b.Kubeconfig)
			return err
		},
	}
	cmd.Flags().StringVar(&path, "kubeconfig", "", "Kubeconfig file to bind (required)")
	cmd.Flags().StringVar(&context, "context", "", "Context to pin in that file (required)")
	return cmd
}

func newClusterBindingCmd() *cobra.Command {
	return &cobra.Command{Use: "binding", Short: "Show the saved --use-kube target", Args: cobra.NoArgs,
		Long:    "Show the kubeconfig file and context saved by 'mcp-runtime cluster bind'. Only commands run with --use-kube use it; cluster doctor, cluster status, cluster diagnostics and setup use the current kube context.",
		Example: "  mcp-runtime cluster binding",
		RunE: func(cmd *cobra.Command, _ []string) error {
			b, err := kubebinding.Load()
			if err != nil {
				return err
			}
			if b == nil {
				_, err = fmt.Fprintln(cmd.OutOrStdout(), "No binding saved; --use-kube uses ambient KUBECONFIG and kubectl current-context.\nTo pin a target: mcp-runtime cluster bind --kubeconfig <path> --context <context>")
			} else {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "Context: %s\nKubeconfig: %s\n", b.Context, b.Kubeconfig)
			}
			return err
		},
	}
}

func newClusterUnbindCmd() *cobra.Command {
	return &cobra.Command{Use: "unbind", Short: "Remove the saved --use-kube target", Args: cobra.NoArgs,
		Long:    "Remove the target saved by 'mcp-runtime cluster bind'. Your kubeconfig file and kubectl current-context are not touched. Safe to run when nothing is bound.",
		Example: "  mcp-runtime cluster unbind",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := kubebinding.Remove(); err != nil {
				return err
			}
			_, err := fmt.Fprintln(cmd.OutOrStdout(), "Removed binding; --use-kube uses ambient KUBECONFIG and kubectl current-context. Your kubeconfig and current-context were not changed.")
			return err
		},
	}
}
