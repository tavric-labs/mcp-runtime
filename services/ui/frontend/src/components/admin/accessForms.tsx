import { useEffect, useRef, useState, type FormEvent } from "react";

import { Button } from "../../ui/Button";
import { StatusBadge } from "../../ui/Badge";
import { SelectField, TextField } from "../../ui/Field";
import { EmptyState, ErrorState, LoadingState } from "../../ui/States";
import type { GrantSummary, ServerSummary } from "../../api/types";
import { useTeamAgents, useTeamMembers, useTeams } from "../../hooks/useAdminData";
import { DelegationRecipientFields } from "./DelegationRecipientFields";
import { sideEffectSentence } from "../access/grantPermissions";

export type GrantDraft = {
  mode?: "enforce" | "monitor";
  name: string;
  namespace: string;
  server: string;
  humanID: string;
  agentID: string;
  teamID: string;
  maxTrust: string;
  allowedSideEffects: string[];
  expiresAt: string;
};

export type SessionDraft = {
  name: string;
  namespace: string;
  server: string;
  humanID: string;
  agentID: string;
  teamID: string;
  consentedTrust: string;
  expiresAt: string;
};

// The three values api/v1alpha1 accepts for a trust level and a side effect.
const TRUST_OPTIONS = [
  { value: "low", label: "Low" },
  { value: "medium", label: "Medium" },
  { value: "high", label: "High" },
];
const TRUST_HINT = "A tool requires a trust level. The grant sets the maximum and the session records consented trust; the lower one applies.";
const SIDE_EFFECT_LABELS: Record<string, string> = { read: "Read", write: "Write", destructive: "Destructive" };
export const SIDE_EFFECTS = ["read", "write", "destructive"];

type SubjectMode = "team" | "human" | "agent" | "human_agent";
type SubjectValues = { humanID: string; agentID: string; teamID: string };

function subjectModeOf(subject: SubjectValues): SubjectMode {
  if (subject.humanID && subject.agentID) return "human_agent";
  if (subject.agentID) return "agent";
  if (subject.humanID) return "human";
  if (subject.teamID) return "team";
  return "human";
}

function SubjectFields({
  testPrefix,
  subject,
  onChange,
}: {
  testPrefix: "grant" | "session";
  subject: SubjectValues;
  onChange: (subject: SubjectValues) => void;
}) {
  const [mode, setMode] = useState<SubjectMode>(() => subjectModeOf(subject));
  const teamsQuery = useTeams(true);
  const teams = teamsQuery.data ?? [];
  const [teamSlug, setTeamSlug] = useState(() => teams.find((team) => team.id === subject.teamID)?.slug ?? "");
  useEffect(() => {
    if (!teamSlug && subject.teamID) {
      const selected = teams.find((team) => team.id === subject.teamID);
      if (selected) setTeamSlug(selected.slug);
    }
  }, [subject.teamID, teamSlug, teams]);
  const [customTeam, setCustomTeam] = useState(false);
  const [customHuman, setCustomHuman] = useState(false);
  const membersQuery = useTeamMembers(true, teamSlug);
  const members = membersQuery.data ?? [];
  const agentsQuery = useTeamAgents(true, teamSlug);
  const agents = agentsQuery.data?.agents ?? [];
  const activeAgents = agents.filter((agent) => agent.status === "active");
  const needsHuman = mode === "human" || mode === "human_agent";
  const needsAgent = mode === "agent" || mode === "human_agent";

  // The API accepts a subject that names only a team. Say so before it is
  // saved, because the chosen subject type promised something narrower.
  const missing = [needsHuman && !subject.humanID.trim() ? "member" : "", needsAgent && !subject.agentID.trim() ? "agent" : ""].filter(Boolean);
  const scopeWarning = subject.teamID.trim() && missing.length
    ? `No ${missing.join(" or ")} is selected, so this ${testPrefix} would be saved for the whole team. Select the ${missing.join(" and ")}, or set Subject type to “Team only” if that is what you want.`
    : "";

  function selectMode(nextMode: SubjectMode) {
    setMode(nextMode);
    setTeamSlug("");
    setCustomTeam(false);
    setCustomHuman(false);
    onChange({ humanID: "", agentID: "", teamID: "" });
  }

  function selectTeam(slug: string) {
    const team = teams.find((candidate) => candidate.slug === slug);
    setTeamSlug(slug);
    setCustomHuman(false);
    // Changing the team always drops IDs selected under the previous team.
    onChange({ humanID: "", agentID: "", teamID: team?.id ?? "" });
  }

  return (
    <>
      <SelectField
        label="Subject type"
        value={mode}
        data-testid={`${testPrefix}-subject-mode`}
        options={[
          { value: "team", label: "Team only" },
          { value: "human", label: "Human" },
          { value: "agent", label: "Agent" },
          { value: "human_agent", label: "Human and agent" },
        ]}
        hint={needsAgent ? "Agent choices come from the selected team's active agents." : undefined}
        onChange={(event) => selectMode(event.target.value as SubjectMode)}
      />

      {mode === "team" || needsHuman || needsAgent ? (
        <>
          {customTeam ? (
            <>
              <TextField
                label="Team ID"
                hint="Enter the team ID exactly as it appears in mcp-runtime team list --output json (the id field, not the slug or name)."
                value={subject.teamID}
                data-testid={`${testPrefix}-team-custom`}
                onChange={(event) => onChange({ ...subject, teamID: event.target.value })}
              />
              <StatusBadge tone="warning" dot={false} testId={`${testPrefix}-team-not-in-directory`}>
                Not in directory
              </StatusBadge>
              <button type="button" className="link-button" onClick={() => { setCustomTeam(false); onChange({ ...subject, teamID: "", agentID: "" }); }}>
                Choose a listed team
              </button>
            </>
          ) : teamsQuery.error ? (
            <div className="field">
              <span className="field-label">Team</span>
              <ErrorState
                title="Teams could not be loaded."
                detail="You can retry or enter a custom team ID."
                onRetry={() => void teamsQuery.refetch()}
                testId={`${testPrefix}-teams-error`}
              />
              <button type="button" className="link-button" onClick={() => setCustomTeam(true)}>
                Enter a custom team ID
              </button>
            </div>
          ) : teamsQuery.isPending ? (
            <div className="field" data-testid={`${testPrefix}-teams-loading-wrap`}>
              <span className="field-label">Team</span>
              <LoadingState label="Loading teams…" variant="inline" testId={`${testPrefix}-teams-loading`} />
            </div>
          ) : teams.length === 0 ? (
            <div className="field">
              <span className="field-label">Team</span>
              <EmptyState title="No teams are available." detail="Enter a custom team ID if you already have one." testId={`${testPrefix}-teams-empty`} />
              <button type="button" className="link-button" onClick={() => setCustomTeam(true)}>
                Enter a custom team ID
              </button>
            </div>
          ) : (
            <>
              <SelectField
                label={mode === "team" ? "Team" : "Subject team"}
                value={teamSlug}
                data-testid={`${testPrefix}-team-select`}
                options={[
                  { value: "", label: "Select a team" },
                  ...teams.map((team) => ({ value: team.slug, label: `${team.name || team.slug} (${team.slug})` })),
                ]}
                onChange={(event) => selectTeam(event.target.value)}
              />
              <button type="button" className="link-button" onClick={() => { setCustomTeam(true); setTeamSlug(""); onChange({ humanID: "", agentID: "", teamID: "" }); }}>
                Enter a custom team ID
              </button>
            </>
          )}
        </>
      ) : null}

      {needsHuman ? (
        customHuman ? (
          <>
            <TextField
              label="Human ID"
              hint="Enter the user ID exactly as it appears in the team's member list, or in mcp-runtime team user list <team-slug>."
              value={subject.humanID}
              data-testid={`${testPrefix}-human-custom`}
              onChange={(event) => onChange({ ...subject, humanID: event.target.value })}
            />
            <StatusBadge tone="warning" dot={false} testId={`${testPrefix}-human-not-in-directory`}>
              Not in directory
            </StatusBadge>
            <button type="button" className="link-button" onClick={() => { setCustomHuman(false); onChange({ ...subject, humanID: "" }); }}>
              Choose a listed member
            </button>
          </>
        ) : !teamSlug ? (
          <div className="field">
            <span className="field-label">Member</span>
            <span className="field-hint" data-testid={`${testPrefix}-members-unselected`}>Select a team to load its members.</span>
            <button type="button" className="link-button" onClick={() => setCustomHuman(true)}>
              Enter a custom human ID
            </button>
          </div>
        ) : membersQuery.error ? (
          <div className="field">
            <span className="field-label">Member</span>
            <ErrorState
              title="Team members could not be loaded."
              detail="You can retry or enter a custom human ID."
              onRetry={() => void membersQuery.refetch()}
              testId={`${testPrefix}-members-error`}
            />
            <button type="button" className="link-button" onClick={() => setCustomHuman(true)}>
              Enter a custom human ID
            </button>
          </div>
        ) : membersQuery.isPending ? (
          <div className="field">
            <span className="field-label">Member</span>
            <LoadingState label="Loading team members…" variant="inline" testId={`${testPrefix}-members-loading`} />
          </div>
        ) : members.length === 0 ? (
          <div className="field">
            <span className="field-label">Member</span>
            <EmptyState title="This team has no members." detail="Enter a custom human ID if needed." testId={`${testPrefix}-members-empty`} />
            <button type="button" className="link-button" onClick={() => setCustomHuman(true)}>
              Enter a custom human ID
            </button>
          </div>
        ) : (
          <>
            <SelectField
              label="Member"
              value={subject.humanID}
              data-testid={`${testPrefix}-human-select`}
              options={[
                { value: "", label: "Select a member" },
                ...members.map((member) => ({
                  value: member.user_id,
                  label: `${member.email || member.user_id} (${member.user_id})`,
                })),
              ]}
              hint="The member’s user ID is saved."
              onChange={(event) => onChange({ ...subject, humanID: event.target.value })}
            />
            <button type="button" className="link-button" onClick={() => setCustomHuman(true)}>
              Enter a custom human ID
            </button>
          </>
        )
      ) : null}

      {needsAgent ? (
        !teamSlug ? (
          <div className="field">
            <span className="field-label">Agent</span>
            <span className="field-hint" data-testid={`${testPrefix}-agents-unselected`}>Select a listed team to load active agents.</span>
          </div>
        ) : agentsQuery.error ? (
          <div className="field">
            <span className="field-label">Agent</span>
            <ErrorState
              title="Team agents could not be loaded."
              detail="Try again before selecting an agent."
              onRetry={() => void agentsQuery.refetch()}
              testId={`${testPrefix}-agents-error`}
            />
          </div>
        ) : agentsQuery.isPending ? (
          <div className="field">
            <span className="field-label">Agent</span>
            <LoadingState label="Loading active agents…" variant="inline" testId={`${testPrefix}-agents-loading`} />
          </div>
        ) : activeAgents.length === 0 ? (
          <div className="field">
            <span className="field-label">Agent</span>
            <EmptyState title="This team has no active agents." detail="Create or reactivate an agent on the Agents page first." testId={`${testPrefix}-agents-empty`} />
          </div>
        ) : (
          <>
            <SelectField
              label="Agent"
              value={subject.agentID}
              data-testid={`${testPrefix}-agent-select`}
              options={[
                { value: "", label: "Select an active agent" },
                ...agents.map((agent) => ({
                  value: agent.id,
                  label: agent.status === "active"
                    ? `${agent.name} (${agent.id})`
                    : `${agent.name} (${agent.id}) — inactive, unavailable`,
                  disabled: agent.status !== "active",
                })),
              ]}
              hint="Only active agents in the selected team are available."
              onChange={(event) => onChange({ ...subject, agentID: event.target.value })}
            />
          </>
        )
      ) : null}

      {scopeWarning ? (
        <p className="notice notice-warning access-form-wide" role="status" data-testid={`${testPrefix}-subject-scope`}>
          <span className="notice-body">{scopeWarning}</span>
        </p>
      ) : null}
    </>
  );
}

// Kubernetes object names: RFC 1123 subdomain, which is what the API server
// rejects if we get it wrong. Validating here keeps the error next to the field.
const NAME_PATTERN = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

export function validateName(value: string, what: string): string {
  const name = value.trim();
  if (!name) {
    return `Enter a ${what} name.`;
  }
  if (name.length > 63) {
    return "Use 63 characters or fewer.";
  }
  if (!NAME_PATTERN.test(name)) {
    return "Use lowercase letters, digits, and hyphens, starting and ending with a letter or digit.";
  }
  return "";
}

export function validateSubject(draft: { humanID: string; agentID: string; teamID: string }): string {
  if (!draft.humanID.trim() && !draft.agentID.trim() && !draft.teamID.trim()) {
    return "Choose who gets this access: select a team, then a member or agent if it is for one identity.";
  }
  return "";
}

export function subjectIsCrossTeam(servers: ServerSummary[], draft: { namespace: string; server: string; teamID: string }): boolean {
  const server = servers.find((candidate) => candidate.namespace === draft.namespace && candidate.name === draft.server);
  return Boolean(server?.team_id && draft.teamID && server.team_id !== draft.teamID);
}

export function defaultCrossTeamExpiry(): string {
  const date = new Date(Date.now() + 24 * 60 * 60 * 1000);
  return new Date(date.getTime() - date.getTimezoneOffset() * 60_000).toISOString().slice(0, 16);
}

function localTimeHint(required: boolean): string {
  let zone = "";
  try { zone = Intl.DateTimeFormat().resolvedOptions().timeZone || ""; } catch { zone = ""; }
  return `Your local time${zone ? ` (${zone})` : ""}.${required ? "" : " Leave empty for no expiry."}`;
}

export function withCrossTeamExpiry<T extends { namespace: string; server: string; teamID: string; expiresAt: string }>(
  previous: T,
  next: T,
  servers: ServerSummary[]
): T {
  if (!subjectIsCrossTeam(servers, previous) && subjectIsCrossTeam(servers, next) && !next.expiresAt) {
    return { ...next, expiresAt: defaultCrossTeamExpiry() };
  }
  return next;
}

// After a failed submit, put the keyboard and screen reader on the first thing
// to fix instead of leaving focus on the submit button below the errors.
function useFocusFirstError(errors: Record<string, string>, attempt: number) {
  const formRef = useRef<HTMLFormElement>(null);
  useEffect(() => {
    if (!attempt || Object.keys(errors).length === 0) return;
    const form = formRef.current;
    if (!form) return;
    const target = form.querySelector<HTMLElement>('[aria-invalid="true"]')
      ?? (errors.subject ? form.querySelector<HTMLElement>("[data-subject-fields] select, [data-subject-fields] input") : null)
      ?? (errors.effects ? form.querySelector<HTMLElement>('[data-testid^="grant-effect-"]') : null);
    target?.focus();
    // Only a new submit attempt should move focus, not every edit that follows.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [attempt]);
  return formRef;
}

type ServerChoiceProps = {
  servers: ServerSummary[];
  value: string;
  namespace: string;
  error?: string;
  onChange: (value: string) => void;
};

// Offers the servers the signed-in admin can already read, and still accepts a
// typed name for a server outside the current catalog read.
function ServerChoice({ servers, value, namespace, error, onChange }: ServerChoiceProps) {
  const inScope = servers.filter((server) => !namespace || server.namespace === namespace);
  const known = inScope.some((server) => server.name === value);

  if (inScope.length === 0) {
    return (
      <TextField
        label="Server"
        value={value}
        required
        error={error}
        announceError
        hint="No servers are listed for this namespace. Enter the server name."
        onChange={(event) => onChange(event.target.value)}
      />
    );
  }

  return (
    <SelectField
      label="Server"
      value={known ? value : ""}
      required
      error={error}
      announceError
      hint="Servers you can see in this namespace."
      options={[
        { value: "", label: "Select a server" },
        ...inScope.map((server) => ({ value: server.name, label: server.name })),
      ]}
      onChange={(event) => onChange(event.target.value)}
    />
  );
}

type GrantFormProps = {
  draft: GrantDraft;
  servers: ServerSummary[];
  namespaces: string[];
  busy: boolean;
  submitError: string;
  onChange: (draft: GrantDraft) => void;
  onCancel: () => void;
  onSubmit: () => void;
  fixedAgent?: { id: string; teamID: string; teamSlug: string };
};

export function GrantForm({
  draft,
  servers,
  namespaces,
  busy,
  submitError,
  onChange,
  onCancel,
  onSubmit,
  fixedAgent,
}: GrantFormProps) {
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [attempt, setAttempt] = useState(0);
  const formRef = useFocusFirstError(errors, attempt);
  const [delegating, setDelegating] = useState(false);
  const crossTeam = delegating || subjectIsCrossTeam(servers, draft);
  const updateDraft = (next: GrantDraft) => {
    if (delegating && (next.namespace !== draft.namespace || next.server !== draft.server)) next = { ...next, teamID: "", humanID: "", agentID: "" };
    if (delegating && next.teamID && !next.expiresAt) next = { ...next, expiresAt: defaultCrossTeamExpiry() };
    onChange(withCrossTeamExpiry(draft, next, servers));
  };

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) {
      return;
    }
    const next: Record<string, string> = {};
    const nameError = validateName(draft.name, "grant");
    if (nameError) next.name = nameError;
    if (!draft.server.trim()) next.server = "Choose the server this grant applies to.";
    const subjectError = validateSubject(draft);
    if (subjectError) next.subject = subjectError;
    if (draft.allowedSideEffects.length === 0) next.effects = "Allow at least one side effect. Read is the narrowest.";
    if (crossTeam && !draft.expiresAt) next.expiresAt = "Cross-team access must expire.";
    if (draft.expiresAt && (!Number.isFinite(Date.parse(draft.expiresAt)) || Date.parse(draft.expiresAt) <= Date.now())) {
      next.expiresAt = "Choose a future expiry time.";
    }
    setErrors(next);
    if (Object.keys(next).length > 0) {
      setAttempt((count) => count + 1);
      return;
    }
    onSubmit();
  }

  const expiryMs = draft.expiresAt ? Date.parse(draft.expiresAt) : NaN;

  return (
    <form ref={formRef} className="form-panel" onSubmit={handleSubmit} data-testid="grant-create-form" noValidate>
      <h3 className="form-panel-title">Create an access grant</h3>
      <p className="section-note access-form-lead">A grant is the permission. Agents then connect under it, and each connection gets its own session.</p>

      <fieldset className="form-fieldset">
        <legend>Grant name and server</legend>
        <div className="form-grid">
          <TextField
            label="Grant name"
            autoFocus
            value={draft.name}
            required
            error={errors.name}
            announceError
            hint="Lowercase letters, digits and hyphens, for example docs-read-finance. It cannot be changed later."
            data-testid="grant-name"
            onChange={(event) => updateDraft({ ...draft, name: event.target.value })}
          />
          <SelectField
            label="Namespace"
            value={draft.namespace}
            hint="The grant is created in this namespace."
            options={
              namespaces.includes(draft.namespace)
                ? namespaces.map((ns) => ({ value: ns, label: ns }))
                : [{ value: draft.namespace, label: draft.namespace }, ...namespaces.map((ns) => ({ value: ns, label: ns }))]
            }
            data-testid="grant-namespace"
            onChange={(event) => updateDraft({ ...draft, namespace: event.target.value })}
          />
          <ServerChoice
            servers={servers}
            value={draft.server}
            namespace={draft.namespace}
            error={errors.server}
            onChange={(value) => updateDraft({ ...draft, server: value })}
          />
        </div>
      </fieldset>

      {crossTeam ? (
        <p className="notice notice-warning" role="status" data-testid="grant-cross-team-banner">
          <span className="notice-body">Cross-team access: this subject belongs to a different team than the server. An expiry is required; the default is 24 hours.</span>
        </p>
      ) : null}

      <fieldset className="form-fieldset">
        <legend>Who gets access</legend>
        <p className="field-hint">Pick from your teams, members and agents. Their IDs are filled in for you.</p>
        {!fixedAgent ? <label className="inline-actions"><input type="checkbox" checked={delegating} onChange={(event) => { setDelegating(event.target.checked); updateDraft({ ...draft, teamID: "", humanID: "", agentID: "" }); }} />Delegate to another team</label> : null}
        <div className="form-grid" data-subject-fields>
          {fixedAgent ? <dl className="detail-grid" data-testid="grant-fixed-agent">
            <div><dt>Team</dt><dd>{fixedAgent.teamSlug}</dd></div>
            <div><dt>Agent ID</dt><dd>{fixedAgent.id}</dd></div>
          </dl> : delegating ? <DelegationRecipientFields key={`${draft.namespace}/${draft.server}`} namespace={draft.namespace} onChange={(subject) => updateDraft({ ...draft, ...subject })} /> : <SubjectFields
            testPrefix="grant"
            subject={draft}
            onChange={(subject) => updateDraft({ ...draft, ...subject })}
          />}
        </div>
        {errors.subject ? (
          <p className="field-error" role="alert" data-testid="grant-subject-error">
            {errors.subject}
          </p>
        ) : null}
      </fieldset>

      <fieldset className="form-fieldset">
        <legend>Limits</legend>
        <div className="form-grid">
          <SelectField
            label="Policy mode"
            value={draft.mode || "enforce"}
            options={[{ value: "enforce", label: "Enforce" }, { value: "monitor", label: "Monitor" }]}
            hint="Monitor records policy denials without blocking calls. Identity, sessions and matching enforcing grants still apply."
            data-testid="grant-mode"
            onChange={(event) => updateDraft({ ...draft, mode: event.target.value as "enforce" | "monitor" })}
          />
          <SelectField
            label="Maximum trust"
            value={draft.maxTrust}
            options={TRUST_OPTIONS}
            hint={TRUST_HINT}
            data-testid="grant-trust"
            onChange={(event) => updateDraft({ ...draft, maxTrust: event.target.value })}
          />
          <TextField
            label={crossTeam ? "Expires at (required for cross-team access)" : "Expires at (optional)"}
            type="datetime-local"
            value={draft.expiresAt}
            required={crossTeam}
            error={errors.expiresAt}
            announceError
            hint={`After this time, the grant cannot authorize calls or session refreshes. ${localTimeHint(crossTeam)}`}
            data-testid="grant-expires-at"
            onChange={(event) => updateDraft({ ...draft, expiresAt: event.target.value })}
          />
          <div className="field">
            <span className="field-label" id="grant-effects-label">
              Allowed side effects
            </span>
            <div className="inline-actions" role="group" aria-labelledby="grant-effects-label">
              {SIDE_EFFECTS.map((effect) => {
                const checked = draft.allowedSideEffects.includes(effect);
                return (
                  <label className="chip" key={effect} style={{ paddingLeft: 8, cursor: "pointer" }}>
                    <input
                      type="checkbox"
                      checked={checked}
                      data-testid={`grant-effect-${effect}`}
                      onChange={() =>
                        updateDraft({
                          ...draft,
                          allowedSideEffects: checked
                            ? draft.allowedSideEffects.filter((value) => value !== effect)
                            : [...draft.allowedSideEffects, effect],
                        })
                      }
                    />
                    {SIDE_EFFECT_LABELS[effect]}
                  </label>
                );
              })}
            </div>
            {errors.effects ? (
              <span className="field-error" role="alert">
                {errors.effects}
              </span>
            ) : (
              <span className="field-hint">Read only looks up data, write changes it, destructive deletes or cannot be undone.</span>
            )}
          </div>
        </div>
      </fieldset>

      {submitError ? (
        <p className="notice notice-danger" role="alert" data-testid="grant-create-error">
          <span className="notice-body">{submitError}</span>
        </p>
      ) : null}

      <div className="access-form-summary" data-testid="grant-summary">
        <strong>What this grant will permit</strong>
        <p>
          {draft.mode === "monitor" ? "In monitor mode, nothing is blocked by this grant; it records calls that fall outside: " : "Calls to "}
          every tool on {draft.server.trim() || "the selected server"} that needs up to {draft.maxTrust} trust.{" "}
          {draft.allowedSideEffects.length ? sideEffectSentence(draft.allowedSideEffects) : "No side effect is allowed yet, so no tool call would pass."}{" "}
          {draft.expiresAt
            ? Number.isFinite(expiryMs) ? `It expires ${new Date(expiryMs).toLocaleString()}.` : "Its expiry time is not valid yet."
            : "It does not expire."}
        </p>
      </div>

      <div className="form-footer">
        <span className="form-footer-note">
          This grant allows every tool within the trust and side-effect limits. To allow only named tools, use mcp-runtime access grant init --tool &lt;name&gt; ... then access grant apply.
        </span>
        <Button variant="ghost" onClick={onCancel} disabled={busy}>
          Cancel
        </Button>
        <Button type="submit" variant="primary" busy={busy} data-testid="grant-create-submit">
          {busy ? "Creating…" : "Create grant"}
        </Button>
      </div>
    </form>
  );
}

type SessionFormProps = {
  draft: SessionDraft;
  servers: ServerSummary[];
  namespaces: string[];
  /** Grants that are active right now, to show whether the chosen server has one. */
  activeGrants?: GrantSummary[];
  /** Namespace the grants were loaded for; empty means every namespace. */
  activeGrantsNamespace?: string;
  busy: boolean;
  submitError: string;
  onChange: (draft: SessionDraft) => void;
  onCancel: () => void;
  onSubmit: () => void;
};

export function SessionForm({
  draft,
  servers,
  namespaces,
  activeGrants,
  activeGrantsNamespace = "",
  busy,
  submitError,
  onChange,
  onCancel,
  onSubmit,
}: SessionFormProps) {
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [attempt, setAttempt] = useState(0);
  const formRef = useFocusFirstError(errors, attempt);
  const serverName = draft.server.trim();
  // Only claim anything about grants when the loaded list covers the draft's namespace.
  const grantsKnown = Boolean(activeGrants && serverName && (!activeGrantsNamespace || activeGrantsNamespace === draft.namespace));
  const serverGrants = grantsKnown
    ? (activeGrants ?? []).filter((grant) => grant.namespace === draft.namespace && grant.server_ref?.name === serverName)
    : [];
  const crossTeam = subjectIsCrossTeam(servers, draft);
  const updateDraft = (next: SessionDraft) => onChange(withCrossTeamExpiry(draft, next, servers));

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) {
      return;
    }
    const next: Record<string, string> = {};
    const nameError = validateName(draft.name, "session");
    if (nameError) next.name = nameError;
    if (!draft.server.trim()) next.server = "Choose the server this session applies to.";
    const subjectError = validateSubject(draft);
    if (subjectError) next.subject = subjectError;
    if (crossTeam && !draft.expiresAt) next.expiresAt = "Cross-team access must expire.";
    if (draft.expiresAt && Number.isNaN(Date.parse(draft.expiresAt))) {
      next.expiresAt = "Enter a valid date and time.";
    } else if (draft.expiresAt && Date.parse(draft.expiresAt) <= Date.now()) {
      next.expiresAt = "Choose a future expiry time.";
    }
    setErrors(next);
    if (Object.keys(next).length > 0) {
      setAttempt((count) => count + 1);
      return;
    }
    onSubmit();
  }

  return (
    <form ref={formRef} className="form-panel" onSubmit={handleSubmit} data-testid="session-create-form" noValidate>
      <h3 className="form-panel-title">Create an agent session by hand</h3>
      <p className="section-note access-form-lead">Agents usually get a session automatically through <code>mcp-runtime adapter proxy</code>. Create one by hand only when you need to. It works only if an active grant covers the same server and identity.</p>

      <fieldset className="form-fieldset">
        <legend>Session name and server</legend>
        <div className="form-grid">
          <TextField
            label="Session name"
            autoFocus
            value={draft.name}
            required
            error={errors.name}
            announceError
            hint="Lowercase letters, digits and hyphens. It cannot be changed later."
            data-testid="session-name"
            onChange={(event) => updateDraft({ ...draft, name: event.target.value })}
          />
          <SelectField
            label="Namespace"
            value={draft.namespace}
            hint="The session is created in this namespace."
            options={
              namespaces.includes(draft.namespace)
                ? namespaces.map((ns) => ({ value: ns, label: ns }))
                : [{ value: draft.namespace, label: draft.namespace }, ...namespaces.map((ns) => ({ value: ns, label: ns }))]
            }
            data-testid="session-namespace"
            onChange={(event) => updateDraft({ ...draft, namespace: event.target.value })}
          />
          <ServerChoice
            servers={servers}
            value={draft.server}
            namespace={draft.namespace}
            error={errors.server}
            onChange={(value) => updateDraft({ ...draft, server: value })}
          />
        </div>
        {grantsKnown ? (
          <p className={`notice ${serverGrants.length ? "notice-info" : "notice-warning"} access-form-coverage`} role="status" data-testid="session-grant-coverage">
            <span className="notice-body">
              {serverGrants.length
                ? `Active ${serverGrants.length === 1 ? "grant" : "grants"} on ${serverName}: ${serverGrants.map((grant) => grant.name).join(", ")}. The session works only if one of them covers the identity you choose below.`
                : `No active grant for ${serverName} is listed in ${draft.namespace}. A session cannot authorize calls on its own: create or enable a grant for this server first.`}
            </span>
          </p>
        ) : null}
      </fieldset>

      <fieldset className="form-fieldset">
        <legend>Who the session is for</legend>
        <p className="field-hint">Use the same identity the grant names. Pick from your teams, members and agents; their IDs are filled in for you.</p>
        <div className="form-grid" data-subject-fields>
          <SubjectFields
            testPrefix="session"
            subject={draft}
            onChange={(subject) => updateDraft({ ...draft, ...subject })}
          />
        </div>
        {errors.subject ? (
          <p className="field-error" role="alert" data-testid="session-subject-error">
            {errors.subject}
          </p>
        ) : null}
      </fieldset>

      {crossTeam ? (
        <p className="notice notice-warning" role="status" data-testid="session-cross-team-banner">
          <span className="notice-body">Cross-team access: this subject belongs to a different team than the server. An expiry is required; the default is 24 hours.</span>
        </p>
      ) : null}

      <fieldset className="form-fieldset">
        <legend>Consent</legend>
        <div className="form-grid">
          <SelectField
            label="Consented trust"
            value={draft.consentedTrust}
            options={TRUST_OPTIONS}
            hint={TRUST_HINT}
            data-testid="session-trust"
            onChange={(event) => updateDraft({ ...draft, consentedTrust: event.target.value })}
          />
          <TextField
            label={crossTeam ? "Expires at (required for cross-team access)" : "Expires at (optional)"}
            type="datetime-local"
            value={draft.expiresAt}
            required={crossTeam}
            error={errors.expiresAt}
            announceError
            hint={`After this time the session stops authorizing calls. ${localTimeHint(crossTeam)}`}
            data-testid="session-expires"
            onChange={(event) => updateDraft({ ...draft, expiresAt: event.target.value })}
          />
        </div>
      </fieldset>

      {submitError ? (
        <p className="notice notice-danger" role="alert" data-testid="session-create-error">
          <span className="notice-body">{submitError}</span>
        </p>
      ) : null}

      <div className="form-footer">
        <span className="form-footer-note">You can revoke this session at any time.</span>
        <Button variant="ghost" onClick={onCancel} disabled={busy}>
          Cancel
        </Button>
        <Button type="submit" variant="primary" busy={busy} data-testid="session-create-submit">
          {busy ? "Creating…" : "Create session"}
        </Button>
      </div>
    </form>
  );
}
