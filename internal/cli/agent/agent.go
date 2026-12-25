package agent

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/cli/platformapi"
)

// hintWriter receives next-step hints so that stdout stays machine readable.
var hintWriter io.Writer = os.Stderr

func hint(format string, args ...any) {
	_, _ = fmt.Fprintf(hintWriter, format+"\n", args...)
}

func New(runtime *core.Runtime) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Manage agent identities used in grants",
		Long: `An agent is a team-owned identity that an MCP client uses. Its agent ID never
changes, and grants and sessions refer to it. Deactivating an agent keeps its
history and revokes its active sessions.

Typical flow:
  mcp-runtime agent create <team-slug> --name <name>
  mcp-runtime access grant init <name> --server <server> --namespace <namespace> \
    --agent-id <agent-id> --tool <tool>
  mcp-runtime access grant apply --file grant.yaml
  mcp-runtime adapter proxy --runtime-url <server-url> --server <server> \
    --namespace <namespace> --agent <agent-id>

A team's namespace is mcp-team-<team-slug>.

Sign in first: mcp-runtime auth login --api-url <platform-url>
In the console: Agents.`,
	}
	cmd.AddCommand(newCreateCmd(), newListCmd(), newGetCmd(), newRenameCmd(), newStatusCmd("deactivate", false), newStatusCmd("reactivate", true))
	_ = runtime
	return cmd
}

func newCreateCmd() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "create <team-slug>",
		Short: "Create an agent in a team",
		Long: `Create an agent in a team and print its agent ID.

Next step: give it access with mcp-runtime access grant init.

In the console: Agents.`,
		Example: `  mcp-runtime agent create acme --name "Build assistant"`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(name) == "" {
				return fmt.Errorf("--name is required")
			}
			client, err := platformapi.NewPlatformClient()
			if err != nil {
				return err
			}
			agent, err := client.CreateAgent(context.Background(), args[0], name)
			if err != nil {
				return err
			}
			core.Success(fmt.Sprintf("Created agent %s (%s) in team %s", agent.Name, agent.ID, agent.TeamSlug))
			hint("Next: mcp-runtime access grant init <name> --server <server> --namespace <namespace> --agent-id %s", agent.ID)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Display name, 1-64 characters (required)")
	return cmd
}

func newListCmd() *cobra.Command {
	var status, query, cursor string
	var limit int
	cmd := &cobra.Command{
		Use:   "list <team-slug>",
		Short: "List agents in a team",
		Long:  "List a team's agents and their agent IDs.\n\nIn the console: Agents.",
		Example: `  mcp-runtime agent list acme
  mcp-runtime agent list acme --status active --limit 50`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := platformapi.NewPlatformClient()
			if err != nil {
				return err
			}
			page, err := client.ListAgents(context.Background(), args[0], status, query, cursor, limit)
			if err != nil {
				return err
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "ID\tNAME\tSTATUS\tTEAM")
			for _, item := range page.Agents {
				_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", item.ID, item.Name, item.Status, item.TeamSlug)
			}
			if err := w.Flush(); err != nil {
				return err
			}
			if len(page.Agents) == 0 && page.NextCursor == "" {
				if status != "" || query != "" || cursor != "" {
					hint("No agents match these filters. Run without --status, --query or --cursor to see all.")
				} else {
					hint("No agents yet. Create one: mcp-runtime agent create %s --name <name>", args[0])
				}
			}
			if page.NextCursor != "" {
				core.Info("More agents are available; pass --cursor " + page.NextCursor)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&status, "status", "", "Filter by active or inactive status")
	cmd.Flags().StringVar(&query, "query", "", "Filter by agent name")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Continue a paginated result")
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum records (1-200)")
	return cmd
}

func newGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <agent-id>",
		Short: "Show an agent's details",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := platformapi.NewPlatformClient()
			if err != nil {
				return err
			}
			agent, err := client.GetAgent(context.Background(), args[0])
			if err != nil {
				return err
			}
			fmt.Printf("ID: %s\nName: %s\nTeam: %s (%s)\nStatus: %s\nCreated: %s\nUpdated: %s\n", agent.ID, agent.Name, agent.TeamSlug, agent.TeamID, agent.Status, agent.CreatedAt, agent.UpdatedAt)
			return nil
		},
	}
}

func newRenameCmd() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "rename <agent-id>",
		Short: "Rename an agent without changing its ID",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(name) == "" {
				return fmt.Errorf("--name is required")
			}
			client, err := platformapi.NewPlatformClient()
			if err != nil {
				return err
			}
			agent, err := client.RenameAgent(context.Background(), args[0], name)
			if err != nil {
				return err
			}
			core.Success(fmt.Sprintf("Renamed agent %s to %q", agent.ID, agent.Name))
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "New display name, 1-64 characters (required)")
	return cmd
}

func newStatusCmd(action string, active bool) *cobra.Command {
	long := "Stop an agent from being used. Its history is kept and its active sessions are revoked.\n\nIn the console: Agents."
	if active {
		long = "Make a deactivated agent usable again.\n\nIn the console: Agents."
	}
	return &cobra.Command{
		Use:   action + " <agent-id>",
		Short: strings.ToUpper(action[:1]) + action[1:] + " an agent",
		Long:  long,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := platformapi.NewPlatformClient()
			if err != nil {
				return err
			}
			agent, err := client.SetAgentActive(context.Background(), args[0], active)
			if err != nil {
				return err
			}
			core.Success(fmt.Sprintf("%sd agent %s (status: %s)", strings.ToUpper(action[:1])+action[1:], agent.ID, agent.Status))
			return nil
		},
	}
}
