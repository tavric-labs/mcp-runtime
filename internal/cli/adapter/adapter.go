// Package adapter routes the adapter top-level command for the certificate-
// authenticated HTTP proxy.
package adapter

import (
	"github.com/spf13/cobra"

	"mcp-runtime/internal/cli/core"
)

// New returns the adapter command.
func New(runtime *core.Runtime) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "adapter",
		Short: "Connect an MCP client through a local proxy",
		Long: `Connect an MCP client, such as Claude, Cursor or VS Code, to a server through
a local proxy on your machine. The proxy identifies your agent to the platform,
so the server's grants apply to every tool call.

Typical flow:
  mcp-runtime agent create <team-slug> --name <name>
  mcp-runtime access grant init <name> --server <server> --namespace <namespace> \
    --agent-id <agent-id> --tool <tool>
  mcp-runtime access grant apply --file grant.yaml
  mcp-runtime adapter proxy --runtime-url <server-url> --server <server> \
    --namespace <namespace> --agent-id <agent-id>

A team's namespace is mcp-team-<team-slug>.

Sign in first: mcp-runtime auth login --api-url <platform-url>
In the console: the Agents page shows the adapter command for an agent.

How identity works: with --server and --agent-id the adapter creates a session and
a client certificate through the platform API. You can also pass an existing
certificate with the --tls flags. When the server requires OAuth, the adapter
also forwards your bearer token and the gateway ties the certificate to it.

With --auth-mode header the adapter only forwards your application credentials;
no certificate or platform sign-in is used. Clients that can send those
credentials themselves do not need an adapter.`,
	}
	cmd.AddCommand(newProxyCmd(runtime))
	cmd.AddCommand(newEnrollCmd(runtime))
	cmd.AddCommand(newServiceCmd(runtime))
	return cmd
}
