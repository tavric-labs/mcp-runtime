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
		Long:    "Save an explicit kubeconfig file and context for future --use-kube commands. The saved target overrides ambient KUBECONFIG and current-context for those commands only. No cluster resources or source kubeconfig files are changed. Admin only. Check the result with 'mcp-runtime cluster binding'.",
		Example: "  mcp-runtime cluster bind --kubeconfig <path> --context <context>",
		Args:    cobra.NoArgs,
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
		RunE: func(cmd *cobra.Command, _ []string) error {
			b, err := kubebinding.Load()
			if err != nil {
				return err
			}
			if b == nil {
				_, err = fmt.Fprintln(cmd.OutOrStdout(), "No binding; --use-kube uses ambient KUBECONFIG and kubectl current-context.")
			} else {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "Context: %s\nKubeconfig: %s\n", b.Context, b.Kubeconfig)
			}
			return err
		},
	}
}

func newClusterUnbindCmd() *cobra.Command {
	return &cobra.Command{Use: "unbind", Short: "Remove the saved --use-kube target", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := kubebinding.Remove(); err != nil {
				return err
			}
			_, err := fmt.Fprintln(cmd.OutOrStdout(), "Removed binding; --use-kube uses ambient KUBECONFIG and kubectl current-context.")
			return err
		},
	}
}
