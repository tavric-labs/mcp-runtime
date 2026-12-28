package team

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"golang.org/x/term"

	"mcp-runtime/internal/cli/core"
)

// teamUserPasswordPrompt is replaceable by tests and never echoes password input.
var teamUserPasswordPrompt = func(stderr io.Writer, prompt string) (string, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", fmt.Errorf("team user create needs an interactive terminal to ask for the password; or pipe it with --password-stdin")
	}
	fmt.Fprint(stderr, prompt)
	password, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(stderr)
	return string(password), err
}

func readTeamUserPassword(cmd *cobra.Command, fromStdin bool) (string, error) {
	var password string
	if fromStdin {
		data, err := io.ReadAll(cmd.InOrStdin())
		if err != nil {
			return "", fmt.Errorf("read password from stdin: %w", err)
		}
		password = strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	} else {
		first, err := teamUserPasswordPrompt(cmd.ErrOrStderr(), "New platform account password (at least 8 characters): ")
		if err != nil {
			return "", fmt.Errorf("read password securely: %w", err)
		}
		second, err := teamUserPasswordPrompt(cmd.ErrOrStderr(), "Confirm platform account password: ")
		if err != nil {
			return "", fmt.Errorf("read password confirmation securely: %w", err)
		}
		if first != second {
			return "", fmt.Errorf("passwords do not match")
		}
		password = first
	}
	if len(password) < 8 {
		return "", fmt.Errorf("password must be at least 8 characters")
	}
	return password, nil
}

func New(runtime *core.Runtime) *cobra.Command {
	return NewWithManager(NewManager(runtime.Logger()))
}

func NewWithManager(mgr *Manager) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "team",
		Short: "Manage teams and their members",
		Long: `Create, list and delete teams, and manage who belongs to them.

A team has a slug (a short team ID, used in commands) and a namespace, which is
where its MCP servers live.

Sign in first: mcp-runtime auth login --api-url <platform-url>
Only platform administrators can create and delete teams. Administrators and
team owners can change a team's members.

In the console: Teams

Next: mcp-runtime team user create <team-slug> --email <email> --role owner`,
		Example: `  mcp-runtime team list
  mcp-runtime team create <team-slug> --name "Acme Corp"
  mcp-runtime team user list <team-slug>
  mcp-runtime team delete <team-slug> --yes`,
	}

	var listOutput string
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List teams",
		Long: `List teams with their slug, name and namespace. Administrators see every team;
other users see their own teams.

In the console: Teams`,
		Example: "  mcp-runtime team list\n  mcp-runtime team list --output json",
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.ListTeams(listOutput)
		},
	}
	listCmd.Flags().StringVarP(&listOutput, "output", "o", "text", "Output format: text or json")

	var name string
	var createJSON bool
	createCmd := &cobra.Command{
		Use:   "create <team-slug>",
		Short: "Create a team and its namespace",
		Long: `Create a team and the namespace where its MCP servers live. <team-slug> is the
short team ID. You must be a platform administrator.

In the console: Teams

Next: mcp-runtime team user create <team-slug> --email <email> --role owner`,
		Example: `  mcp-runtime team create <team-slug>
  mcp-runtime team create <team-slug> --name "Acme Corp"
  mcp-runtime team create <team-slug> --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.CreateTeam(args[0], name, createJSON)
		},
	}
	createCmd.Flags().StringVar(&name, "name", "", "Display name for the team (defaults to slug)")
	createCmd.Flags().BoolVar(&createJSON, "json", false, "Print the created team as JSON")

	var deleteYes, deleteJSON bool
	deleteCmd := &cobra.Command{
		Use:   "delete <team-slug>",
		Short: "Delete a team from the platform",
		Long: `Delete a team. The team, its memberships and its namespace record are removed
from the platform, so the team leaves every list and its members lose access to
it. You must be a platform administrator. This cannot be undone here, so --yes
is required.

The team's Kubernetes namespace stays, with the MCP servers, grants and sessions
in it, and the team's agents are not deactivated. Delete the servers and
deactivate the agents first if they should stop:
  mcp-runtime server list --team <team-slug>
  mcp-runtime agent list <team-slug>

Find the slug with: mcp-runtime team list

In the console: Teams`,
		Example: `  mcp-runtime team delete <team-slug> --yes
  mcp-runtime team delete <team-slug> --yes --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.DeleteTeam(args[0], deleteYes, deleteJSON)
		},
	}
	deleteCmd.Flags().BoolVar(&deleteYes, "yes", false, "Confirm deleting the team")
	deleteCmd.Flags().BoolVar(&deleteJSON, "json", false, "Print the deletion result as JSON")

	var userEmail string
	var userUsername string
	var userPasswordStdin bool
	var userRole string
	userCmd := &cobra.Command{
		Use:   "user",
		Short: "Create, add, list and remove team members",
		Long: `Manage the members of a team. Members have the role member or owner.

Administrators and team owners can create, add and remove members. Any member of
a team can list it.

In the console: Teams`,
		Example: `  mcp-runtime team user create <team-slug> --email <email> --role owner
  mcp-runtime team user list <team-slug>`,
	}
	userCreateCmd := &cobra.Command{
		Use:   "create <team-slug>",
		Short: "Create a password account and add it to a team",
		Long: `Create a new account that signs in with email and password, and add it to a
team. You must be an administrator or an owner of the team.

The password is asked for twice and is not shown; it needs at least 8
characters. For scripts, send it on stdin with --password-stdin.

If the email already has an account, use mcp-runtime team user add instead.

In the console: Teams

Next: mcp-runtime team user list <team-slug>`,
		Example: `  mcp-runtime team user create <team-slug> --email <email>
  mcp-runtime team user create <team-slug> --email <email> --role owner
  mcp-runtime team user create <team-slug> --email <email> --password-stdin < password.txt`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			email, err := core.ResolveEmailAlias(userEmail, userUsername)
			if err != nil {
				return err
			}
			if email == "" {
				return errors.New("email is required (use --email or --username)")
			}
			password, err := readTeamUserPassword(cmd, userPasswordStdin)
			if err != nil {
				return err
			}
			return mgr.CreateTeamUser(args[0], email, password, userRole)
		},
	}
	userCreateCmd.Flags().StringVar(&userEmail, "email", "", "Platform account email")
	userCreateCmd.Flags().StringVar(&userUsername, "username", "", "Alias for --email")
	userCreateCmd.Flags().BoolVar(&userPasswordStdin, "password-stdin", false, "Read the platform account password from stdin instead of prompting")
	userCreateCmd.Flags().StringVar(&userRole, "role", "member", "Team role for the user: member or owner")

	var existingRole string
	userAddCmd := &cobra.Command{
		Use:   "add <team-slug> <user-id>",
		Short: "Add an existing user to a team or change their role",
		Long: `Add an existing account to a team, or change the role of a current member. The
password does not change. You must be an administrator or an owner of the team.

Find the user ID with: mcp-runtime team user list <team-slug>
That list shows current members only. For someone new to the team, list a team
they already belong to.

In the console: Teams`,
		Example: `  mcp-runtime team user add <team-slug> <user-id>
  mcp-runtime team user add <team-slug> <user-id> --role owner`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.AddTeamUser(args[0], args[1], existingRole)
		},
	}
	userAddCmd.Flags().StringVar(&existingRole, "role", "member", "Team role for the user: member or owner")

	var userListOutput string
	userListCmd := &cobra.Command{
		Use:   "list <team-slug>",
		Short: "List the members of a team",
		Long: `List a team's members with their email, user ID and role. You must be an
administrator or a member of the team.

In the console: Teams`,
		Example: "  mcp-runtime team user list <team-slug>\n  mcp-runtime team user list <team-slug> --output json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.ListTeamUsers(args[0], userListOutput)
		},
	}
	userListCmd.Flags().StringVarP(&userListOutput, "output", "o", "text", "Output format: text or json")
	var confirmLastOwner, removeJSON bool
	userRemoveCmd := &cobra.Command{
		Use:   "remove <team-slug> <user-id>",
		Short: "Remove a member from a team",
		Long: `Remove a user from one team. Their account, API keys and sessions stay; to
disable the whole account, use mcp-runtime user deactivate. You must be an
administrator or an owner of the team. Removing the only owner needs
--confirm-last-owner.

Find the user ID with: mcp-runtime team user list <team-slug>

In the console: Teams`,
		Example: "  mcp-runtime team user remove <team-slug> <user-id>\n  mcp-runtime team user remove <team-slug> <user-id> --json",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.RemoveTeamUser(args[0], args[1], confirmLastOwner, removeJSON)
		},
	}
	userRemoveCmd.Flags().BoolVar(&confirmLastOwner, "confirm-last-owner", false, "Allow removing the team's only owner")
	userRemoveCmd.Flags().BoolVar(&removeJSON, "json", false, "Print the removal result as JSON")
	userCmd.AddCommand(userCreateCmd, userAddCmd, userListCmd, userRemoveCmd)

	initCmd := &cobra.Command{
		Use:    "init [slug]",
		Short:  "Deprecated: use team create instead",
		Hidden: true,
		Long:   "team init required direct Kubernetes administration. Use `mcp-runtime team create <slug>` for the normal platform-backed flow.",
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mgr.InitTeam(InitOptions{Slug: args[0]})
		},
	}

	cmd.AddCommand(listCmd, createCmd, deleteCmd, userCmd, initCmd)
	return cmd
}
