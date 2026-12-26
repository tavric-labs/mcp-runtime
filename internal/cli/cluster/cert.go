package cluster

import (
	"time"

	"github.com/spf13/cobra"

	"mcp-runtime/internal/cli/certmanager"
	"mcp-runtime/internal/cli/core"
)

func newClusterCertCmd(mgr *ClusterManager) *cobra.Command {
	certMgr := certmanager.NewCertManager(mgr.KubectlRunner(), mgr.Logger())
	cmd := &cobra.Command{
		Use:   "cert",
		Short: "Manage the registry TLS certificate (admin)",
		Long: `Check, apply and wait for the cert-manager resources behind registry TLS: the
CA secret, the certificate issuer and the registry certificate. Needs cluster
admin access and cert-manager installed.

Order: cert status, cert apply, cert wait.`,
	}

	cmd.AddCommand(certMgrStatusCmd(certMgr))
	cmd.AddCommand(certMgrApplyCmd(certMgr))
	cmd.AddCommand(certMgrWaitCmd(certMgr))

	return cmd
}

func certMgrStatusCmd(mgr *certmanager.CertManager) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Check the registry certificate setup",
		Long: `Checks the cert-manager installation, CA secret, certificate issuer and
registry certificate. It changes nothing.

If something is missing, run 'mcp-runtime cluster cert apply'.`,
		Example: `  mcp-runtime cluster cert status`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.Status()
		},
	}
}

func certMgrApplyCmd(mgr *certmanager.CertManager) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Apply the certificate issuer and registry certificate",
		Long: `Changes the cluster: applies the ClusterIssuer and the registry Certificate.
cert-manager and the CA secret must already exist. Preview with --dry-run.

Next: 'mcp-runtime cluster cert wait'.`,
		Example: `  mcp-runtime cluster cert apply --dry-run
  mcp-runtime cluster cert apply`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.Apply(dryRun)
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Run preflight checks and print the resources that would be applied without modifying the cluster")
	return cmd
}

func certMgrWaitCmd(mgr *certmanager.CertManager) *cobra.Command {
	var timeoutDuration time.Duration
	cmd := &cobra.Command{
		Use:   "wait",
		Short: "Wait until the registry certificate is ready",
		Long: `Waits for the registry certificate to reach the Ready state. It changes
nothing. Without --timeout, MCP_CERT_TIMEOUT or the default applies.`,
		Example: `  mcp-runtime cluster cert wait --timeout 5m`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if timeoutDuration == 0 {
				timeoutDuration = core.GetCertTimeout()
			}
			return mgr.Wait(timeoutDuration)
		},
	}

	cmd.Flags().DurationVar(&timeoutDuration, "timeout", 0, "Timeout for certificate readiness (default from MCP_CERT_TIMEOUT)")
	return cmd
}
