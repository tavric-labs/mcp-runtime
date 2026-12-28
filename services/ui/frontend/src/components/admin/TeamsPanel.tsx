import { useEffect, useMemo, useState, type FormEvent } from "react";

import { AsyncSection } from "./AsyncSection";
import { TeamAgentsPanel } from "./TeamAgentsPanel";
import { StatusBadge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { ConfirmDialog, type ConfirmRequest } from "../../ui/ConfirmDialog";
import { CopyButton } from "../../ui/CopyButton";
import { DataTable, buildColumns } from "../../ui/DataTable";
import { SelectField, TextField } from "../../ui/Field";
import { Icon } from "../../ui/Icon";
import { PageHeader } from "../../ui/PageHeader";
import { MetricGrid } from "../../ui/MetricCard";
import { formatTimestamp, readableError } from "../../lib/format";
import { EmptyState, ErrorState, LoadingState } from "../../ui/States";
import { adminErrorMessage, useAdminReload, useTeamMembers, useTeams } from "../../hooks/useAdminData";
import { createTeam, createTeamUser, deleteTeam, removeTeamMember, setTeamMemberRole } from "../../api/admin";
import { APIRequestError } from "../../api/client";
import type { TeamMembership, TeamRecord } from "../../api/types";

type TeamsPanelProps = { onSignIn: () => void; managedTeams?: TeamRecord[]; initialTeam?: string };

const SLUG_PATTERN = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

export function TeamsPanel({ onSignIn, managedTeams, initialTeam }: TeamsPanelProps) {
  const reload = useAdminReload();
  const teamsQuery = useTeams(true);
  const teams = useMemo(() => managedTeams ?? teamsQuery.data ?? [], [managedTeams, teamsQuery.data]);

  const [selectedSlug, setSelectedSlug] = useState(initialTeam ?? "");
  useEffect(() => { if (initialTeam) setSelectedSlug(initialTeam); }, [initialTeam]);
  const [busyKey, setBusyKey] = useState("");
  const [error, setError] = useState("");
  const [userConflict, setUserConflict] = useState(false);
  const [notice, setNotice] = useState("");
  const [confirm, setConfirm] = useState<ConfirmRequest | null>(null);
  const [teamForm, setTeamForm] = useState<{ slug: string; name: string } | null>(null);
  const [userForm, setUserForm] = useState<{ email: string; password: string; role: string; existing?: boolean; userID?: string } | null>(null);
  const [formErrors, setFormErrors] = useState<Record<string, string>>({});
  const [showPassword, setShowPassword] = useState(false);
  useEffect(() => {
    setUserForm(null);
    setShowPassword(false);
    setConfirm(null);
    setFormErrors({});
    setError("");
    setUserConflict(false);
  }, [selectedSlug]);

  // Keep a valid selection without ever pointing at a team that has gone away.
  useEffect(() => {
    if (teams.length === 0) {
      if (selectedSlug) setSelectedSlug("");
      return;
    }
    if (!selectedSlug || !teams.some((team) => team.slug === selectedSlug)) {
      setSelectedSlug(teams[0].slug);
    }
  }, [teams, selectedSlug]);

  const membersQuery = useTeamMembers(true, selectedSlug);
  const selectedTeam = teams.find((team) => team.slug === selectedSlug);
  const members = membersQuery.data ?? [];

  async function runAction(key: string, successMessage: string, action: () => Promise<void>) {
    setBusyKey(key);
    setError("");
    setNotice("");
    setUserConflict(false);
    try {
      await action();
      setNotice(successMessage);
      reload();
    } catch (cause) {
      setError(readableError(cause, "The change could not be applied. Try again."));
      setUserConflict(key === "create-user" && !userForm?.existing && cause instanceof APIRequestError && cause.status === 409);
    } finally {
      setBusyKey("");
      setConfirm(null);
    }
  }

  function clearFormError(field: string) {
    setFormErrors((current) => {
      if (!(field in current)) return current;
      const { [field]: _removed, ...rest } = current;
      return rest;
    });
  }

  function submitTeam(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!teamForm || busyKey) {
      return;
    }
    const next: Record<string, string> = {};
    if (!teamForm.slug.trim()) {
      next.slug = "Enter a team slug, for example acme.";
    } else if (!SLUG_PATTERN.test(teamForm.slug.trim())) {
      next.slug = "Use lowercase letters, digits, and hyphens, starting and ending with a letter or digit.";
    }
    if (!teamForm.name.trim()) {
      next.name = "Enter a display name.";
    }
    setFormErrors(next);
    if (Object.keys(next).length > 0) {
      return;
    }
    const slug = teamForm.slug.trim();
    void runAction("create-team", `Team "${teamForm.name.trim()}" created. Next: add members below.`, async () => {
      await createTeam(slug, teamForm.name.trim());
      setTeamForm(null);
      setSelectedSlug(slug);
    });
  }

  // The API soft-deletes the team record only, so the dialog says what stays.
  function confirmDeleteTeam(team: TeamRecord) {
    const label = team.name || team.slug;
    const namespace = team.namespace ? `Kubernetes namespace ${team.namespace}` : "team's Kubernetes namespace";
    setConfirm({
      title: `Delete team ${label}?`,
      body: `${label} (${team.slug}) leaves the platform and its members lose access to the team. The ${namespace} is not removed: the MCP servers, grants and sessions in it stay, and the team's agents are not deactivated. Delete the servers and deactivate the agents first if they should stop. This cannot be undone from the console or the CLI.`,
      confirmLabel: "Delete team",
      destructive: true,
      onConfirm: () =>
        runAction(`delete-team:${team.slug}`, `Team "${label}" deleted. ${team.namespace ? `Its Kubernetes namespace ${team.namespace}` : "Its Kubernetes namespace"} and the servers in it were not removed.`, async () => {
          await deleteTeam(team.slug);
          setSelectedSlug("");
        }),
    });
  }

  function submitUser(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!userForm || busyKey || !selectedSlug) {
      return;
    }
    const next: Record<string, string> = {};
    if (userForm.existing && !userForm.userID?.trim()) {
      next.userID = "Enter the existing user ID.";
    }
    if (!userForm.existing && !userForm.email.trim()) {
      next.email = "Enter an email address.";
    }
    if (!userForm.existing && userForm.password.length < 8) {
      next.password = "Use at least 8 characters.";
    }
    setFormErrors(next);
    if (Object.keys(next).length > 0) {
      return;
    }
    const existingID = userForm.userID?.trim() || "";
    const alreadyMember = !!userForm.existing && members.some((member) => member.user_id === existingID);
    const successMessage = userForm.existing
      ? alreadyMember
        ? `Role set to ${userForm.role} for ${existingID}, who was already a member.`
        : "Existing user added to the team."
      : `Account created for ${userForm.email.trim()} and added to ${selectedTeam?.name || selectedSlug} as ${userForm.role}. Send them the temporary password privately; they sign in with this email address.`;
    void runAction("create-user", successMessage, async () => {
      if (userForm.existing) {
        await setTeamMemberRole(selectedSlug, userForm.userID?.trim() || "", userForm.role);
      } else {
        await createTeamUser(selectedSlug, userForm.email.trim(), userForm.password, userForm.role);
      }
      setUserForm(null);
      setShowPassword(false);
    });
  }

  const teamColumns = useMemo(
    () =>
      buildColumns<TeamRecord>([
        {
          id: "name",
          header: "Team",
          rowHeader: true,
          sortValue: (team) => team.name || team.slug,
          cell: (team) => (
            <>
              <button
                type="button"
                className="link-button"
                aria-pressed={team.slug === selectedSlug}
                data-testid="team-select"
                disabled={busyKey !== ""}
                onClick={() => setSelectedSlug(team.slug)}
              >
                {team.name || team.slug}
              </button>
              <span className="cell-detail">{team.slug}</span>
            </>
          ),
        },
        {
          id: "namespace",
          header: "Namespace",
          sortValue: (team) => team.namespace || "",
          cell: (team) => team.namespace || "—",
        },
        {
          id: "id",
          header: "Team ID",
          cell: (team) => (
            <span className="copy-row">
              <span className="copy-value" title={team.id}>
                {team.id}
              </span>
              <CopyButton value={team.id} label={`Copy the team ID for ${team.name || team.slug}`} />
            </span>
          ),
        },
        {
          id: "actions",
          header: "Actions",
          cell: (team) => (
            <Button
              variant={team.slug === selectedSlug ? "primary" : "ghost"}
              size="sm"
              disabled={busyKey !== ""}
              onClick={() => setSelectedSlug(team.slug)}
            >
              {team.slug === selectedSlug ? "Selected" : "View team"}
            </Button>
          ),
        },
      ]),
    [selectedSlug, busyKey]
  );

  const memberColumns = useMemo(
    () =>
      buildColumns<TeamMembership>([
        {
          id: "email",
          header: "Member",
          rowHeader: true,
          sortValue: (member) => member.email || member.user_id,
          cell: (member) => member.email || member.user_id,
        },
        {
          id: "role",
          header: "Role",
          sortValue: (member) => member.role,
          cell: (member) => (
            <StatusBadge tone={member.role === "owner" ? "info" : "neutral"}>{member.role === "owner" ? "Owner" : member.role === "member" ? "Member" : member.role}</StatusBadge>
          ),
        },
        {
          id: "id",
          header: "User ID",
          cell: (member) => (
            <span className="copy-row">
              <span className="copy-value" title={member.user_id}>
                {member.user_id}
              </span>
              <CopyButton value={member.user_id} label={`Copy the user ID for ${member.email || member.user_id}`} />
            </span>
          ),
        },
        {
          id: "joined",
          header: "Joined",
          cell: (member) => member.created_at ? formatTimestamp(member.created_at) : "Not recorded",
        },
        {
          id: "actions",
          header: "Actions",
          cell: (member) => {
            const who = member.email || member.user_id;
            const nextRole = member.role === "owner" ? "member" : "owner";
            const onlyOwner = member.role === "owner" && members.filter((item) => item.role === "owner").length === 1;
            return (
              <div className="cell-actions">
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={busyKey !== ""}
                  data-testid="member-role"
                  onClick={() =>
                    setConfirm({
                      title: `Change ${who} to ${nextRole}?`,
                      body:
                        nextRole === "owner"
                          ? `${who} will be able to add, remove and promote members of this team, and manage its agents.`
                          : `${onlyOwner ? "This is the team's only owner. After this change no one on the team can manage its members or agents until a platform administrator assigns a new owner. " : ""}${who} stays on the team but can no longer add, remove or promote members, or manage its agents.`,
                      confirmLabel: onlyOwner ? "Demote only owner" : `Set ${nextRole}`,
                      destructive: onlyOwner,
                      onConfirm: () =>
                        runAction(`role:${member.user_id}`, `${who} is now ${nextRole}.`, () =>
                          setTeamMemberRole(selectedSlug, member.user_id, nextRole)
                        ),
                    })
                  }
                >
                  {member.role === "owner" ? "Make member" : "Make owner"}
                </Button>
                <Button
                  variant="danger-outline"
                  size="sm"
                  disabled={busyKey !== ""}
                  data-testid="member-remove"
                  onClick={() =>
                    setConfirm({
                      title: `Remove ${who} from ${selectedTeam?.name || selectedSlug}?`,
                      body: `${onlyOwner ? "This is the team's only owner. Removing them leaves the team with no one who can manage its members. " : ""}${who} loses access to the team${selectedTeam?.namespace ? ` namespace ${selectedTeam.namespace}` : ""}. The account itself is not deleted. Its API keys and sessions stay active. A platform administrator can run mcp-runtime user deactivate ${member.user_id} --yes to close the account.`,
                      confirmLabel: onlyOwner ? "Remove only owner" : "Remove member",
                      destructive: true,
                      onConfirm: () =>
                        runAction(`remove:${member.user_id}`, `${who} removed from the team.`, () =>
                          removeTeamMember(selectedSlug, member.user_id)
                        ),
                    })
                  }
                >
                  Remove
                </Button>
              </div>
            );
          },
        },
      ]),
    [busyKey, selectedSlug, selectedTeam, members]
  );

  return (
    <>
      <PageHeader
        title="Teams"
        breadcrumb={[{ label: managedTeams ? "My workspace" : "Administration" }, { label: "Teams" }]}
        description="Teams, their members and agents. Each team's servers live in its namespace."
        actions={
          <>
            <Button variant="secondary" icon="refresh" onClick={reload} busy={teamsQuery.isFetching || membersQuery.isFetching} data-testid="teams-refresh">
              Refresh
            </Button>
            {!managedTeams ? <Button
              variant="primary"
              icon="plus"
              data-testid="team-create-toggle"
              onClick={() => {
                setFormErrors({});
                setTeamForm((current) => (current ? null : { slug: "", name: "" }));
              }}
            >
              New team
            </Button> : null}
          </>
        }
      />

      {notice ? (
        <p className="notice notice-success" role="status" data-testid="teams-action-notice">
          <Icon name="check" />
          <span className="notice-body">{notice}</span>
        </p>
      ) : null}
      {error && !userForm ? (
        <p className="notice notice-danger" role="alert" data-testid="teams-action-error">
          <Icon name="alert" />
          <span className="notice-body">{error}</span>
        </p>
      ) : null}

      {teamForm ? (
        <form className="form-panel" onSubmit={submitTeam} data-testid="team-create-form" noValidate>
          <h3 className="form-panel-title">Create a team</h3>
          <div className="form-grid">
            <TextField
              label="Slug"
              value={teamForm.slug}
              required
              autoFocus
              error={formErrors.slug}
              announceError
              hint="Short team ID, for example acme. Lowercase letters, digits and hyphens. Used for the team namespace and in CLI commands."
              data-testid="team-slug"
              onChange={(event) => { clearFormError("slug"); setTeamForm({ ...teamForm, slug: event.target.value }); }}
            />
            <TextField
              label="Display name"
              value={teamForm.name}
              required
              error={formErrors.name}
              announceError
              data-testid="team-name"
              onChange={(event) => { clearFormError("name"); setTeamForm({ ...teamForm, name: event.target.value }); }}
            />
          </div>
          <p className="section-note">
            Same from the CLI: <code className="wrap-anywhere">mcp-runtime team create {SLUG_PATTERN.test(teamForm.slug.trim()) ? teamForm.slug.trim() : "<slug>"} --name &lt;name&gt;</code>
          </p>
          <div className="form-footer">
            <Button variant="ghost" onClick={() => setTeamForm(null)} disabled={busyKey !== ""}>
              Cancel
            </Button>
            <Button type="submit" variant="primary" busy={busyKey === "create-team"} data-testid="team-create-submit">
              {busyKey === "create-team" ? "Creating…" : "Create team"}
            </Button>
          </div>
        </form>
      ) : null}

      <section className="section">
        <div className="section-head">
          <h2 className="section-title" id="teams-title">
            Team directory
          </h2>
          <p className="section-note">Select a team to see its members and agents.</p>
        </div>
        <AsyncSection
          query={teamsQuery}
          loadingLabel="Loading teams…"
          errorTitle="Teams could not be loaded."
          onRetry={reload}
          onSignIn={onSignIn}
          testId="teams"
        >
          <DataTable
            columns={teamColumns}
            rows={teams}
            rowKey={(team) => team.id || team.slug}
            caption="Teams with short ID (slug), namespace and the team ID used in access grants."
            regionLabel="Team directory"
            testId="teams-table"
            selectedKey={selectedTeam ? selectedTeam.id || selectedTeam.slug : undefined}
            emptyMessage={managedTeams ? "No teams yet. Ask a platform administrator." : "No teams yet. Choose New team to create one."}
          />
        </AsyncSection>
      </section>

      {selectedTeam ? <section className="section" aria-label="Selected team overview" data-testid="team-overview">
        <h2 className="section-title">{selectedTeam.name || selectedTeam.slug}</h2>
        <dl className="detail-grid">
          <div><dt>Team ID</dt><dd><span className="copy-row"><span className="copy-value" translate="no" title={selectedTeam.id}>{selectedTeam.id}</span><CopyButton value={selectedTeam.id} label="Copy selected team ID" /></span><span className="team-id-purpose">Used in access grants, together with an agent ID.</span></dd></div>
          <div><dt>Slug</dt><dd><span className="copy-row"><span className="copy-value" translate="no" title={selectedTeam.slug}>{selectedTeam.slug}</span><CopyButton value={selectedTeam.slug} label="Copy selected team slug" /></span><span className="team-id-purpose">Used in CLI commands and console links.</span></dd></div>
          <div><dt>Namespace</dt><dd>{selectedTeam.namespace || "Not recorded"}<span className="team-id-purpose">Where this team’s servers run.</span></dd></div>
          <div><dt>Created</dt><dd>{selectedTeam.created_at ? formatTimestamp(selectedTeam.created_at) : "Not recorded"}</dd></div>
        </dl>
        <MetricGrid label="Selected team membership" metrics={[
          { label: "Members", value: membersQuery.isSuccess ? members.length : undefined, hint: "Includes owners" },
          { label: "Owners", value: membersQuery.isSuccess ? members.filter(member => member.role === "owner").length : undefined },
        ]} />
        {!managedTeams ? (
          <>
            <div className="cell-actions" style={{ marginTop: "var(--space-4)" }}>
              <Button
                variant="danger-outline"
                size="sm"
                disabled={busyKey !== ""}
                aria-label={`Delete team ${selectedTeam.name || selectedTeam.slug}`}
                data-testid="team-delete"
                onClick={() => confirmDeleteTeam(selectedTeam)}
              >
                Delete team
              </Button>
            </div>
            <p className="section-note">
              Same from the CLI: <code className="wrap-anywhere">mcp-runtime team delete {selectedTeam.slug} --yes</code>
            </p>
          </>
        ) : null}
      </section> : null}

      <section className="section">
        <div className="section-head">
          <h2 className="section-title" id="team-members-title">
            {selectedTeam ? `Members of ${selectedTeam.name || selectedTeam.slug}` : "Members"}
          </h2>
          {selectedTeam ? (
            <p className="section-note">Namespace {selectedTeam.namespace || "—"} · <a className="link-button" href={`#/agents?team=${encodeURIComponent(selectedTeam.slug)}`}>View agents</a></p>
          ) : null}
        </div>

        {selectedTeam ? (
          <div className="team-add">
            {teams.length > 1 ? (
              <SelectField
                label="Team"
                value={selectedSlug}
                disabled={busyKey !== ""}
                data-testid="team-select-input"
                options={teams.map((team) => ({ value: team.slug, label: team.name || team.slug }))}
                onChange={(event) => setSelectedSlug(event.target.value)}
              />
            ) : null}
            <div className="team-add-choice" role="group" aria-labelledby="team-add-title">
            <h3 className="team-add-title" id="team-add-title">Add someone to {selectedTeam.name || selectedTeam.slug}</h3>
            <div className="team-add-options">
            <div className="team-add-option">
            <Button
              variant="secondary"
              icon="plus"
              data-testid="team-user-toggle"
              aria-describedby="team-add-new-note"
              aria-pressed={!!userForm && !userForm.existing}
              disabled={busyKey !== ""}
              onClick={() => {
                if (userForm && !userForm.existing) return;
                setFormErrors({});
                setError("");
                setUserConflict(false);
                setUserForm({ email: "", password: "", role: userForm?.role ?? "member" });
              }}
            >
              Create account in this team
            </Button>
            <p className="team-add-note" id="team-add-new-note">For someone who does not have a platform account yet. You set their email and a temporary password; the account and the membership are created together.</p>
            </div>
            <div className="team-add-option">
            <Button
              variant="secondary"
              icon="users"
              data-testid="team-existing-user-toggle"
              aria-describedby="team-add-existing-note"
              aria-pressed={!!userForm?.existing}
              disabled={busyKey !== ""}
              onClick={() => {
                if (userForm?.existing) return;
                setFormErrors({});
                setError("");
                setUserConflict(false);
                setUserForm({ email: "", password: "", role: userForm?.role ?? "member", existing: true, userID: "" });
              }}
            >
              Add existing user
            </Button>
            <p className="team-add-note" id="team-add-existing-note">For someone who already signs in to this platform. You add them by user ID. Their password does not change and they keep their other teams.</p>
            </div>
            </div>
            </div>
          </div>
        ) : null}

        {userForm && selectedTeam ? (
          <form className="form-panel" onSubmit={submitUser} data-testid="team-user-form" noValidate>
            <h3 className="form-panel-title">{userForm.existing ? "Add an existing user to" : "Create an account in"} {selectedTeam.name || selectedTeam.slug}</h3>
            <p className="section-note" style={{ marginBottom: "var(--space-4)" }}>
              {userForm.existing ? (managedTeams ? "Copy the user ID from the member list of a team you own, or ask a platform administrator for it. Their password does not change. Adding someone who is already on the team updates their role." : "Copy the user ID from Administration > Operations > Users or from a team's member list. Their password does not change. Adding someone who is already on the team updates their role.") : "This creates a new platform account with the temporary password you set. For an account that already exists, choose Add existing user."}
            </p>
            <p className="section-note" style={{ marginBottom: "var(--space-4)" }}>
              Same from the CLI:{" "}
              <code className="wrap-anywhere">
                {userForm.existing
                  ? `mcp-runtime team user add ${selectedTeam.slug} <user-id> --role ${userForm.role}`
                  : `mcp-runtime team user create ${selectedTeam.slug} --email <email> --role ${userForm.role}`}
              </code>
            </p>
            {error ? (
              <p role="alert" className="notice notice-danger" data-testid="team-user-error">{error}</p>
            ) : null}
            {userConflict && !userForm.existing ? (
              <Button
                variant="secondary"
                data-testid="team-user-conflict-existing"
                onClick={() => {
                  setError("");
                  setUserConflict(false);
                  setFormErrors({});
                  setUserForm({ email: "", password: "", role: userForm.role, existing: true, userID: "" });
                }}
              >
                Add existing user
              </Button>
            ) : null}
            <div className="form-grid">
              {userForm.existing ? (
                <TextField
                  label="User ID"
                  value={userForm.userID || ""}
                  required
                  autoFocus
                  error={formErrors.userID}
                  announceError
                  hint="The user ID from a member list or Administration > Operations > Users, not an email address."
                  data-testid="team-existing-user-id"
                  onChange={(event) => { clearFormError("userID"); setUserForm({ ...userForm, userID: event.target.value }); }}
                />
              ) : (
                <>
                  <TextField
                    label="Email"
                    type="email"
                    value={userForm.email}
                    required
                    autoFocus
                    error={formErrors.email}
                    announceError
                    autoComplete="off"
                    data-testid="team-user-email"
                    onChange={(event) => { clearFormError("email"); setUserForm({ ...userForm, email: event.target.value }); }}
                  />
                  <div className="team-password">
                  <TextField
                    label="Temporary password"
                    type={showPassword ? "text" : "password"}
                    value={userForm.password}
                    required
                    minLength={8}
                    error={formErrors.password}
                    announceError
                    autoComplete="new-password"
                    hint="Use at least 8 characters. Share it with the member through a private channel. It is not shown again after you save."
                    data-testid="team-user-password"
                    onChange={(event) => { clearFormError("password"); setUserForm({ ...userForm, password: event.target.value }); }}
                  />
                  <label className="team-password-toggle">
                    <input type="checkbox" checked={showPassword} onChange={(event) => setShowPassword(event.target.checked)} />
                    Show password
                  </label>
                  </div>
                </>
              )}
              <SelectField
                label="Role"
                value={userForm.role}
                options={[
                  { value: "member", label: "Member" },
                  { value: "owner", label: "Owner" },
                ]}
                hint="Owners add, remove and promote members. They also manage the team’s agents; members cannot."
                data-testid="team-user-role"
                onChange={(event) => setUserForm({ ...userForm, role: event.target.value })}
              />
            </div>
            <div className="form-footer">
              <Button variant="ghost" onClick={() => { setUserForm(null); setShowPassword(false); }} disabled={busyKey !== ""}>
                Cancel
              </Button>
              <Button type="submit" variant="primary" busy={busyKey === "create-user"} data-testid="team-user-submit">
                {busyKey === "create-user" ? "Saving…" : userForm.existing ? "Add member" : "Create account"}
              </Button>
            </div>
          </form>
        ) : null}

        {!selectedTeam ? (
          <EmptyState icon="users" title="Select a team to see its members." testId="team-members-none" />
        ) : membersQuery.isPending ? (
          <LoadingState label={`Loading members of ${selectedTeam.name || selectedTeam.slug}…`} testId="team-members-loading" />
        ) : membersQuery.error ? (
          <ErrorState
            title="Team members could not be loaded."
            detail={adminErrorMessage(membersQuery.error)}
            onRetry={() => void membersQuery.refetch()}
            testId="team-members-error"
          />
        ) : (
          <DataTable
            columns={memberColumns}
            rows={members}
            rowKey={(member) => member.user_id}
            caption="Members of the selected team, with role and user identifier."
            regionLabel="Team members"
            testId="team-members-table"
            emptyMessage="No members yet. Use Create account in this team or Add existing user above."
          />
        )}
        {selectedTeam ? (
          <p className="section-note">
            Same from the CLI: <code className="wrap-anywhere">mcp-runtime team user list {selectedTeam.slug}</code>
          </p>
        ) : null}
      </section>

      {selectedTeam ? <TeamAgentsPanel key={selectedTeam.id} team={selectedTeam} members={membersQuery.isSuccess ? members : undefined} /> : null}

      {confirm ? (
        <ConfirmDialog
          {...confirm}
          busy={busyKey !== ""}
          onCancel={() => setConfirm(null)}
          testId="teams-confirm"
          confirmTestId="teams-confirm-yes"
          cancelTestId="teams-confirm-cancel"
        />
      ) : null}
    </>
  );
}
