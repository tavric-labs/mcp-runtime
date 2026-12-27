// Package server owns routing for the server top-level command.
package server

import (
	"fmt"
	"math"
	"strings"

	"github.com/spf13/cobra"

	"mcp-runtime/internal/blueprint"
	"mcp-runtime/internal/cli/core"
	registrycli "mcp-runtime/internal/cli/registry"
	"mcp-runtime/pkg/topology"
)

// New returns the server command.
func New(runtime *core.Runtime) *cobra.Command {
	return NewWithManager(NewServerManager(runtime.KubectlClient(), runtime.Logger()))
}

// NewWithManager returns the server command using the provided manager.
func NewWithManager(mgr *ServerManager) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Publish, deploy and inspect MCP servers",
		Long: `Publish, deploy and inspect Model Context Protocol (MCP) servers.

Publish a server in this order:
  1. server init <name>          Describe the server in .mcp/servers.yaml
  2. server validate             Check that description
  3. server build image <name>   Build the container image
  4. server push --image <ref>   Upload the image to the platform
  5. server deploy <name>        Run the server on the platform
Then check it with server status and get client settings with server connect-config.
To search tools across servers: mcp-runtime catalog tools

Commands that contact the platform need: mcp-runtime auth login --api-url <platform-url>
In the console: Servers

Admins only: --use-kube talks to Kubernetes directly and needs cluster access.
apply, create, export, patch and egress work only with --use-kube.`,
	}

	mgr.BindUseKubeFlag(cmd)

	var initMetadataDir string
	var initImage string
	var initTag string
	var initScope string
	var initPolicyMode string
	var initDefaultDecision string
	var initSessionRequired bool
	var initPort int32
	var initTools []string
	var initToolSpecs []string
	var initToolRisk string
	var initForce bool
	var initFromServer string
	var initEgressHosts []string
	var initEgressPorts []int32
	initCmd := &cobra.Command{
		Use:   "init <name>",
		Short: "Describe a new server in .mcp/servers.yaml",
		Long: `Write .mcp/servers.yaml, the description of your server that the other publish
steps read. List its tools with --tool or --tool-spec, or use --from-server to
read them from a running MCP server. Runs on your machine; no login needed.

--from-server seeds each tool as read unless the server's own annotations say it
writes or is destructive. Annotations are claims, not guarantees: review the side
effects in servers.yaml before you deploy.

Next step: server validate, then server build image <name>.`,
		Example: `  mcp-runtime server init payments --tool list_invoices
  mcp-runtime server init payments --tool-spec refund_payment:high:destructive`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if initFromServer != "" {
				core.Info(fmt.Sprintf("Discovering tools from %s ...", initFromServer))
				discovered, err := DiscoverTools(initFromServer)
				if err != nil {
					return fmt.Errorf("--from-server %s: %w", initFromServer, err)
				}
				if len(discovered) == 0 {
					core.Warn("No tools returned by the server; metadata will have an empty tool list")
				} else {
					names := make([]string, 0, len(discovered))
					for _, tool := range discovered {
						names = append(names, tool.Name)
					}
					core.Info(fmt.Sprintf("Discovered %d tool(s): %s", len(discovered), strings.Join(names, ", ")))
					// Discovered tools come first, then any --tool flags that
					// were not discovered.
					var hinted []string
					initTools, initToolSpecs, hinted = seedDiscoveredTools(discovered, initTools, initToolSpecs)
					if len(hinted) > 0 {
						core.Info(fmt.Sprintf("Side effects taken from the server's own annotations: %s. These are the server's claims, not guarantees; review them in servers.yaml before you deploy.", strings.Join(hinted, ", ")))
					}
				}
			}
			var egress *blueprint.EgressConfig
			if len(initEgressHosts) > 0 || len(initEgressPorts) > 0 {
				egress = &blueprint.EgressConfig{Hosts: initEgressHosts, Ports: initEgressPorts}
			}
			return mgr.InitServerWithEgress(egress, args[0], initMetadataDir, initImage, initTag, initScope, initPolicyMode, initDefaultDecision, initSessionRequired, initPort, initTools, initToolSpecs, initToolRisk, initForce)
		},
	}
	initCmd.Flags().StringVar(&initMetadataDir, "metadata-dir", ".mcp", "Directory where servers.yaml will be written")
	initCmd.Flags().StringVar(&initImage, "image", "", "Container image repository (default: server name)")
	initCmd.Flags().StringVar(&initTag, "tag", "latest", "Container image tag")
	initCmd.Flags().StringVar(&initScope, "scope", "tenant", "Publish scope: tenant or org")
	initCmd.Flags().StringVar(&initPolicyMode, "policy-mode", string(blueprint.PolicyModeAllowList), "Policy mode: allow-list or observe")
	initCmd.Flags().StringVar(&initDefaultDecision, "default-decision", string(blueprint.PolicyDecisionDeny), "Default policy decision: allow or deny")
	initCmd.Flags().BoolVar(&initSessionRequired, "session-required", true, "Require adapter-issued agent sessions")
	initCmd.Flags().Int32Var(&initPort, "port", defaultDeployPort(), "Container port")
	initCmd.Flags().StringArrayVar(&initTools, "tool", nil, "Tool name to add with read side-effect metadata; repeat for multiple tools")
	initCmd.Flags().StringArrayVar(&initToolSpecs, "tool-spec", nil, "Tool metadata as name:low|medium|high:read|write|destructive; repeat for mixed trust or side effects")
	initCmd.Flags().StringVar(&initToolRisk, "tool-risk", "", "Informational risk level for seeded tools: low, medium, or high")
	initCmd.Flags().BoolVar(&initForce, "force", false, "Replace an existing metadata entry with the same server name")
	initCmd.Flags().StringVar(&initFromServer, "from-server", "", "Discover tools by calling tools/list on a running MCP server at this URL (e.g. http://localhost:8088); discovered names are merged with --tool flags, and a tool the server annotates as writing or destructive is seeded with that side effect")
	initCmd.Flags().StringArrayVar(&initEgressHosts, "egress-host", nil, "External DNS name the server must reach (for example www.googleapis.com); repeat for multiple. An administrator must approve it with 'server egress approve --use-kube'")
	initCmd.Flags().Int32SliceVar(&initEgressPorts, "egress-port", nil, "TCP port for --egress-host (default 443); repeat for multiple")

	var namespace string
	var team string
	var listOutput string
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List MCP servers",
		Long: `List MCP servers visible to the signed-in user: the organization
catalog, the personal namespace, and the user's teams.
Admins see all servers. No filter is required.

Use --team <slug> to list one authorized team (for example, acme, not
mcp-team-acme). Use --namespace to select a catalog or personal namespace
directly; the platform API still checks read access. --team and --namespace
are mutually exclusive.

With --use-kube (admin only), --namespace selects a Kubernetes namespace (default:
mcp-servers-org); --team is unavailable.

Requires mcp-runtime auth login. In the console: Servers.`,
		Example: `  mcp-runtime server list
  mcp-runtime server list --team acme
  mcp-runtime server list --output json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.ListServers(namespace, team, listOutput)
		},
	}
	listCmd.Flags().StringVar(&namespace, "namespace", "", "Catalog or personal namespace filter; Kubernetes namespace with --use-kube")
	listCmd.Flags().StringVarP(&listOutput, "output", "o", "text", "Output format: text or json (platform API only)")
	listCmd.Flags().StringVar(&team, "team", "", "Filter to an authorized team slug (for example, acme; platform API only)")

	var getNamespace string
	getCmd := &cobra.Command{
		Use:   "get <name>",
		Short: "Show the details of one server",
		Long: `Show the details of one server as JSON (YAML with --use-kube, admin only).
Team servers live in mcp-team-<slug>, so pass --namespace for them. Requires
mcp-runtime auth login.

In the console: Servers.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.GetServer(args[0], getNamespace)
		},
	}
	getCmd.Flags().StringVar(&getNamespace, "namespace", core.DefaultServerNamespace, "Namespace (team servers: mcp-team-<slug>; see server list)")

	var createNamespace string
	var image string
	var imageTag string
	var file string
	createCmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a server directly in Kubernetes",
		Long: `Create a server in the cluster from flags or a YAML file. Admin only: requires
--use-kube and cluster access, and changes the cluster. To publish a server the
normal way, use server deploy.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if file != "" {
				return mgr.CreateServerFromFile(file)
			}
			return mgr.CreateServer(args[0], createNamespace, image, imageTag)
		},
	}
	createCmd.Flags().StringVar(&createNamespace, "namespace", core.DefaultServerNamespace, "Namespace")
	createCmd.Flags().StringVar(&image, "image", "", "Container image")
	createCmd.Flags().StringVar(&imageTag, "tag", "latest", "Image tag")
	createCmd.Flags().StringVar(&file, "file", "", "YAML file with server spec")

	var applyFile string
	applyCmd := &cobra.Command{
		Use:   "apply",
		Short: "Apply a server YAML file to Kubernetes",
		Long: `Apply an MCPServer YAML file to the cluster. Admin only: requires --use-kube
and cluster access, and changes the cluster. To publish a server the normal way,
use server deploy.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.ApplyServerFromFile(applyFile)
		},
	}
	applyCmd.Flags().StringVar(&applyFile, "file", "", "YAML file with MCPServer manifest")
	_ = applyCmd.MarkFlagRequired("file")

	var deployNamespace string
	var deployTeam string
	var deployScope string
	var deployImage string
	var deployTag string
	var deployReplicas int32
	var deployPort int32
	var deployServicePort int32
	var deployMetadataFile string
	var deployMetadataDir string
	var deployUpdate bool
	deployCmd := &cobra.Command{
		Use:   "deploy <name>",
		Short: "Run a server on the platform",
		Long: `Deploy a server and wait until it is ready. When .mcp metadata is present,
deploy uses its image, tools and side effects, prompts, resources and tasks. If
the server already exists, pass --update to redeploy it. A team server runs in
the team namespace, mcp-team-<slug>.

Requires mcp-runtime auth login. Run server push first.
Next step: server status, then server connect-config.
In the console: Servers.`,
		Example: `  mcp-runtime server deploy payments --scope tenant --team acme
  mcp-runtime server deploy payments --scope tenant --team acme --update`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.DeployServer(args[0], deployNamespace, deployTeam, deployScope, deployImage, deployTag, deployReplicas, deployPort, deployServicePort, deployMetadataFile, deployMetadataDir, deployUpdate)
		},
	}
	deployCmd.Flags().StringVar(&deployNamespace, "namespace", "", "Target namespace (optional when --team is provided)")
	deployCmd.Flags().StringVar(&deployTeam, "team", "", "Team slug to resolve target namespace")
	deployCmd.Flags().StringVar(&deployScope, "scope", "", "Publish scope: tenant or org")
	deployCmd.Flags().StringVar(&deployImage, "image", "", "Container image repository (optional when .mcp metadata provides image)")
	deployCmd.Flags().StringVar(&deployTag, "tag", "latest", "Container image tag")
	deployCmd.Flags().Int32Var(&deployReplicas, "replicas", 1, "Replica count")
	deployCmd.Flags().Int32Var(&deployPort, "port", defaultDeployPort(), "Container port")
	deployCmd.Flags().Int32Var(&deployServicePort, "service-port", 80, "Service port")
	deployCmd.Flags().StringVar(&deployMetadataFile, "metadata-file", "", "Path to .mcp metadata file")
	deployCmd.Flags().StringVar(&deployMetadataDir, "metadata-dir", ".mcp", "Directory containing .mcp metadata files")
	deployCmd.Flags().BoolVar(&deployUpdate, "update", false, "Update an existing server instead of failing when the name already exists")

	var generateMetadataFile string
	var generateMetadataDir string
	var generateOutputDir string
	generateCmd := &cobra.Command{
		Use:   "generate",
		Short: "Write server YAML files from .mcp metadata",
		Long:  "Write MCPServer YAML files from .mcp metadata, for review, GitOps and admin workflows. Runs on your machine. To publish a server, use server deploy; you do not need this step.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.GenerateManifests(generateMetadataFile, generateMetadataDir, generateOutputDir)
		},
	}
	generateCmd.Flags().StringVar(&generateMetadataFile, "metadata-file", "", "Path to .mcp metadata file")
	generateCmd.Flags().StringVar(&generateMetadataDir, "metadata-dir", ".mcp", "Directory containing .mcp metadata files")
	generateCmd.Flags().StringVar(&generateOutputDir, "output", "manifests", "Output directory for generated MCPServer manifests")

	var exportNamespace string
	var exportFile string
	exportCmd := &cobra.Command{
		Use:   "export <name>",
		Short: "Export a server as YAML from Kubernetes",
		Long:  "Print the server YAML from the cluster, or write it to --file. Admin only: requires --use-kube and cluster access.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.ExportServer(args[0], exportNamespace, exportFile)
		},
	}
	exportCmd.Flags().StringVar(&exportNamespace, "namespace", core.DefaultServerNamespace, "Namespace")
	exportCmd.Flags().StringVar(&exportFile, "file", "", "Write the manifest to a file instead of stdout")

	var patchNamespace string
	var patchType string
	var patch string
	var patchFile string
	patchCmd := &cobra.Command{
		Use:   "patch <name>",
		Short: "Patch a server directly in Kubernetes",
		Long:  "Change fields of a server in the cluster. Admin only: requires --use-kube and cluster access, and changes the cluster.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.PatchServer(args[0], patchNamespace, patchType, patch, patchFile)
		},
	}
	patchCmd.Flags().StringVar(&patchNamespace, "namespace", core.DefaultServerNamespace, "Namespace")
	patchCmd.Flags().StringVar(&patchType, "type", "merge", "Patch type (merge|json|strategic)")
	patchCmd.Flags().StringVar(&patch, "patch", "", "Inline JSON/YAML patch document")
	patchCmd.Flags().StringVar(&patchFile, "patch-file", "", "Path to a JSON/YAML patch document")

	var deleteNamespace string
	deleteCmd := &cobra.Command{
		Use:   "delete <name>",
		Short: "Delete an MCP server",
		Long: `Delete a server from the platform. Agents can no longer call its tools.
Deletion is immediate and cannot be undone; publish the server again to restore it.
Team servers live in mcp-team-<slug>, so pass --namespace for them.
Requires mcp-runtime auth login.

In the console: Servers (Retire).`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.DeleteServer(args[0], deleteNamespace)
		},
	}
	deleteCmd.Flags().StringVar(&deleteNamespace, "namespace", core.DefaultServerNamespace, "Namespace (team servers: mcp-team-<slug>; see server list)")

	var logsNamespace string
	var follow bool
	var previous bool
	var tail int
	var since string
	var logsStart string
	var logsEnd string
	var logsLimit int
	var logsOutput string
	logsCmd := &cobra.Command{
		Use:   "logs <name>",
		Short: "View server logs",
		Long: `View logs from an MCP server.
Team servers live in mcp-team-<slug>, so pass --namespace for them.

By default this uses the authenticated platform API and returns a bounded
snapshot. Platform defaults are the last 1h and 100 lines (maximum 24h and 500).
Use --use-kube for direct kubectl logs, including --follow, --previous, and
the historical --tail default of 200.

Requires mcp-runtime auth login. In the console: Servers.`,
		Example: `  mcp-runtime server logs payments --namespace mcp-team-acme
  mcp-runtime server logs payments --since 30m --limit 200`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.handleServerLogs(serverLogsRequest{
				Name:          args[0],
				Namespace:     logsNamespace,
				Follow:        follow,
				Previous:      previous,
				Tail:          tail,
				TailChanged:   cmd.Flags().Changed("tail"),
				Since:         since,
				SinceChanged:  cmd.Flags().Changed("since"),
				Start:         logsStart,
				StartChanged:  cmd.Flags().Changed("start"),
				End:           logsEnd,
				EndChanged:    cmd.Flags().Changed("end"),
				Limit:         logsLimit,
				LimitChanged:  cmd.Flags().Changed("limit"),
				Output:        logsOutput,
				OutputChanged: cmd.Flags().Changed("output"),
			})
		},
	}
	logsCmd.Flags().StringVar(&logsNamespace, "namespace", core.DefaultServerNamespace, "Namespace (team servers: mcp-team-<slug>; see server list)")
	logsCmd.Flags().BoolVar(&follow, "follow", false, "Follow log output (direct Kubernetes mode only)")
	logsCmd.Flags().BoolVar(&previous, "previous", false, "Show logs from the previous container instance (direct Kubernetes mode only)")
	logsCmd.Flags().IntVar(&tail, "tail", 200, "Recent log lines. Default 200 applies only with --use-kube (-1 for all); the platform API uses --limit (default 100), and a positive --tail there is treated as --limit")
	logsCmd.Flags().StringVar(&since, "since", "", "Only return logs newer than a relative duration like 5m or 1h")
	logsCmd.Flags().StringVar(&logsStart, "start", "", "Platform API: window start as RFC3339 with timezone")
	logsCmd.Flags().StringVar(&logsEnd, "end", "", "Platform API: window end as RFC3339 with timezone")
	logsCmd.Flags().IntVar(&logsLimit, "limit", apiLogsDefaultLimit, "Platform API: maximum log lines to return (1-500)")
	logsCmd.Flags().StringVar(&logsOutput, "output", "text", "Platform API: output format (text|json)")

	var statusNamespace string
	statusCmd := &cobra.Command{
		Use:   "status [name]",
		Short: "Show whether servers are ready",
		Long: `Show whether the servers in a namespace are ready. Pass a server name to
inspect one server. It checks only the given namespace (default: the organization
catalog); team servers live in mcp-team-<slug>, so pass --namespace for them, or
run server list to see every server. Requires mcp-runtime auth login. With --use-kube (admin only), also
show images and pods.

In the console: Servers.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if err := cobra.MaximumNArgs(1)(cmd, args); err != nil {
				return err
			}
			if len(args) == 1 {
				_, _, err := validateServerInput(args[0], statusNamespace)
				return err
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) == 1 {
				name = args[0]
			}
			return mgr.ServerStatus(statusNamespace, name)
		},
	}
	statusCmd.Flags().StringVar(&statusNamespace, "namespace", core.DefaultServerNamespace, "Namespace (team servers: mcp-team-<slug>; see server list)")

	var metricsNamespace string
	var metricsOutput string
	var metricsLinksOnly bool
	metricsCmd := &cobra.Command{
		Use:   "metrics <name>",
		Short: "Show traffic metrics and dashboard links for a server",
		Long:  "Show the last hour of gateway metrics for a server, with the Grafana and Prometheus links you are allowed to open. Requires mcp-runtime auth login. --use-kube is not supported.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.ServerMetrics(args[0], metricsNamespace, metricsOutput, metricsLinksOnly)
		},
	}
	metricsCmd.Flags().StringVar(&metricsNamespace, "namespace", core.DefaultServerNamespace, "Namespace (team servers: mcp-team-<slug>; see server list)")
	metricsCmd.Flags().StringVar(&metricsOutput, "output", "text", "Output format: text or json")
	metricsCmd.Flags().BoolVar(&metricsLinksOnly, "links-only", false, "Print authorized observability links without metric values")

	var connectNamespace string
	var connectClient string
	var connectOutput string
	connectCmd := &cobra.Command{
		Use:   "connect-config <name>",
		Short: "Print client connection config for an MCP server",
		Long: `Print the settings that connect an MCP client (Claude, Cursor or VS Code) to a
server. Team servers live in mcp-team-<slug>, so pass --namespace for them.
Requires mcp-runtime auth login.

The claude, cursor and json clients print the same mcpServers shape; vscode
prints the servers shape. Cursor reads ~/.cursor/mcp.json (mcpServers) and VS
Code reads the user mcp.json (servers); Claude Code can add the entry with
claude mcp add. Your agent also needs an access grant to call tools.

In the console: Servers.`,
		Example: `  mcp-runtime server connect-config payments --namespace mcp-team-acme --client claude
  mcp-runtime server connect-config payments --namespace mcp-team-acme --client vscode`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.ConnectConfig(args[0], connectNamespace, connectClient, connectOutput)
		},
	}
	connectCmd.Flags().StringVar(&connectNamespace, "namespace", core.DefaultServerNamespace, "Namespace (team servers: mcp-team-<slug>; see server list)")
	connectCmd.Flags().StringVar(&connectClient, "client", "json", "Client config shape: claude, cursor and json print mcpServers; vscode prints servers")
	connectCmd.Flags().StringVarP(&connectOutput, "output", "o", "text", "Output encoding (not the client): text prints the same JSON as json; yaml prints YAML. Use --client to pick the client shape")

	var policyNamespace string
	policyCmd := &cobra.Command{
		Use:   "policy",
		Short: "Inspect the access policy of a server",
	}
	inspectCmd := &cobra.Command{
		Use:   "inspect <name>",
		Short: "Show the access policy the gateway enforces for a server",
		Long:  "Show the policy the gateway enforces for a server: its tools, grants and sessions. Team servers live in mcp-team-<slug>, so pass --namespace for them.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.InspectServerPolicy(args[0], policyNamespace)
		},
	}
	inspectCmd.Flags().StringVar(&policyNamespace, "namespace", core.DefaultServerNamespace, "Namespace (team servers: mcp-team-<slug>; see server list)")
	policyCmd.AddCommand(inspectCmd)

	buildCmd := &cobra.Command{
		Use:   "build",
		Short: "Build MCP server images",
		Long:  "Build MCP server images. Upload the result with server push.",
	}
	buildCmd.AddCommand(newBuildImageCmd(mgr.Logger()))

	var pushImage string
	var pushName string
	var pushScope string
	pushCmd := &cobra.Command{
		Use:   "push",
		Short: "Upload a server image to the platform",
		Long: `Upload a local Docker image to the platform registry. Use --scope tenant for
your team or --scope org for the whole organization.

Requires mcp-runtime auth login. Run server build image first.
Next step: server deploy.`,
		Example: `  mcp-runtime server push --image registry.example.com/acme/payments:v1.0.0 --scope tenant`,
		RunE: func(cmd *cobra.Command, args []string) error {
			executor := mgr.exec
			if executor == nil {
				executor = core.DefaultExecutor()
			}
			registryManager := registrycli.NewRegistryManager(mgr.kubectl, executor, mgr.logger)
			return registrycli.RunRegistryPush(cmd.Context(), registryManager, pushImage, "", pushName, pushScope)
		},
	}
	pushCmd.Flags().StringVar(&pushImage, "image", "", "Local image to push (required); use the ref printed by server build image <name>, also saved in .mcp/servers.yaml")
	pushCmd.Flags().StringVar(&pushName, "name", "", "Override target repository/name")
	pushCmd.Flags().StringVar(&pushScope, "scope", "", "Publish scope: tenant or org")

	egressCmd := newEgressCmd(mgr)
	validateCmd := newValidateCmd()

	addGroup := func(id, title string, commands ...*cobra.Command) {
		cmd.AddGroup(&cobra.Group{ID: id, Title: title})
		for _, command := range commands {
			command.GroupID = id
			cmd.AddCommand(command)
		}
	}
	addGroup("publish", "Publish:", initCmd, validateCmd, buildCmd, pushCmd, deployCmd, generateCmd)
	addGroup("inspect", "Inspect and connect:", listCmd, getCmd, statusCmd, logsCmd, metricsCmd, connectCmd, policyCmd, deleteCmd)
	addGroup("kube", "Direct Kubernetes (admin):", applyCmd, createCmd, exportCmd, patchCmd, egressCmd)
	return cmd
}

func defaultDeployPort() int32 {
	port := core.GetDefaultServerPort()
	if port <= 0 || port > math.MaxInt32 {
		return int32(topology.MCPServerPort)
	}
	return int32(port)
}
