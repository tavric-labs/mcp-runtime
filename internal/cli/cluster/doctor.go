package cluster

import (
	"github.com/spf13/cobra"

	clusterdoctor "mcp-runtime/internal/cli/cluster/doctor"
	"mcp-runtime/internal/cli/core"
)

func newClusterDoctorCmd(mgr *ClusterManager) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "doctor",
		Short:   "Check whether a cluster is ready for MCP Runtime setup",
		Long:    "Run pre-setup checks for Kubernetes nodes, storage, ingress, public DNS, TLS, and cluster prerequisites before installing MCP Runtime. See docs/cluster-readiness.md for the full checklist.\n\nRun it before 'mcp-runtime setup'. It uses the current kube context and needs cluster admin access. There is no --context flag: switch first with 'kubectl config use-context <name>' (check with 'kubectl config current-context'); the output prints the context it checked when it can read one. After install, use 'mcp-runtime cluster diagnostics'.",
		Example: "  mcp-runtime cluster doctor",
		RunE: func(cmd *cobra.Command, args []string) error {
			report := clusterdoctor.RunSetupDoctorAndPrint(mgr.KubectlRunner())
			if !report.AllOK() {
				return core.NewSetupStepFailedError()
			}
			return nil
		},
	}
	return cmd
}

func newClusterDiagnosticsCmd(mgr *ClusterManager) *cobra.Command {
	return &cobra.Command{
		Use:     "diagnostics",
		Short:   "Diagnose an installed MCP Runtime cluster",
		Long:    "Run post-setup diagnostics for the Kubernetes distribution, MCP Runtime services, registry, image pulls, platform dependencies, authentication, and MCPServer reconciliation. Each failure includes a targeted remediation. Setup already runs a shorter operational smoke gate (nodes, PVCs, Postgres, platform-api, platform rollouts, auth probe); use this command for deeper follow-up.\n\nRun it after 'mcp-runtime setup'. It uses the current kube context and needs cluster admin access.",
		Example: "  mcp-runtime cluster diagnostics",
		RunE: func(cmd *cobra.Command, args []string) error {
			report := clusterdoctor.RunDoctorAndPrint(mgr.KubectlRunner())
			if !report.AllOK() {
				return core.NewSetupStepFailedError()
			}
			return nil
		},
	}
}
