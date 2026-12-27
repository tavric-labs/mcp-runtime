package cluster

import (
	"github.com/spf13/cobra"

	clusterdoctor "mcp-runtime/internal/cli/cluster/doctor"
	"mcp-runtime/internal/cli/core"
)

// addKubeTargetFlags registers --kubeconfig and --context with the same help
// wording as 'mcp-runtime setup'.
func addKubeTargetFlags(cmd *cobra.Command, kubeconfig, kubeContext *string) {
	cmd.Flags().StringVar(kubeconfig, "kubeconfig", "", "Path to kubeconfig file (default: ~/.kube/config; auto-detects /etc/rancher/k3s/k3s.yaml on k3s hosts)")
	cmd.Flags().StringVar(kubeContext, "context", "", "Kubernetes context to use")
}

// applyKubeTarget selects the kubeconfig and context the way setup does.
func applyKubeTarget(mgr *ClusterManager, kubeconfig, kubeContext string) error {
	if kubeconfig == "" && kubeContext == "" {
		return nil
	}
	return mgr.ConfigureKubeconfig(kubeconfig, kubeContext)
}

func newClusterDoctorCmd(mgr *ClusterManager) *cobra.Command {
	var kubeconfig, kubeContext string
	cmd := &cobra.Command{
		Use:     "doctor",
		Short:   "Check whether a cluster is ready for MCP Runtime setup",
		Long:    "Run pre-setup checks for Kubernetes nodes, storage, ingress, public DNS, TLS, and cluster prerequisites before installing MCP Runtime. See docs/cluster-readiness.md for the full checklist. Each result line ends with the time that check took, and a closing line names the slowest checks.\n\nRun it before 'mcp-runtime setup'. It uses the current kube context unless --kubeconfig or --context is given (--context switches the current context in your kubeconfig, as setup does); the output prints the context it checked when it can read one. It needs cluster admin access. After install, use 'mcp-runtime cluster diagnostics'.",
		Example: "  mcp-runtime cluster doctor\n  mcp-runtime cluster doctor --kubeconfig <path> --context <context>",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := applyKubeTarget(mgr, kubeconfig, kubeContext); err != nil {
				return err
			}
			report := clusterdoctor.RunSetupDoctorAndPrint(mgr.KubectlRunner())
			if !report.AllOK() {
				return core.NewSetupStepFailedError()
			}
			return nil
		},
	}
	addKubeTargetFlags(cmd, &kubeconfig, &kubeContext)
	return cmd
}

func newClusterDiagnosticsCmd(mgr *ClusterManager) *cobra.Command {
	var kubeconfig, kubeContext string
	cmd := &cobra.Command{
		Use:     "diagnostics",
		Short:   "Diagnose an installed MCP Runtime cluster",
		Long:    "Run post-setup diagnostics for the Kubernetes distribution, MCP Runtime services, registry, image pulls, platform dependencies, authentication, and MCPServer reconciliation. Each failure includes a targeted remediation. Setup already runs a shorter operational smoke gate (nodes, PVCs, Postgres, platform-api, platform rollouts, auth probe); use this command for deeper follow-up. Each result line ends with the time that check took, and a closing line names the slowest checks.\n\nRun it after 'mcp-runtime setup'. It uses the current kube context unless --kubeconfig or --context is given (--context switches the current context in your kubeconfig, as setup does). It needs cluster admin access.",
		Example: "  mcp-runtime cluster diagnostics\n  mcp-runtime cluster diagnostics --kubeconfig <path> --context <context>",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := applyKubeTarget(mgr, kubeconfig, kubeContext); err != nil {
				return err
			}
			report := clusterdoctor.RunDoctorAndPrint(mgr.KubectlRunner())
			if !report.AllOK() {
				return core.NewSetupStepFailedError()
			}
			return nil
		},
	}
	addKubeTargetFlags(cmd, &kubeconfig, &kubeContext)
	return cmd
}
