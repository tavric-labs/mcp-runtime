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
    --namespace <namespace> --agent-id <agent-id>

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
			hint("Next: mcp-runtime access grant init <grant-name> --server <server> --namespace <server-namespace> --agent-id %s --tool <tool>", agent.ID)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Display name, 1-64 characters (required)")
	return cmd
}

func newListCmd() *cobra.Command {
	var status, query, cursor, output string
	var limit int
	cmd := &cobra.Command{
		Use:   "list <team-slug>",
		Short: "List agents in a team",
		Long:  "List a team's agents and their agent IDs.\n\nIn the console: Agents.",
		Example: `  mcp-runtime agent list acme
  mcp-runtime agent list acme --status active --limit 50`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			asJSON, err := core.ParseListOutput(output)
			if err != nil {
				return err
			}
			client, err := platformapi.NewPlatformClient()
			if err != nil {
				return err
			}
			page, err := client.ListAgents(context.Background(), args[0], status, query, cursor, limit)
			if err != nil {
				return err
			}
			if asJSON {
				rows := make([]agentRow, 0, len(page.Agents))
				for _, item := range page.Agents {
					rows = append(rows, agentRow{ID: item.ID, Name: item.Name, Status: item.Status, Team: item.TeamSlug})
				}
				return core.WriteJSON(cmd.OutOrStdout(), agentListJSON{Agents: rows, NextCursor: page.NextCursor})
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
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
	cmd.Flags().StringVar(&status, "status", "", "Show only agents with this status: active or inactive")
	cmd.Flags().StringVar(&query, "query", "", "Show only agents whose name contains this text (case-insensitive)")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Continue from the token printed after a previous list (\"More agents are available; pass --cursor ...\")")
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum records (1-200)")
	cmd.Flags().StringVarP(&output, "output", "o", "text", "Output format: text or json")
	return cmd
}

// agentRow is one agent in "agent list --output json"; it carries the table's columns.
type agentRow struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Team   string `json:"team"`
}

type agentListJSON struct {
	Agents     []agentRow `json:"agents"`
	NextCursor string     `json:"next_cursor,omitempty"`
}

func newGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <agent-id>",
		Short: "Show an agent's details",
		Long: `Show an agent's name, team and status. The Team line also shows the team ID
that access grant init takes as --team-id.

Find the agent ID with: mcp-runtime agent list <team-slug>

In the console: Agents.`,
		Example: "  mcp-runtime agent get agt_01arz3ndektsv4rrffq69g5fav",
		Args:    cobra.ExactArgs(1),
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
		Long: `Change an agent's display name. Its agent ID, grants and sessions are not
affected. You must be an administrator or an owner of the agent's team.

Find the agent ID with: mcp-runtime agent list <team-slug>

In the console: Agents.`,
		Example: `  mcp-runtime agent rename agt_01arz3ndektsv4rrffq69g5fav --name "Build assistant"`,
		Args:    cobra.ExactArgs(1),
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
	long := "Stop an agent from being used. Its history is kept and its active sessions are revoked. This revokes active sessions immediately, so --yes is required. You must be an administrator or an owner of the agent's team. Undo with: mcp-runtime agent reactivate <agent-id>\n\nFind the agent ID with: mcp-runtime agent list <team-slug>\n\nIn the console: Agents."
	if active {
		long = "Make a deactivated agent usable again. You must be an administrator or an owner of the agent's team.\n\nFind the agent ID with: mcp-runtime agent list <team-slug> --status inactive\n\nIn the console: Agents."
	}
	var yes bool
	cmd := &cobra.Command{
		Use:     action + " <agent-id>",
		Short:   strings.ToUpper(action[:1]) + action[1:] + " an agent",
		Long:    long,
		Example: "  mcp-runtime agent " + action + " agt_01arz3ndektsv4rrffq69g5fav",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !active && !yes {
				return fmt.Errorf("deactivating an agent revokes its active sessions; pass --yes to confirm")
			}
			client, err := platformapi.NewPlatformClient()
			if err != nil {
				return err
			}
			agent, err := client.SetAgentActive(context.Background(), args[0], active)
			if err != nil {
				return err
			}
			core.Success(fmt.Sprintf("%sd agent %s (status: %s)", strings.ToUpper(action[:1])+action[1:], agent.ID, agent.Status))
			if !active {
				hint("Undo: mcp-runtime agent reactivate %s", agent.ID)
			}
			return nil
		},
	}
	if !active {
		cmd.Example = "  mcp-runtime agent deactivate <agent-id> --yes"
		cmd.Flags().BoolVar(&yes, "yes", false, "Confirm deactivation and session revocation")
	}
	return cmd
}
