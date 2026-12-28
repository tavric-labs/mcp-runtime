package team

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"go.uber.org/zap"

	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/cli/platformapi"
)

type Manager struct {
	logger *zap.Logger
}

func NewManager(logger *zap.Logger) *Manager {
	return &Manager{logger: logger}
}

// InitOptions is kept only so the deprecated team init command can reject with a
// clear message without preserving the old direct-kubectl implementation.
type InitOptions struct {
	Slug string
}

// teamRow is one team in "team list --output json"; it carries the table's columns.
type teamRow struct {
	Slug      string `json:"slug"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

// teamResultJSON is the "team create --json" result.
type teamResultJSON struct {
	ID        string `json:"id"`
	Slug      string `json:"slug"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

// teamDeletedJSON is the "team delete --json" result.
type teamDeletedJSON struct {
	Team    string `json:"team"`
	Deleted bool   `json:"deleted"`
}

// memberRemovedJSON is the "team user remove --json" result.
type memberRemovedJSON struct {
	Team    string `json:"team"`
	UserID  string `json:"user_id"`
	Removed bool   `json:"removed"`
}

// memberRow is one member in "team user list --output json"; it carries the table's columns.
type memberRow struct {
	Email     string `json:"email"`
	UserID    string `json:"user_id"`
	Role      string `json:"role"`
	Team      string `json:"team"`
	Namespace string `json:"namespace"`
}

func (m *Manager) ListTeams(output string) error {
	asJSON, err := core.ParseListOutput(output)
	if err != nil {
		return err
	}
	client, err := platformapi.NewPlatformClient()
	if err != nil {
		return err
	}
	teams, err := client.ListTeams(context.Background())
	if err != nil {
		return err
	}

	if asJSON {
		rows := make([]teamRow, 0, len(teams))
		for _, team := range teams {
			rows = append(rows, teamRow{Slug: team.Slug, Name: team.Name, Namespace: team.Namespace})
		}
		return core.WriteJSON(os.Stdout, rows)
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "SLUG\tNAME\tNAMESPACE")
	for _, team := range teams {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", team.Slug, team.Name, team.Namespace)
	}
	_ = tw.Flush()
	if len(teams) == 0 {
		fmt.Fprintln(os.Stderr, "No teams yet. Create one: mcp-runtime team create <team-slug> (administrators only)")
	}
	return nil
}

func (m *Manager) CreateTeam(slug, name string, asJSON bool) error {
	client, err := platformapi.NewPlatformClient()
	if err != nil {
		return err
	}
	slug = strings.TrimSpace(slug)
	name = strings.TrimSpace(name)
	if name == "" {
		name = slug
	}
	team, err := client.CreateTeam(context.Background(), slug, name)
	if err != nil {
		return err
	}
	if asJSON {
		return core.WriteJSON(os.Stdout, teamResultJSON{ID: team.ID, Slug: team.Slug, Name: team.Name, Namespace: team.Namespace})
	}
	core.Success(fmt.Sprintf("Created team %s (namespace: %s)", team.Slug, team.Namespace))
	fmt.Fprintf(os.Stderr, "Next: mcp-runtime team user create %s --email <email> --role owner\n", team.Slug)
	return nil
}

// teamDeleteLeftBehind names what the platform keeps when a team is deleted.
const teamDeleteLeftBehind = "The team's Kubernetes namespace and the MCP servers, grants and sessions in it are not removed, and its agents are not deactivated."

// DeleteTeam removes a team's platform record. It asks for --yes first because
// members lose the team at once and the command has no undo.
func (m *Manager) DeleteTeam(slug string, yes, asJSON bool) error {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return errors.New("team slug is required")
	}
	if !yes {
		return fmt.Errorf("deleting team %s removes the team, its memberships and its namespace record from the platform, and cannot be undone here. %s Pass --yes to confirm", slug, teamDeleteLeftBehind)
	}
	client, err := platformapi.NewPlatformClient()
	if err != nil {
		return err
	}
	if err := client.DeleteTeam(context.Background(), slug); err != nil {
		return explainTeamDeleteError(slug, err)
	}
	if asJSON {
		return core.WriteJSON(os.Stdout, teamDeletedJSON{Team: slug, Deleted: true})
	}
	core.Success(fmt.Sprintf("Deleted team %s", slug))
	fmt.Fprintln(os.Stderr, teamDeleteLeftBehind)
	return nil
}

// explainTeamDeleteError turns the API's refusals into what to do next.
func explainTeamDeleteError(slug string, err error) error {
	message := err.Error()
	switch {
	case strings.HasPrefix(message, "API 404"):
		return fmt.Errorf("team %q not found; list teams with: mcp-runtime team list", slug)
	case strings.HasPrefix(message, "API 403"):
		return fmt.Errorf("only platform administrators can delete teams (%s)", message)
	}
	return err
}

func (m *Manager) ListTeamUsers(slug, output string) error {
	asJSON, err := core.ParseListOutput(output)
	if err != nil {
		return err
	}
	client, err := platformapi.NewPlatformClient()
	if err != nil {
		return err
	}
	members, err := client.ListTeamMembers(context.Background(), strings.TrimSpace(slug))
	if err != nil {
		return err
	}

	if asJSON {
		rows := make([]memberRow, 0, len(members))
		for _, member := range members {
			rows = append(rows, memberRow{Email: member.Email, UserID: member.UserID, Role: member.Role, Team: member.TeamSlug, Namespace: member.TeamNamespace})
		}
		return core.WriteJSON(os.Stdout, rows)
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "EMAIL\tUSER ID\tROLE\tTEAM\tNAMESPACE")
	for _, member := range members {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", member.Email, member.UserID, member.Role, member.TeamSlug, member.TeamNamespace)
	}
	_ = tw.Flush()
	if len(members) == 0 {
		fmt.Fprintf(os.Stderr, "No members yet. Add one: mcp-runtime team user create %s --email <email>\n", strings.TrimSpace(slug))
	}
	return nil
}

func (m *Manager) CreateTeamUser(slug, email, password, role string) error {
	client, err := platformapi.NewPlatformClient()
	if err != nil {
		return err
	}
	slug = strings.TrimSpace(slug)
	email = strings.TrimSpace(email)
	role = strings.TrimSpace(role)
	if email == "" {
		return errors.New("email is required (use --email or --username)")
	}
	if strings.TrimSpace(password) == "" {
		return errors.New("password is required")
	}
	if role == "" {
		role = "member"
	}
	member, err := client.CreateTeamUser(context.Background(), slug, email, password, role)
	if err != nil {
		return explainTeamUserCreateError(slug, err)
	}
	core.Success(fmt.Sprintf("%s is now %s in team %s", member.Email, member.Role, member.TeamSlug))
	return nil
}

func explainTeamUserCreateError(slug string, err error) error {
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "users_email_key") || strings.Contains(message, "duplicate key value") ||
		strings.Contains(message, "a user with this email already exists") {
		// The member list only shows people already in that team.
		return fmt.Errorf(`platform user already exists
Find their user ID in a team they already belong to: mcp-runtime team user list <other-team-slug> (or in the console under Teams)
Run: mcp-runtime team user add %s <user-id> --role member (or --role owner)`, slug)
	}
	return err
}

func (m *Manager) AddTeamUser(slug, userID, role string) error {
	slug = strings.TrimSpace(slug)
	userID = strings.TrimSpace(userID)
	role = strings.TrimSpace(role)
	if slug == "" || userID == "" {
		return errors.New("team slug and user ID are required")
	}
	if role != "member" && role != "owner" {
		return errors.New("role must be member or owner")
	}
	client, err := platformapi.NewPlatformClient()
	if err != nil {
		return err
	}
	member, err := client.UpsertTeamMember(context.Background(), slug, userID, role)
	if err != nil {
		return err
	}
	who := member.Email
	if who == "" {
		who = member.UserID
	}
	core.Success(fmt.Sprintf("%s is now %s in team %s", who, member.Role, member.TeamSlug))
	return nil
}

func (m *Manager) RemoveTeamUser(slug, userID string, confirmLastOwner, asJSON bool) error {
	slug = strings.TrimSpace(slug)
	userID = strings.TrimSpace(userID)
	if slug == "" || userID == "" {
		return errors.New("team slug and user ID are required")
	}
	client, err := platformapi.NewPlatformClient()
	if err != nil {
		return err
	}
	members, err := client.ListTeamMembers(context.Background(), slug)
	if err != nil {
		return err
	}
	if isLastTeamOwner(members, userID) && !confirmLastOwner {
		return errors.New("this user is the team's only owner; rerun with --confirm-last-owner to confirm removal")
	}
	if err := client.DeleteTeamMember(context.Background(), slug, userID); err != nil {
		return err
	}
	if asJSON {
		return core.WriteJSON(os.Stdout, memberRemovedJSON{Team: slug, UserID: userID, Removed: true})
	}
	core.Success(fmt.Sprintf("Removed user %s from team %s", userID, slug))
	return nil
}

func isLastTeamOwner(members []platformapi.TeamMembership, userID string) bool {
	owners := 0
	targetIsOwner := false
	for _, member := range members {
		if member.Role != "owner" {
			continue
		}
		owners++
		if strings.TrimSpace(member.UserID) == strings.TrimSpace(userID) {
			targetIsOwner = true
		}
	}
	return targetIsOwner && owners == 1
}

func (m *Manager) InitTeam(opts InitOptions) error {
	return core.NewWithBase(
		nil,
		`team init is direct Kubernetes administration and requires admin cluster access with kubectl; use "mcp-runtime team create <slug>" for the normal platform-backed flow`,
	)
}
