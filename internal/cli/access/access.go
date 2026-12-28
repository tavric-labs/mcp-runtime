// Package access owns routing for the access top-level command.
package access

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"mcp-runtime/internal/cli/core"
	policypkg "mcp-runtime/pkg/policy"
)

// New returns the access command.
func New(runtime *core.Runtime) *cobra.Command {
	return NewWithManager(DefaultAccessManager(runtime))
}

// NewWithManager returns the access command using the provided manager.
func NewWithManager(mgr *AccessManager) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "access",
		Short: "Control who may use which server and tools",
		Long: `Control who may use which MCP server and which of its tools.

A grant says who may use a server, up to what trust level and side effects.
A session is a time-limited or revocable consent to use a grant.

Typical flow:
  mcp-runtime agent create <team-slug> --name <name>
  mcp-runtime access grant init <name> --server <server> --namespace <namespace> \
    --agent-id <agent-id> --tool <tool>
  mcp-runtime access grant apply --file grant.yaml
  mcp-runtime adapter proxy --runtime-url <server-url> --server <server> \
    --namespace <namespace> --agent-id <agent-id>

A team's namespace is mcp-team-<team-slug>.

Sign in first: mcp-runtime auth login --api-url <platform-url>
In the console: Access control.

Admin only: --use-kube changes grants directly in Kubernetes with kubectl and an
admin kubeconfig. Sessions always require the platform API.`,
	}

	mgr.BindUseKubeFlag(cmd)

	cmd.AddCommand(newGrantCmd(mgr), newSessionCmd(mgr), newExplainCmd(mgr))
	return cmd
}

func newGrantCmd(mgr *AccessManager) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "grant",
		Short: "Create and manage access grants",
		Long: `A grant says who may use a server, up to what trust level and side effects.

Next step: mcp-runtime access grant init --help

In the console: Access control.`,
	}
	cmd.AddCommand(newGrantInitCmd(mgr))
	cmd.AddCommand(newListCmd(mgr, GrantResource, "grants"))
	cmd.AddCommand(newGetCmd(mgr, GrantResource, "grant"))
	cmd.AddCommand(newApplyCmd(mgr, "grant"))
	cmd.AddCommand(newDeleteCmd(mgr, GrantResource, "grant"))
	cmd.AddCommand(newToggleCmd(mgr, GrantResource, "disable", "Disable a grant", true))
	cmd.AddCommand(newToggleCmd(mgr, GrantResource, "enable", "Enable a grant", false))
	cmd.AddCommand(newRevokeGrantSessionsCmd(mgr))
	return cmd
}

func newRevokeGrantSessionsCmd(mgr *AccessManager) *cobra.Command {
	var namespace string
	cmd := &cobra.Command{
		Use:     "revoke-sessions <grant-name>",
		Short:   "Revoke every session issued from a grant",
		Long:    "Revoke active agent sessions linked to this grant while leaving the grant itself enabled. This action uses the platform API and records audit events; --use-kube is not supported.\n\nSign in first: mcp-runtime auth login --api-url <platform-url>",
		Example: "  mcp-runtime access grant revoke-sessions <grant-name>\n  mcp-runtime access grant revoke-sessions <grant-name> --namespace mcp-team-acme",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.RevokeGrantSessions(args[0], namespace)
		},
	}
	cmd.Flags().StringVar(&namespace, "namespace", core.DefaultServerNamespace, nsUsage("grant"))
	return cmd
}

func newSessionCmd(mgr *AccessManager) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "session",
		Short: "Manage agent sessions",
		Long: `A session is a time-limited or revocable consent to use a grant. The adapter
creates one when an agent connects, so you rarely create sessions by hand.

Listing, getting, deleting, revoking and applying sessions use the platform API
(sign in with mcp-runtime auth login).

In the console: Access control.`,
	}
	cmd.AddCommand(newSessionInitCmd(mgr))
	cmd.AddCommand(newListCmd(mgr, SessionResource, "sessions"))
	cmd.AddCommand(newGetCmd(mgr, SessionResource, "session"))
	cmd.AddCommand(newApplyCmd(mgr, "session"))
	cmd.AddCommand(newDeleteCmd(mgr, SessionResource, "session"))
	cmd.AddCommand(newToggleCmd(mgr, SessionResource, "revoke", "Revoke an agent session", true))
	cmd.AddCommand(newToggleCmd(mgr, SessionResource, "unrevoke", "Restore a revoked session", false))
	return cmd
}

func newGrantInitCmd(mgr *AccessManager) *cobra.Command {
	opts := accessManifestInitOptions{}
	cmd := &cobra.Command{
		Use:   "init <name>",
		Short: "Write a grant file to review and apply",
		Long: `Write an access grant (MCPAccessGrant) to a YAML file. Nothing changes on the
platform until you apply it. Use --tool to allow named tools and --side-effect
to set what they may do: read, write or destructive.

Name at least one of --agent-id, --human-id, --team-id or --subject-from-token-file.
A grant to an agent also needs the agent's team ID. When you are signed in,
--agent-id alone is enough: the team ID is looked up and written for you.
Otherwise pass --team-id (see mcp-runtime agent get <agent-id>).

Next step: mcp-runtime access grant apply --file grant.yaml`,
		Example: `  mcp-runtime access grant init workspace-ops --server workspace-demo --namespace mcp-team-acme \
    --agent-id agt_01arz3ndektsv4rrffq69g5fav --tool echo --tool add --output grant.yaml
  # Not signed in: name the agent's team ID yourself
  mcp-runtime access grant init workspace-ops --server workspace-demo --namespace mcp-team-acme \
    --agent-id agt_01arz3ndektsv4rrffq69g5fav --team-id <team-id> --tool echo --output grant.yaml`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Name = args[0]
			return mgr.InitGrantManifest(opts)
		},
	}
	bindAccessInitCommonFlags(cmd, &opts, "grant")
	cmd.Flags().StringVar(&opts.SubjectFromTokenFile, "subject-from-token-file", "", "File containing a JWT; its sub claim becomes the human subject (grant to the identity a client will present; cannot be combined with --human-id)")
	cmd.Flags().Lookup("trust").Usage = "Maximum trust level: low, medium, or high"
	cmd.Flags().Lookup("team-id").Usage = "Team ID, not the slug; looked up from --agent-id when you are signed in (see mcp-runtime agent get <agent-id>)"
	cmd.Flags().StringVar(&opts.Mode, "mode", "enforce", "Grant policy mode: enforce or monitor")
	cmd.Flags().StringArrayVar(&opts.SideEffects, "side-effect", []string{"read"}, "Allowed side effect class: read, write, or destructive; repeat for multiple")
	cmd.Flags().StringArrayVar(&opts.Tools, "tool", nil, "Tool name to allow; repeat for multiple tools")
	cmd.Flags().StringArrayVar(&opts.ToolRules, "tool-rule", nil, "Tool rule as name:allow|deny:low|medium|high; repeat for mixed trust or deny rules")
	cmd.Flags().StringVar(&opts.ExpiresAt, "expires-at", "", "Optional RFC3339 expiry timestamp")
	cmd.Flags().StringVar(&opts.ExpiresIn, "expires-in", "", "Optional relative expiry duration, for example 1h or 30m")
	cmd.Flags().StringVar(&opts.Output, "output", "grant.yaml", "Output manifest path")
	return cmd
}

func newSessionInitCmd(mgr *AccessManager) *cobra.Command {
	opts := accessManifestInitOptions{}
	cmd := &cobra.Command{
		Use:   "init <name>",
		Short: "Write a session file for an administrator to apply",
		Long: `Write an agent session (MCPAgentSession) to a YAML file for an administrator to
apply. You rarely need this: the adapter creates sessions when an agent connects.

Next step: mcp-runtime access session apply --file session.yaml`,
		Example: `  mcp-runtime access session init build-session --server workspace-demo --namespace mcp-team-acme \
    --agent-id agt_01arz3ndektsv4rrffq69g5fav --output session.yaml`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Name = args[0]
			return mgr.InitSessionManifest(opts)
		},
	}
	bindAccessInitCommonFlags(cmd, &opts, "session")
	cmd.Flags().StringVar(&opts.UpstreamSecretName, "upstream-token-secret", "", "Optional Secret name containing an upstream token")
	cmd.Flags().StringVar(&opts.UpstreamSecretKey, "upstream-token-key", "token", "Secret key for --upstream-token-secret")
	cmd.Flags().StringVar(&opts.ExpiresAt, "expires-at", "", "Optional RFC3339 expiry timestamp")
	cmd.Flags().StringVar(&opts.ExpiresIn, "expires-in", "", "Optional relative expiry duration, for example 1h or 30m")
	cmd.Flags().Lookup("trust").Usage = "Consented trust level: low, medium, or high"
	cmd.Flags().BoolVar(&opts.Revoked, "revoked", false, "Initialize the session as revoked")
	cmd.Flags().StringVar(&opts.Output, "output", "session.yaml", "Output manifest path")
	return cmd
}

func bindAccessInitCommonFlags(cmd *cobra.Command, opts *accessManifestInitOptions, noun string) {
	cmd.Flags().StringVar(&opts.Namespace, "namespace", core.DefaultServerNamespace, "Namespace to create the "+noun+" in, and the server's namespace unless --server-namespace is set")
	cmd.Flags().StringVar(&opts.Server, "server", "", "Server name (required)")
	cmd.Flags().StringVar(&opts.ServerNamespace, "server-namespace", "", "Namespace of the server (default: the value of --namespace)")
	cmd.Flags().StringVar(&opts.HumanID, "human-id", "", "Human ID: platform user ID (see mcp-runtime team user list <team-slug>) or the sub claim from your identity provider")
	cmd.Flags().StringVar(&opts.AgentID, "agent-id", "", "Agent ID (agt_...; see mcp-runtime agent list <team-slug>)")
	cmd.Flags().StringVar(&opts.TeamID, "team-id", "", "Team ID, not the slug (see mcp-runtime agent get <agent-id>)")
	cmd.Flags().StringVar(&opts.Trust, "trust", "low", "Trust level: low, medium, or high")
	cmd.Flags().StringVar(&opts.PolicyVersion, "policy-version", policypkg.DefaultVersion, "Policy version")
	cmd.Flags().BoolVar(&opts.Force, "force", false, "Replace output file if it already exists")
	_ = cmd.MarkFlagRequired("server")
	core.AliasFlags(cmd.Flags(), core.IdentityFlagAliases)
}

// signInText says how to authenticate. Grants may also be changed directly in
// Kubernetes by an administrator with --use-kube; sessions are platform-API only
// (AccessManager rejects --use-kube for sessions).
func signInText(resource string) string {
	text := "Sign in first with mcp-runtime auth login --api-url <platform-url>"
	if resource == SessionResource {
		return text + "."
	}
	return text + ", or use --use-kube as an administrator."
}

// nsUsage describes --namespace on commands that act on one named resource.
// Team namespaces are TeamNamespacePrefix ("mcp-team-") plus the team slug
// (services/platform-api/internal/platformstore/teams.go).
func nsUsage(what string) string {
	return fmt.Sprintf("Namespace of the %s; team resources use mcp-team-<team-slug> (see the NAMESPACE column of list)", what)
}

func newListCmd(mgr *AccessManager, resource, label string) *cobra.Command {
	var namespace string
	var allNamespaces bool
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "List access " + label,
		Example: "  mcp-runtime access " + strings.TrimSuffix(label, "s") + " list\n  mcp-runtime access " + strings.TrimSuffix(label, "s") + " list --namespace mcp-team-acme",
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.ListAccessResources(resource, namespace, allNamespaces)
		},
	}
	cmd.Flags().StringVar(&namespace, "namespace", "", "List only this namespace (team resources use mcp-team-<team-slug>)")
	cmd.Flags().BoolVar(&allNamespaces, "all-namespaces", true, "List every namespace unless --namespace is set; use --all-namespaces=false to list only the default namespace ("+core.DefaultServerNamespace+")")
	return cmd
}

func newGetCmd(mgr *AccessManager, resource, label string) *cobra.Command {
	var namespace string
	cmd := &cobra.Command{
		Use:     "get <name>",
		Short:   "Get an access " + label,
		Long:    "Show one access " + label + " by name. " + signInText(resource) + "\n\nFind names and namespaces with: mcp-runtime access " + label + " list\n\nIn the console: Access control.",
		Example: "  mcp-runtime access " + label + " get <name>\n  mcp-runtime access " + label + " get <name> --namespace mcp-team-acme",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.GetAccessResource(resource, args[0], namespace)
		},
	}
	cmd.Flags().StringVar(&namespace, "namespace", core.DefaultServerNamespace, nsUsage(label))
	return cmd
}

func newApplyCmd(mgr *AccessManager, label string) *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:     "apply",
		Short:   "Apply a " + label + " file",
		Long:    "Create or update the " + label + " described in a YAML file. Sign in first.\n\nNext step: mcp-runtime access " + label + " list\n\nIn the console: Access control.",
		Example: "  mcp-runtime access " + label + " apply --file " + label + ".yaml",
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.ApplyAccessResource(file)
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "YAML file to apply (required)")
	_ = cmd.MarkFlagRequired("file")
	return cmd
}

func newDeleteCmd(mgr *AccessManager, resource, label string) *cobra.Command {
	var namespace string
	cmd := &cobra.Command{
		Use:     "delete <name>",
		Short:   "Delete an access " + label,
		Long:    "Delete one access " + label + " by name. " + signInText(resource) + "\n\nFind names and namespaces with: mcp-runtime access " + label + " list\n\nIn the console: Access control.",
		Example: "  mcp-runtime access " + label + " delete <name>\n  mcp-runtime access " + label + " delete <name> --namespace mcp-team-acme",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.DeleteAccessResource(resource, args[0], namespace)
		},
	}
	cmd.Flags().StringVar(&namespace, "namespace", core.DefaultServerNamespace, nsUsage(label))
	return cmd
}

func newToggleCmd(mgr *AccessManager, resource, use, short string, value bool) *cobra.Command {
	var namespace string
	cmd := &cobra.Command{
		Use:     use + " <name>",
		Short:   short,
		Long:    short + " by name. " + signInText(resource) + "\n\nFind names and namespaces with: mcp-runtime access " + resourceNoun(resource) + " list\n\nIn the console: Access control.",
		Example: "  mcp-runtime access " + resourceNoun(resource) + " " + use + " <name>\n  mcp-runtime access " + resourceNoun(resource) + " " + use + " <name> --namespace mcp-team-acme",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.ToggleAccessResource(resource, args[0], namespace, value)
		},
	}
	cmd.Flags().StringVar(&namespace, "namespace", core.DefaultServerNamespace, nsUsage(resourceNoun(resource)))
	return cmd
}
