package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/cli/platformapi"
)

type Manager struct{}

func New(_ *core.Runtime) *cobra.Command {
	mgr := &Manager{}
	cmd := &cobra.Command{
		Use:   "catalog",
		Short: "Find tools across the servers you can see",
		Long: `Find the tools offered by the MCP servers you can see. A tool is an action a
server offers. Description, endpoint and connect config appear with -o json.

Requires mcp-runtime auth login. In the console: Servers.`,
		Example: `  mcp-runtime catalog tools
  mcp-runtime catalog tool list_invoices --server payments`,
	}

	var filters catalogFilters
	toolsCmd := &cobra.Command{
		Use:   "tools",
		Short: "List tools across the servers you can see",
		Long: `List the tools offered by the MCP servers you can see, with the trust level each
requires and its side effect. Drift is declared (expected), missing (declared
but not reported live) or ungoverned (served but never declared).

A HINT column appears when a running server advertises, in its MCP tool
annotations, a side effect that differs from the managed value: suggest (no
managed value yet), raise (the server advertises a more severe side effect) or
downgrade_blocked (less severe; the managed value is kept). Annotations are the
server's claims. They never change what is enforced: to accept one, set the
tool's sideEffect in servers.yaml and deploy again.

Requires mcp-runtime auth login. Description, endpoint and connect config appear
with -o json. In the console: Servers.`,
		Example: `  mcp-runtime catalog tools
  mcp-runtime catalog tools --side-effect destructive
  mcp-runtime catalog tools --server payments -o json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.ListTools(filters)
		},
	}
	bindToolFilterFlags(toolsCmd, &filters)

	var detailFilters catalogFilters
	toolCmd := &cobra.Command{
		Use:   "tool <name>",
		Short: "Show one tool by name",
		Long: `Show one tool by name. Use -o json for its description, endpoint and connect
config. Requires mcp-runtime auth login. List names with: mcp-runtime catalog tools`,
		Example: `  mcp-runtime catalog tool list_invoices
  mcp-runtime catalog tool list_invoices --server payments -o json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.GetTool(args[0], detailFilters)
		},
	}
	bindToolFilterFlags(toolCmd, &detailFilters)

	cmd.AddCommand(toolsCmd, toolCmd)
	return cmd
}

type catalogFilters struct {
	Query      string
	Namespace  string
	Team       string
	Server     string
	Trust      string
	SideEffect string
	Risk       string
	Drift      string
	HintReview string
	Output     string
}

func bindToolFilterFlags(cmd *cobra.Command, filters *catalogFilters) {
	cmd.Flags().StringVarP(&filters.Query, "query", "q", "", "Search text")
	cmd.Flags().StringVar(&filters.Namespace, "namespace", "", "Namespace filter")
	cmd.Flags().StringVar(&filters.Team, "team", "", "Filter to a team slug (for example, acme); a team ID is also accepted")
	cmd.Flags().StringVar(&filters.Server, "server", "", "Server name filter")
	cmd.Flags().StringVar(&filters.SideEffect, "side-effect", "", "Side effect filter: read, write, destructive")
	cmd.Flags().StringVar(&filters.Trust, "trust", "", "Required trust filter: low, medium, high")
	cmd.Flags().StringVar(&filters.Risk, "risk", "", "Informational risk level filter: low, medium, high")
	cmd.Flags().StringVar(&filters.Drift, "drift", "", "Drift filter: declared, ungoverned, missing")
	cmd.Flags().StringVar(&filters.HintReview, "hint-review", "", "Server annotation filter: suggest, raise, downgrade_blocked, match")
	cmd.Flags().StringVarP(&filters.Output, "output", "o", "table", "Output format: table, json, yaml")
}

func (m *Manager) ListTools(filters catalogFilters) error {
	client, err := platformapi.NewPlatformClient()
	if err != nil {
		return platformapi.AuthRequiredError(err)
	}
	query := filters.queryMap()
	if query["team"], err = resolveTeamFilter(context.Background(), client, filters.Team); err != nil {
		return err
	}
	rows, err := client.ListRuntimeTools(context.Background(), query)
	if err != nil {
		return err
	}
	return printToolRows(rows, filters.Output, filters.active())
}

func (m *Manager) GetTool(name string, filters catalogFilters) error {
	name = strings.TrimSpace(name)
	filtersMap := filters.queryMap()
	if strings.TrimSpace(filters.Query) == "" {
		filtersMap["query"] = name
	}
	client, err := platformapi.NewPlatformClient()
	if err != nil {
		return platformapi.AuthRequiredError(err)
	}
	if filtersMap["team"], err = resolveTeamFilter(context.Background(), client, filters.Team); err != nil {
		return err
	}
	rows, err := client.ListRuntimeTools(context.Background(), filtersMap)
	if err != nil {
		return err
	}
	matched := make([]platformapi.RuntimeToolRow, 0, len(rows))
	for _, row := range rows {
		if strings.EqualFold(row.ToolName, strings.TrimSpace(name)) {
			if filters.Server != "" && row.ServerName != filters.Server {
				continue
			}
			matched = append(matched, row)
		}
	}
	if len(matched) == 0 {
		return core.NewWithBase(nil, fmt.Sprintf("tool %q not found. List names with: mcp-runtime catalog tools", name))
	}
	return printToolRows(matched, filters.Output, filters.active())
}

// resolveTeamFilter turns the --team value into the team ID the tools API
// filters on. The value is a team slug, as in server list and server deploy.
// A team ID is still accepted: if no team has that slug and the value is a
// UUID (team IDs are UUIDs), it is passed through as an ID.
func resolveTeamFilter(ctx context.Context, client *platformapi.PlatformClient, value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	team, err := client.GetTeam(ctx, value)
	if err == nil {
		if strings.TrimSpace(team.ID) == "" {
			return "", core.NewWithBase(nil, fmt.Sprintf("team %q has no ID; cannot filter tools", value))
		}
		return team.ID, nil
	}
	if _, parseErr := uuid.Parse(value); parseErr == nil && strings.HasPrefix(err.Error(), "API 404") {
		return value, nil
	}
	return "", err
}

func (f catalogFilters) queryMap() map[string]string {
	return map[string]string{
		"query":       f.Query,
		"namespace":   f.Namespace,
		"team":        f.Team,
		"server":      f.Server,
		"trust":       f.Trust,
		"side_effect": f.SideEffect,
		"risk":        f.Risk,
		"drift":       f.Drift,
		"hint_review": f.HintReview,
	}
}

// active reports whether any filter narrows the listing.
func (f catalogFilters) active() bool {
	for _, value := range f.queryMap() {
		if strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}

func printToolRows(rows []platformapi.RuntimeToolRow, output string, filtered bool) error {
	switch strings.ToLower(strings.TrimSpace(output)) {
	case "", "table":
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		// The HINT column appears only when a tool has a server annotation to
		// review, so a listing without any reads as it always has.
		showHints := false
		for _, row := range rows {
			if hintCell(row.Hints) != "-" {
				showHints = true
				break
			}
		}
		header := "TOOL\tSERVER\tNAMESPACE\tTRUST\tSIDE_EFFECT\tRISK\tDRIFT"
		if showHints {
			header += "\tHINT"
		}
		_, _ = fmt.Fprintln(tw, header)
		for _, row := range rows {
			line := fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t%s\t%s",
				row.ToolName,
				row.ServerName,
				row.Namespace,
				valueOrDash(row.RequiredTrust),
				valueOrDash(row.SideEffect),
				valueOrDash(row.RiskLevel),
				valueOrDash(row.DriftStatus),
			)
			if showHints {
				line += "\t" + hintCell(row.Hints)
			}
			_, _ = fmt.Fprintln(tw, line)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		if len(rows) == 0 {
			if filtered {
				fmt.Fprintln(os.Stderr, "No tools match these filters. Remove the filters to see all.")
			} else {
				fmt.Fprintln(os.Stderr, "No tools found. Check published servers with: mcp-runtime server list")
			}
		}
		return nil
	case "json":
		data, err := json.MarshalIndent(map[string]any{"tools": rows}, "", "  ")
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(append(data, '\n'))
		return err
	case "yaml":
		data, err := yaml.Marshal(map[string]any{"tools": rows})
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(data)
		return err
	default:
		return core.NewWithBase(nil, "output must be table, json, or yaml")
	}
}

func valueOrDash(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "-"
	}
	return value
}

// hintCell shows a server annotation only when it needs the owner's
// attention: an agreeing hint, or none, is a dash.
func hintCell(hints *platformapi.RuntimeToolHints) string {
	if hints == nil || hints.SuggestedSideEffect == "" {
		return "-"
	}
	switch hints.Review {
	case "suggest", "raise", "downgrade_blocked":
		return hints.SuggestedSideEffect + " (" + hints.Review + ")"
	}
	return "-"
}
