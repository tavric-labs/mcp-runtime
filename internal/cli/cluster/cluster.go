// Package cluster owns routing for the cluster top-level command.
package cluster

import (
	"github.com/spf13/cobra"

	"mcp-runtime/internal/cli/core"
)

// New returns the cluster command.
func New(runtime *core.Runtime) *cobra.Command {
	return NewWithManager(NewClusterManager(runtime.KubectlClient(), runtime.Executor(), runtime.Logger()))
}

// NewWithManager returns the cluster command using the provided manager.
func NewWithManager(mgr *ClusterManager) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cluster",
		Short: "Prepare and diagnose the Kubernetes cluster (admin)",
		Long: `Admin commands that work directly on the Kubernetes cluster with your
kubeconfig. People who only use the platform do not need them.

Which check to run:
  cluster doctor       before install: is the cluster ready for setup?
  cluster diagnostics  after install: is MCP Runtime healthy?
  cluster status       quick look: connectivity, nodes, MCPServer definition, operator pods

Check the target first with 'kubectl config current-context'.`,
	}

	var kubeconfig string
	var context string
	initCmd := &cobra.Command{
		Use:   "init",
		Short: "Install the MCPServer definition and runtime namespace",
		Long: `Changes the cluster: installs the MCPServer custom resource definition (CRD)
and creates the mcp-runtime namespace. 'mcp-runtime setup' already does this, so
run it on its own only to prepare these two things.

Needs cluster admin access. Run it from the repository root, because it reads
config/crd/bases/mcpruntime.org_mcpservers.yaml. --context also switches the
current context in your kubeconfig.

Next: 'mcp-runtime cluster status'.`,
		Example: `  mcp-runtime cluster init
  mcp-runtime cluster init --context <context>`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.InitCluster(kubeconfig, context)
		},
	}
	initCmd.Flags().StringVar(&kubeconfig, "kubeconfig", "", "Path to kubeconfig file (default: single-file $KUBECONFIG, else ~/.kube/config; auto-detects /etc/rancher/k3s/k3s.yaml on k3s hosts)")
	initCmd.Flags().StringVar(&context, "context", "", "Kubernetes context to use")

	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Show a quick cluster overview",
		Long: `Shows connectivity, nodes, the MCPServer resource definition and the operator
pods for the current kube context. It changes nothing and needs kubectl access.

For a full health check of an installed platform, use
'mcp-runtime cluster diagnostics'.`,
		Example: `  mcp-runtime cluster status`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.CheckClusterStatus()
		},
	}

	var ingressMode string
	var ingressManifest string
	var forceIngressInstall bool
	var configKubeconfig string
	var configContext string
	var provider string
	var region string
	var clusterName string
	var resourceGroup string
	var project string
	var zone string
	configCmd := &cobra.Command{
		Use:   "config",
		Short: "Install the ingress controller and select a kube context",
		Long: `Changes the cluster: installs the Traefik ingress controller unless you pass
--ingress none. The default manifest is the production overlay
(config/ingress/overlays/prod, relative to the repository root). The install is
skipped when an ingress controller is already present.

--context switches the current context in your kubeconfig. --provider eks first
adds the cluster to your kubeconfig with the AWS CLI. Needs cluster admin access.

'mcp-runtime setup' configures ingress for you.`,
		Example: `  mcp-runtime cluster config --ingress none --context <context>
  mcp-runtime cluster config
  mcp-runtime cluster config --provider eks --region us-west-1 --name <cluster-name>`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if provider != "" {
				if err := mgr.ConfigureKubeconfigFromProvider(provider, region, clusterName, resourceGroup, project, zone, configKubeconfig); err != nil {
					return err
				}
			}
			if configKubeconfig != "" || configContext != "" || provider != "" {
				if err := mgr.ConfigureKubeconfig(configKubeconfig, configContext); err != nil {
					return err
				}
			}
			return mgr.ConfigureClusterWithValues(ingressMode, ingressManifest, forceIngressInstall)
		},
	}
	configCmd.Flags().StringVar(&ingressMode, "ingress", "traefik", "Ingress controller to install (traefik|none)")
	configCmd.Flags().StringVar(&ingressManifest, "ingress-manifest", "config/ingress/overlays/prod", "Manifest to apply when installing the ingress controller")
	configCmd.Flags().BoolVar(&forceIngressInstall, "force-ingress-install", false, "Force repo-managed ingress install when only an IngressClass exists; refuses active external Traefik")
	configCmd.Flags().StringVar(&configKubeconfig, "kubeconfig", "", "Path to kubeconfig file (default: single-file $KUBECONFIG, else ~/.kube/config; auto-detects /etc/rancher/k3s/k3s.yaml on k3s hosts)")
	configCmd.Flags().StringVar(&configContext, "context", "", "Kubernetes context to use")
	configCmd.Flags().StringVar(&provider, "provider", "", "Cloud provider for kubeconfig (eks; aks/gke planned)")
	configCmd.Flags().StringVar(&region, "region", "us-west-1", "Region for cloud provider kubeconfig")
	configCmd.Flags().StringVar(&clusterName, "name", "mcp-runtime", "Cluster name for cloud provider kubeconfig")
	configCmd.Flags().StringVar(&resourceGroup, "resource-group", "", "Resource group (AKS, planned)")
	configCmd.Flags().StringVar(&project, "project", "", "Project ID (GKE, planned)")
	configCmd.Flags().StringVar(&zone, "zone", "", "Zone (GKE, planned)")

	var provisionProvider string
	var provisionRegion string
	var nodeCount int
	var provisionClusterName string
	var provisionDryRun bool
	provisionCmd := &cobra.Command{
		Use:   "provision",
		Short: "Create a new cluster (local kind by default)",
		Long: `Creates a new Kubernetes cluster. The default provider is kind, a local
cluster that needs the kind CLI and a running container engine, not cloud
credentials. kind makes the new cluster your current context.

--provider eks uses eksctl and your AWS credentials and creates billable
resources. gke and aks are not implemented yet: with --dry-run they print the
command to run yourself.

Preview first with --dry-run. Next: 'mcp-runtime cluster doctor'.`,
		Example: `  mcp-runtime cluster provision --dry-run
  mcp-runtime cluster provision --nodes 1 --name <cluster-name>
  mcp-runtime cluster provision --provider eks --region us-west-1 --dry-run`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.ProvisionCluster(provisionProvider, provisionRegion, nodeCount, provisionClusterName, provisionDryRun)
		},
	}
	provisionCmd.Flags().StringVar(&provisionProvider, "provider", "kind", "Cloud provider (kind, gke, eks, aks)")
	provisionCmd.Flags().StringVar(&provisionRegion, "region", "us-west-1", "Region for cluster")
	provisionCmd.Flags().IntVar(&nodeCount, "nodes", 3, "Number of nodes")
	provisionCmd.Flags().StringVar(&provisionClusterName, "name", "mcp-runtime", "Cluster name (used by supported providers)")
	provisionCmd.Flags().BoolVar(&provisionDryRun, "dry-run", false, "Print the cluster config and command that would run without creating any cluster")

	cmd.AddCommand(initCmd)
	cmd.AddCommand(newClusterBindCmd(), newClusterBindingCmd(), newClusterUnbindCmd())
	cmd.AddCommand(statusCmd)
	cmd.AddCommand(configCmd)
	cmd.AddCommand(provisionCmd)
	cmd.AddCommand(newClusterCertCmd(mgr))
	cmd.AddCommand(newClusterIdentityCmd(mgr))
	cmd.AddCommand(newClusterDoctorCmd(mgr))
	cmd.AddCommand(newMCPAuthCmd())
	cmd.AddCommand(newOperatorRBACCmd())
	cmd.AddCommand(newClusterDiagnosticsCmd(mgr))
	return cmd
}
