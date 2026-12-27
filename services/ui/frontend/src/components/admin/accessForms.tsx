import { useEffect, useRef, useState, type FormEvent } from "react";

import { Button } from "../../ui/Button";
import { StatusBadge } from "../../ui/Badge";
import { SelectField, TextField } from "../../ui/Field";
import { EmptyState, ErrorState, LoadingState } from "../../ui/States";
import { subjectLabel } from "../../api/types";
import type { GrantSummary, ServerSummary } from "../../api/types";
import { expiryState } from "../../lib/format";
import { useActiveAgents, useGrants, useTeamMembers, useTeams } from "../../hooks/useAdminData";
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

type SubjectValues = { humanID: string; agentID: string; teamID: string };
const NO_SUBJECT: SubjectValues = { humanID: "", agentID: "", teamID: "" };

// A grant normally names an agent. The two advanced modes are the subjects
// that leave the agent out: one member through any client, or a whole team.
export type GrantAdvancedMode = "" | "human" | "team";

const ADVANCED_MODES: Array<{ value: Exclude<GrantAdvancedMode, "">; label: string; hint: string }> = [
  {
    value: "human",
    label: "One member, any agent (direct OAuth clients)",
    hint: "Covers this member through any agent or direct OAuth client. It is not tied to any agent.",
  },
  {
    value: "team",
    label: "Whole team",
    hint: "Covers every member and every agent of the team.",
  },
];

// An existing subject opens the form in the mode that saves it back unchanged.
export function grantAdvancedModeOf(subject: SubjectValues): GrantAdvancedMode {
  if (subject.agentID) return "";
  if (subject.humanID) return "human";
  if (subject.teamID) return "team";
  return "";
}

function MemberPicker({
  testPrefix,
  teamSlug,
  value,
  label = "Member",
  hint = "The member’s user ID is saved.",
  unselectedHint = "Select a team to load its members.",
  onChange,
}: {
  testPrefix: "grant" | "session";
  teamSlug: string;
  value: string;
  label?: string;
  hint?: string;
  unselectedHint?: string;
  onChange: (humanID: string) => void;
}) {
  // A saved member ID with no listed team to look it up in is shown as typed.
  const [customHuman, setCustomHuman] = useState(() => Boolean(value && !teamSlug));
  const membersQuery = useTeamMembers(true, teamSlug);
  const members = membersQuery.data ?? [];
  const customButton = (
    <button type="button" className="link-button" onClick={() => setCustomHuman(true)}>
      Enter a custom human ID
    </button>
  );

  if (customHuman) {
    return (
      <>
        <TextField
          label="Human ID"
          hint="Enter the user ID exactly as it appears in the team's member list, or in mcp-runtime team user list <team-slug>."
          value={value}
          data-testid={`${testPrefix}-human-custom`}
          onChange={(event) => onChange(event.target.value)}
        />
        <StatusBadge tone="warning" dot={false} testId={`${testPrefix}-human-not-in-directory`}>
          Not in directory
        </StatusBadge>
        <button type="button" className="link-button" onClick={() => { setCustomHuman(false); onChange(""); }}>
          Choose a listed member
        </button>
      </>
    );
  }
  if (!teamSlug) {
    return (
      <div className="field">
        <span className="field-label">{label}</span>
        <span className="field-hint" data-testid={`${testPrefix}-members-unselected`}>{unselectedHint}</span>
        {customButton}
      </div>
    );
  }
  if (membersQuery.error) {
    return (
      <div className="field">
        <span className="field-label">{label}</span>
        <ErrorState
          title="Team members could not be loaded."
          detail="You can retry or enter a custom human ID."
          onRetry={() => void membersQuery.refetch()}
          testId={`${testPrefix}-members-error`}
        />
        {customButton}
      </div>
    );
  }
  if (membersQuery.isPending) {
    return (
      <div className="field">
        <span className="field-label">{label}</span>
        <LoadingState label="Loading team members…" variant="inline" testId={`${testPrefix}-members-loading`} />
      </div>
    );
  }
  if (members.length === 0 && !value) {
    return (
      <div className="field">
        <span className="field-label">{label}</span>
        <EmptyState title="This team has no members." detail="Enter a custom human ID if needed." testId={`${testPrefix}-members-empty`} />
        {customButton}
      </div>
    );
  }
  return (
    <>
      <SelectField
        label={label}
        value={value}
        data-testid={`${testPrefix}-human-select`}
        options={[
          { value: "", label: "Select a member" },
          // A saved ID that the directory no longer lists stays selectable so
          // the subject is not silently rewritten.
          ...(value && !members.some((member) => member.user_id === value) ? [{ value, label: `${value} (not in directory)` }] : []),
          ...members.map((member) => ({
            value: member.user_id,
            label: `${member.email || member.user_id} (${member.user_id})`,
          })),
        ]}
        hint={hint}
        onChange={(event) => onChange(event.target.value)}
      />
      {customButton}
    </>
  );
}

// Default path: pick the agent, and the team follows from it. The agent and
// its team always come from the same directory record, so a grant cannot name
// an agent together with another team.
function AgentSubjectFields({
  subject,
  limitMember,
  onLimitMemberChange,
  onChange,
}: {
  subject: SubjectValues;
  limitMember: boolean;
  onLimitMemberChange: (limit: boolean) => void;
  onChange: (subject: SubjectValues) => void;
}) {
  const teamsQuery = useTeams(true);
  const teams = teamsQuery.data ?? [];
  const agentsQuery = useActiveAgents(true, teams.map((team) => team.slug));
  const agents = agentsQuery.data ?? [];
  const selected = agents.find((agent) => agent.id === subject.agentID);
  const memberTeamSlug = selected?.team_slug ?? teams.find((team) => team.id === subject.teamID)?.slug ?? "";

  function selectAgent(id: string) {
    const agent = agents.find((candidate) => candidate.id === id);
    // A member chosen under one team never carries over to another team's agent.
    const humanID = agent && agent.team_id === subject.teamID ? subject.humanID : "";
    onChange(agent ? { humanID, agentID: agent.id, teamID: agent.team_id } : NO_SUBJECT);
  }

  return (
    <>
      {teamsQuery.error ? (
        <div className="field">
          <span className="field-label">Agent</span>
          <ErrorState
            title="Teams could not be loaded."
            detail="Agents are listed by team. Try again before selecting an agent."
            onRetry={() => void teamsQuery.refetch()}
            testId="grant-teams-error"
          />
        </div>
      ) : teamsQuery.isPending ? (
        <div className="field" data-testid="grant-teams-loading-wrap">
          <span className="field-label">Agent</span>
          <LoadingState label="Loading teams…" variant="inline" testId="grant-teams-loading" />
        </div>
      ) : teams.length === 0 ? (
        <div className="field">
          <span className="field-label">Agent</span>
          <EmptyState title="No teams are available." detail="Agents belong to a team. Use the advanced options if you already have a team ID." testId="grant-teams-empty" />
        </div>
      ) : agentsQuery.error ? (
        <div className="field">
          <span className="field-label">Agent</span>
          <ErrorState
            title="Team agents could not be loaded."
            detail="Try again before selecting an agent."
            onRetry={() => void agentsQuery.refetch()}
            testId="grant-agents-error"
          />
        </div>
      ) : agentsQuery.isPending ? (
        <div className="field">
          <span className="field-label">Agent</span>
          <LoadingState label="Loading active agents…" variant="inline" testId="grant-agents-loading" />
        </div>
      ) : agents.length === 0 && !subject.agentID ? (
        <div className="field">
          <span className="field-label">Agent</span>
          <EmptyState title="No active agents are available." detail="Create or reactivate an agent on the Agents page first." testId="grant-agents-empty" />
        </div>
      ) : (
        <SelectField
          label="Agent"
          value={subject.agentID}
          data-testid="grant-agent-select"
          options={[
            { value: "", label: "Select an active agent" },
            ...(subject.agentID && !selected ? [{ value: subject.agentID, label: `${subject.agentID} (not an active agent)` }] : []),
            ...agents.map((agent) => ({ value: agent.id, label: `${agent.name} (${agent.id}) — team ${agent.team_slug}` })),
          ]}
          hint="The grant is bound to this agent. Its team is set from the agent; any member of that team can run it."
          onChange={(event) => selectAgent(event.target.value)}
        />
      )}

      <div className="field">
        <label className="inline-actions">
          <input
            type="checkbox"
            checked={limitMember}
            disabled={!subject.agentID}
            aria-describedby="grant-limit-member-hint"
            data-testid="grant-limit-member"
            onChange={(event) => {
              onLimitMemberChange(event.target.checked);
              if (!event.target.checked && subject.humanID) onChange({ ...subject, humanID: "" });
            }}
          />
          Limit to one member
        </label>
        <span className="field-hint" id="grant-limit-member-hint">
          Optional. When checked, only the chosen member can use this agent under the grant.
        </span>
      </div>

      {limitMember && subject.agentID ? (
        <MemberPicker
          key={memberTeamSlug}
          testPrefix="grant"
          teamSlug={memberTeamSlug}
          value={subject.humanID}
          unselectedHint="This agent's team is not in your directory, so its members cannot be listed."
          onChange={(humanID) => onChange({ ...subject, humanID })}
        />
      ) : null}
    </>
  );
}

// Advanced path: a grant with no agent, for one member or for a whole team.
function TeamSubjectFields({
  mode,
  subject,
  onModeChange,
  onChange,
}: {
  mode: Exclude<GrantAdvancedMode, "">;
  subject: SubjectValues;
  onModeChange: (mode: Exclude<GrantAdvancedMode, "">) => void;
  onChange: (subject: SubjectValues) => void;
}) {
  const testPrefix = "grant";
  const teamsQuery = useTeams(true);
  const teams = teamsQuery.data ?? [];
  const [teamSlug, setTeamSlug] = useState(() => teams.find((team) => team.id === subject.teamID)?.slug ?? "");
  const [customTeam, setCustomTeam] = useState(false);
  const teamsLoaded = teamsQuery.isSuccess;
  useEffect(() => {
    if (teamSlug || customTeam || !subject.teamID || !teamsLoaded) return;
    const selected = teams.find((team) => team.id === subject.teamID);
    // A saved team ID the directory does not list is shown as a custom ID
    // instead of an empty picker.
    if (selected) setTeamSlug(selected.slug);
    else setCustomTeam(true);
  }, [subject.teamID, teamSlug, customTeam, teams, teamsLoaded]);

  function selectTeam(slug: string) {
    const team = teams.find((candidate) => candidate.slug === slug);
    setTeamSlug(slug);
    // Changing the team always drops IDs selected under the previous team.
    onChange({ humanID: "", agentID: "", teamID: team?.id ?? "" });
  }

  return (
    <>
      <div className="field" role="radiogroup" aria-labelledby="grant-advanced-label">
        <span className="field-label" id="grant-advanced-label">Grant without an agent</span>
        {ADVANCED_MODES.map((option) => (
          <div key={option.value}>
            <label className="inline-actions">
              <input
                type="radio"
                name="grant-advanced-mode"
                value={option.value}
                checked={mode === option.value}
                aria-describedby={`grant-advanced-${option.value}-hint`}
                data-testid={`grant-advanced-${option.value}`}
                onChange={() => {
                  onModeChange(option.value);
                  if (subject.humanID || subject.agentID) onChange({ humanID: "", agentID: "", teamID: subject.teamID });
                }}
              />
              {option.label}
            </label>
            <span className="field-hint" id={`grant-advanced-${option.value}-hint`}>{option.hint}</span>
          </div>
        ))}
      </div>

      {customTeam ? (
        <>
          <TextField
            label="Team ID"
            hint="Enter the team ID exactly as it appears in mcp-runtime team list --output json (the id field, not the slug or name)."
            value={subject.teamID}
            data-testid={`${testPrefix}-team-custom`}
            onChange={(event) => onChange({ ...subject, agentID: "", teamID: event.target.value })}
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
            label={mode === "team" ? "Team" : "Member's team"}
            value={teamSlug}
            data-testid={`${testPrefix}-team-select`}
            options={[
              { value: "", label: "Select a team" },
              ...teams.map((team) => ({ value: team.slug, label: `${team.name || team.slug} (${team.slug})` })),
            ]}
            onChange={(event) => selectTeam(event.target.value)}
          />
          <button type="button" className="link-button" onClick={() => { setCustomTeam(true); setTeamSlug(""); onChange(NO_SUBJECT); }}>
            Enter a custom team ID
          </button>
        </>
      )}

      {mode === "human" ? (
        <MemberPicker
          key={teamSlug}
          testPrefix={testPrefix}
          teamSlug={teamSlug}
          value={subject.humanID}
          onChange={(humanID) => onChange({ ...subject, agentID: "", humanID })}
        />
      ) : null}
    </>
  );
}

function GrantSubjectFields({
  subject,
  advanced,
  limitMember,
  onAdvancedChange,
  onLimitMemberChange,
  onChange,
}: {
  subject: SubjectValues;
  advanced: GrantAdvancedMode;
  limitMember: boolean;
  onAdvancedChange: (mode: GrantAdvancedMode) => void;
  onLimitMemberChange: (limit: boolean) => void;
  onChange: (subject: SubjectValues) => void;
}) {
  // Entering or leaving the advanced modes starts from an empty subject, so an
  // agent picked on one side is never saved by the other.
  function toggleAdvanced() {
    onAdvancedChange(advanced ? "" : "human");
    onLimitMemberChange(false);
    onChange(NO_SUBJECT);
  }

  return (
    <>
      {advanced ? (
        <TeamSubjectFields mode={advanced} subject={subject} onModeChange={onAdvancedChange} onChange={onChange} />
      ) : (
        <AgentSubjectFields subject={subject} limitMember={limitMember} onLimitMemberChange={onLimitMemberChange} onChange={onChange} />
      )}
      <div className="field">
        <button type="button" className="link-button" aria-expanded={Boolean(advanced)} data-testid="grant-advanced-toggle" onClick={toggleAdvanced}>
          {advanced ? "Grant to an agent instead" : "Advanced: grant without an agent"}
        </button>
      </div>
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
    return "Choose a human, agent, or team subject.";
  }
  return "";
}

// The subject the form saves has to be the one its controls describe: an
// unfinished choice is an error, never a broader grant than the one shown.
export function validateGrantSubjectMode(draft: SubjectValues, advanced: GrantAdvancedMode, limitMember: boolean): string {
  if (advanced === "team") {
    return draft.teamID.trim() ? "" : "Choose the team this grant covers.";
  }
  if (advanced === "human") {
    return draft.humanID.trim() ? "" : "Choose the member this grant covers, or switch to “Whole team”.";
  }
  if (!draft.agentID.trim()) {
    return "Choose an agent, or use the advanced options to grant without one.";
  }
  if (limitMember && !draft.humanID.trim()) {
    return "Choose the member this grant is limited to, or clear “Limit to one member”.";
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
      ?? (errors.subject || errors.grant ? form.querySelector<HTMLElement>("[data-subject-fields] select, [data-subject-fields] input") : null)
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
  const [advanced, setAdvanced] = useState<GrantAdvancedMode>(() => grantAdvancedModeOf(draft));
  const [limitMember, setLimitMember] = useState(() => Boolean(draft.humanID && draft.agentID));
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
    const subjectError = (fixedAgent || delegating ? "" : validateGrantSubjectMode(draft, advanced, limitMember)) || validateSubject(draft);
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

      <fieldset className="form-fieldset">
        <legend>Identity</legend>
        <div className="form-grid">
          <TextField
            label="Grant name"
            autoFocus
            value={draft.name}
            required
            error={errors.name}
            announceError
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
        <legend>Subject</legend>
        <p className="field-hint">Who gets this access.</p>
        {!fixedAgent ? <label className="inline-actions"><input type="checkbox" checked={delegating} onChange={(event) => { setDelegating(event.target.checked); setLimitMember(false); updateDraft({ ...draft, teamID: "", humanID: "", agentID: "" }); }} />Delegate to another team</label> : null}
        <div className="form-grid" data-subject-fields>
          {fixedAgent ? <dl className="detail-grid" data-testid="grant-fixed-agent">
            <div><dt>Team</dt><dd>{fixedAgent.teamSlug}</dd></div>
            <div><dt>Agent ID</dt><dd>{fixedAgent.id}</dd></div>
          </dl> : delegating ? <DelegationRecipientFields key={`${draft.namespace}/${draft.server}`} namespace={draft.namespace} onChange={(subject) => updateDraft({ ...draft, ...subject })} /> : <GrantSubjectFields
            subject={draft}
            advanced={advanced}
            limitMember={limitMember}
            onAdvancedChange={setAdvanced}
            onLimitMemberChange={setLimitMember}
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
        <legend>Policy ceiling</legend>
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

// Disabled and expired grants stay visible, so a missing grant is explained
// instead of looking absent, but cannot be chosen.
function grantOption(grant: GrantSummary): { value: string; label: string; disabled?: boolean } {
  const unusable = grant.disabled ? "disabled" : expiryState(grant.expires_at) === "expired" ? "expired" : "";
  const label = `${grant.name} — ${subjectLabel(grant.subject)} on ${grant.server_ref?.name || "unknown server"}`;
  return unusable ? { value: grant.name, label: `${label} — ${unusable}, unavailable`, disabled: true } : { value: grant.name, label };
}

type SessionFormProps = {
  draft: SessionDraft;
  servers: ServerSummary[];
  namespaces: string[];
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
  busy,
  submitError,
  onChange,
  onCancel,
  onSubmit,
}: SessionFormProps) {
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [attempt, setAttempt] = useState(0);
  const formRef = useFocusFirstError(errors, attempt);
  const [grantName, setGrantName] = useState("");
  const crossTeam = subjectIsCrossTeam(servers, draft);
  const updateDraft = (next: SessionDraft) => onChange(withCrossTeamExpiry(draft, next, servers));
  const grantsQuery = useGrants(true, draft.namespace);
  const grants = (grantsQuery.data ?? []).filter((candidate) => !draft.server || candidate.server_ref?.name === draft.server);
  const grant = grants.find((candidate) => candidate.name === grantName);
  const teamsQuery = useTeams(true);
  const grantTeamSlug = (teamsQuery.data ?? []).find((team) => team.id === grant?.subject?.team_id)?.slug ?? "";

  // The subject is only ever the selected grant's subject. Changing the
  // namespace or the server away from that grant clears both together.
  function selectGrant(name: string) {
    const selected = grants.find((candidate) => candidate.name === name);
    setGrantName(selected ? name : "");
    updateDraft({
      ...draft,
      server: selected?.server_ref?.name || draft.server,
      humanID: selected?.subject?.human_id ?? "",
      agentID: selected?.subject?.agent_id ?? "",
      teamID: selected?.subject?.team_id ?? "",
    });
  }
  function clearGrant(next: SessionDraft) {
    setGrantName("");
    updateDraft({ ...next, humanID: "", agentID: "", teamID: "" });
  }

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) {
      return;
    }
    const next: Record<string, string> = {};
    const nameError = validateName(draft.name, "session");
    if (nameError) next.name = nameError;
    if (!draft.server.trim()) next.server = "Choose the server this session applies to.";
    if (!grant) {
      next.grant = "Choose the grant this session runs under.";
    } else {
      const subjectError = validateSubject(draft);
      if (subjectError) next.subject = subjectError;
    }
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
      <h3 className="form-panel-title">Create an agent session</h3>
      <p className="section-note" style={{ marginBottom: "var(--space-5)" }}>Agents usually get a session automatically through <code>mcp-runtime adapter proxy</code>. Create one by hand only when you need to. Choose the grant it runs under; the server and subject come from that grant.</p>

      <fieldset className="form-fieldset">
        <legend>Identity</legend>
        <div className="form-grid">
          <TextField
            label="Session name"
            autoFocus
            value={draft.name}
            required
            error={errors.name}
            announceError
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
            onChange={(event) => clearGrant({ ...draft, namespace: event.target.value })}
          />
          <ServerChoice
            servers={servers}
            value={draft.server}
            namespace={draft.namespace}
            error={errors.server}
            onChange={(value) => (grant && grant.server_ref?.name !== value ? clearGrant({ ...draft, server: value }) : updateDraft({ ...draft, server: value }))}
          />
        </div>
      </fieldset>

      <fieldset className="form-fieldset">
        <legend>Grant</legend>
        <p className="field-hint">A session only works under a grant, so its subject is taken from the grant you choose.</p>
        <div className="form-grid" data-subject-fields>
          {grantsQuery.error ? (
            <div className="field">
              <span className="field-label">Grant</span>
              <ErrorState
                title="Grants could not be loaded."
                detail="Try again before creating a session."
                onRetry={() => void grantsQuery.refetch()}
                testId="session-grants-error"
              />
            </div>
          ) : grantsQuery.isPending ? (
            <div className="field">
              <span className="field-label">Grant</span>
              <LoadingState label="Loading grants…" variant="inline" testId="session-grants-loading" />
            </div>
          ) : grants.length === 0 ? (
            <div className="field">
              <span className="field-label">Grant</span>
              <EmptyState
                title={draft.server ? "No grants cover this server in this namespace." : "This namespace has no grants."}
                detail="Create a grant first, then create the session from it."
                testId="session-grants-empty"
              />
            </div>
          ) : (
            <SelectField
              label="Grant"
              value={grant ? grantName : ""}
              required
              error={errors.grant}
              announceError
              errorTestId="session-grant-error"
              data-testid="session-grant-select"
              options={[{ value: "", label: "Select a grant" }, ...grants.map(grantOption)]}
              hint={draft.server ? "Grants for the selected server in this namespace." : "Grants in this namespace. Choosing one also sets the server."}
              onChange={(event) => selectGrant(event.target.value)}
            />
          )}
          {grant ? (
            <dl className="detail-grid" data-testid="session-grant-subject">
              <div><dt>Server</dt><dd>{grant.server_ref?.name || "—"}</dd></div>
              {grant.subject?.agent_id ? <div><dt>Agent ID</dt><dd>{grant.subject.agent_id}</dd></div> : null}
              {grant.subject?.human_id ? <div><dt>Member</dt><dd>{grant.subject.human_id}</dd></div> : null}
              {grant.subject?.team_id ? <div><dt>Team ID</dt><dd>{grant.subject.team_id}</dd></div> : null}
            </dl>
          ) : null}
          {grant && !grant.subject?.human_id ? (
            <MemberPicker
              key={`${grant.name}/${grantTeamSlug}`}
              testPrefix="session"
              teamSlug={grantTeamSlug}
              value={draft.humanID}
              label="Member (optional)"
              hint="This grant does not name a member. Choose who the session is for, or leave it empty to keep the grant's subject."
              unselectedHint="This grant's team is not in your directory, so its members cannot be listed."
              onChange={(humanID) => updateDraft({ ...draft, humanID })}
            />
          ) : null}
        </div>
        {errors.grant && (grantsQuery.error || grantsQuery.isPending || grants.length === 0) ? (
          <p className="field-error" role="alert" data-testid="session-grant-error">
            {errors.grant}
          </p>
        ) : null}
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
            label={crossTeam ? "Expires at (required for cross-team access)" : "Expires at"}
            type="datetime-local"
            value={draft.expiresAt}
            required={crossTeam}
            error={errors.expiresAt}
            announceError
            hint={localTimeHint(crossTeam)}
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
