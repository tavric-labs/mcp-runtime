import { useMemo, useState } from "react";

import { GrantForm, SessionForm, type GrantDraft, type SessionDraft } from "./accessForms";
import { AsyncSection } from "./AsyncSection";
import { StatusBadge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { ConfirmDialog, type ConfirmRequest } from "../../ui/ConfirmDialog";
import { DataTable, buildColumns } from "../../ui/DataTable";
import { SelectField, TextField } from "../../ui/Field";
import { FilterBar, FilterSummary, type FilterChip } from "../../ui/FilterBar";
import { Icon } from "../../ui/Icon";
import { EmptyState } from "../../ui/States";
import { PageHeader } from "../../ui/PageHeader";
import { RowActions } from "../../ui/RowActions";
import { expiryState, formatAbsolute, formatTimestamp, readableError } from "../../lib/format";
import { useAdminReload, useGrants, useSessions } from "../../hooks/useAdminData";
import { useCatalog } from "../../hooks/useCatalog";
import { createGrant, createSession, revokeGrantSessions, setGrantDisabled, setGrantMode, setSessionRevoked } from "../../api/admin";
import { readRuntimeConfig } from "../../api/config";
import { AccessLink, revocationLabel } from "../access/accessLinks";
import { sideEffectSentence, toolScopeLabel } from "../access/grantPermissions";
import { accessKey, subjectLabel } from "../../api/types";
import type { GrantSummary, SessionSummary } from "../../api/types";

export type AccessSelection =
  | { kind: "grant"; item: GrantSummary }
  | { kind: "session"; item: SessionSummary };

type AccessControlPanelProps = {
  namespace: string;
  onNamespaceChange: (namespace: string) => void;
  onSelect: (selection: AccessSelection) => void;
  onSignIn: () => void;
  canManage: boolean;
};

function defaultNamespace(current: string): string {
  return current.trim() || readRuntimeConfig().defaults.namespace || "mcp-servers-org";
}

function emptyGrantDraft(namespace: string): GrantDraft {
  return {
    mode: "enforce",
    name: "",
    namespace: defaultNamespace(namespace),
    server: "",
    humanID: "",
    agentID: "",
    teamID: "",
    maxTrust: "low",
    allowedSideEffects: ["read"],
    expiresAt: "",
  };
}

function emptySessionDraft(namespace: string): SessionDraft {
  return {
    name: "",
    namespace: defaultNamespace(namespace),
    server: "",
    humanID: "",
    agentID: "",
    teamID: "",
    consentedTrust: "low",
    expiresAt: "",
  };
}

const EXPIRED_DETAIL = "Past its expiry time";
const UNREADABLE_DETAIL = "Its expiry time cannot be read, so it is not counted as active";

// revoked=false alone does not mean a session can still be used: an expiry in
// the past ends it, and an expiry we cannot parse is reported as unknown.
export function sessionState(session: SessionSummary, now = Date.now()) {
  if (session.revoked) {
    return { tone: "attention" as const, label: "Revoked", detail: revocationLabel(session) };
  }
  switch (expiryState(session.expires_at, now)) {
    case "expired":
      return { tone: "attention" as const, label: "Expired", detail: EXPIRED_DETAIL };
    case "unparseable":
      return { tone: "unknown" as const, label: "Unknown expiry", detail: UNREADABLE_DETAIL };
    default:
      return { tone: "ready" as const, label: "Active", detail: "" };
  }
}

export function grantStatus(grant: GrantSummary, now = Date.now()) {
  if (grant.disabled) return { tone: "attention" as const, label: "Disabled", detail: "Turned off by an operator; enable it to restore access" };
  switch (expiryState(grant.expires_at, now)) {
    case "expired":
      return { tone: "attention" as const, label: "Expired", detail: EXPIRED_DETAIL };
    case "unparseable":
      return { tone: "unknown" as const, label: "Unknown expiry", detail: UNREADABLE_DETAIL };
    default:
      return { tone: "ready" as const, label: "Active", detail: "" };
  }
}

type StatusFilter = "" | "active" | "inactive";

// "1 disabled, 2 expired": the reasons behind a not-active total, in a fixed order.
function reasonBreakdown(labels: string[], order: Array<[string, string]>): string {
  const parts = order
    .map(([label, word]) => [labels.filter((value) => value === label).length, word] as const)
    .filter(([count]) => count > 0)
    .map(([count, word]) => `${count} ${word}`);
  return parts.join(", ") || "none";
}

function restoreNote(session: SessionSummary): string {
  if (session.revocation_cause === "server_retired") {
    return "Restoring will be refused while the server remains retired. Create a new session once the server is available.";
  }
  if (session.revocation_cause === "agent_deactivated") {
    return "Restoring will be refused while the agent remains deactivated. Create a new session instead.";
  }
  if (expiryState(session.expires_at) === "expired") {
    return `This session expired (${expiryText(session.expires_at)}), so restoring it will not make it usable. Create a new session.`;
  }
  return `The session becomes usable again until its expiry (${expiryText(session.expires_at)}).`;
}

export function expiryText(value: string | undefined): string {
  switch (expiryState(value)) {
    case "none":
      return "No expiry";
    case "unparseable":
      return `Unreadable (${value})`;
    default:
      return formatTimestamp(value);
  }
}

// One labelled rendering of a grant or session subject, shared by the lists and
// the detail page.
export function SubjectList({ subject }: { subject: GrantSummary["subject"] }) {
  const entries = [["Human", subject?.human_id], ["Agent", subject?.agent_id], ["Team ID", subject?.team_id]].filter(([, value]) => value);
  return entries.length ? <dl className="access-subject">{entries.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl> : <span className="muted">Unreported subject</span>;
}

export function AccessControlPanel({
  namespace,
  onNamespaceChange,
  onSelect,
  onSignIn,
  canManage,
}: AccessControlPanelProps) {
  const [filter, setFilter] = useState("");
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("");
  const [busyKey, setBusyKey] = useState("");
  const [actionError, setActionError] = useState("");
  const [actionNotice, setActionNotice] = useState("");
  const [confirm, setConfirm] = useState<ConfirmRequest | null>(null);
  const [grantDraft, setGrantDraft] = useState<GrantDraft | null>(null);
  const [sessionDraft, setSessionDraft] = useState<SessionDraft | null>(null);
  const reload = useAdminReload();

  const grantsQuery = useGrants(true, namespace);
  const sessionsQuery = useSessions(true, namespace);
  // The same authorized catalog the Servers screen reads, so the create forms
  // can offer real server and namespace choices instead of free text.
  const catalog = useCatalog(true, namespace);

  const grants = useMemo(() => grantsQuery.data ?? [], [grantsQuery.data]);
  const sessions = useMemo(() => sessionsQuery.data ?? [], [sessionsQuery.data]);

  const term = filter.trim().toLowerCase();
  const matches = (parts: Array<string | undefined>) =>
    !term || parts.filter(Boolean).join(" ").toLowerCase().includes(term);

  const matchesStatus = (label: string) =>
    !statusFilter || (statusFilter === "active") === (label === "Active");

  const visibleGrants = grants.filter((grant) =>
    matchesStatus(grantStatus(grant).label) &&
    matches([grant.name, grant.namespace, grant.server_ref?.name, subjectLabel(grant.subject)])
  );
  const visibleSessions = sessions.filter((session) =>
    matchesStatus(sessionState(session).label) &&
    matches([session.name, session.namespace, session.server_ref?.name, subjectLabel(session.subject), session.grant_name])
  );

  const grantsLoaded = grantsQuery.isSuccess;
  const sessionsLoaded = sessionsQuery.isSuccess;
  const activeGrantList = useMemo(() => grants.filter((grant) => grantStatus(grant).label === "Active"), [grants]);
  const activeGrants = activeGrantList.length;
  const activeSessions = sessions.filter((session) => sessionState(session).label === "Active").length;
  const grantReasons = reasonBreakdown(grants.map((grant) => grantStatus(grant).label), [["Disabled", "disabled"], ["Expired", "expired"], ["Unknown expiry", "with an unreadable expiry"]]);
  const sessionReasons = reasonBreakdown(sessions.map((session) => sessionState(session).label), [["Revoked", "revoked"], ["Expired", "expired"], ["Unknown expiry", "with an unreadable expiry"]]);
  const namespaceOptions = useMemo(() => {
    const names = new Set(catalog.namespaces.map((entry) => entry.namespace));
    names.add(defaultNamespace(namespace));
    return [...names].filter(Boolean).sort();
  }, [catalog.namespaces, namespace]);

  async function runAction(key: string, label: string, action: () => Promise<void>) {
    setBusyKey(key);
    setActionError("");
    setActionNotice("");
    try {
      await action();
      setActionNotice(label);
      reload();
    } catch (error) {
      setActionError(readableError(error, "The change could not be applied. Try again."));
    } finally {
      setBusyKey("");
      setConfirm(null);
    }
  }

  function askToggleGrant(grant: GrantSummary) {
    const disable = !grant.disabled;
    setConfirm({
      title: `${disable ? "Disable" : "Enable"} grant "${grant.name}"?`,
      body: disable
        ? `The gateway will stop matching this grant, so ${subjectLabel(grant.subject)} loses access to ${grant.server_ref?.name || "its server"} unless another grant allows it.`
        : `The gateway will match this grant again, restoring ${subjectLabel(grant.subject)}'s access up to ${grant.max_trust || "its"} trust.`,
      confirmLabel: disable ? "Disable grant" : "Enable grant",
      destructive: disable,
      onConfirm: () =>
        runAction(
          `grant:${accessKey(grant)}`,
          `Grant "${grant.name}" ${disable ? "disabled" : "enabled"}.`,
          () => setGrantDisabled(grant.namespace, grant.name, disable)
        ),
    });
  }

  function askChangeGrantMode(grant: GrantSummary) {
    const mode = grant.mode === "monitor" ? "enforce" : "monitor";
    setConfirm({
      title: `Switch grant "${grant.name}" to ${mode} mode?`,
      body: mode === "monitor"
        ? "This grant will record policy denials without blocking calls. Identity, session and other enforcing grant checks still apply."
        : "This grant will block calls that exceed its tool, trust or side-effect restrictions.",
      confirmLabel: `Switch to ${mode} mode`,
      destructive: false,
      onConfirm: () => runAction(`mode:${accessKey(grant)}`, `Grant "${grant.name}" set to ${mode}.`, () => setGrantMode(grant.namespace, grant.name, mode)),
    });
  }

  function askToggleSession(session: SessionSummary) {
    const revoke = !session.revoked;
    setConfirm({
      title: `${revoke ? "Revoke" : "Restore"} session "${session.name}"?`,
      body: revoke
        ? <>In-flight and future tool calls made with this session are denied immediately. Undo from the CLI: <code className="wrap-anywhere">mcp-runtime access session unrevoke {session.name} --namespace {session.namespace}</code></>
        : <>{restoreNote(session)} Same from the CLI: <code className="wrap-anywhere">mcp-runtime access session unrevoke {session.name} --namespace {session.namespace}</code></>,
      confirmLabel: revoke ? "Revoke session" : "Restore session",
      destructive: revoke,
      onConfirm: () =>
        runAction(
          `session:${accessKey(session)}`,
          `Session "${session.name}" ${revoke ? "revoked" : "restored"}.`,
          () => setSessionRevoked(session.namespace, session.name, revoke)
        ),
    });
  }

  function askRevokeGrantSessions(grant: GrantSummary) {
    const linked = sessions.filter((session) => session.grant_name === grant.name && session.grant_namespace === grant.namespace && sessionState(session).label === "Active").length;
    setConfirm({
      title: `Revoke sessions created from grant "${grant.name}"?`,
      body: <>Every active session issued under this grant will be revoked, and tool calls made with them are denied immediately.{sessionsLoaded ? ` ${linked} active ${linked === 1 ? "session" : "sessions"} listed here ${linked === 1 ? "is" : "are"} affected.` : ""} The grant itself remains enabled, so agents can connect again and get new sessions. Revoked sessions can only be restored one at a time.</>,
      confirmLabel: "Revoke sessions",
      destructive: true,
      onConfirm: () => runAction(
        `grant-sessions:${accessKey(grant)}`,
        `Sessions from grant "${grant.name}" revoked.`,
        async () => { await revokeGrantSessions(grant.namespace, grant.name); }
      ),
    });
  }

  // The ask* handlers only capture stable state setters and the reload callback, so they stay
  // correct for the memoized columns.
  const grantColumns = useMemo(() => buildColumns<GrantSummary>([
    { id: "name", header: "Grant", rowHeader: true, sortValue: grant => grant.name, cell: grant => <><button type="button" className="link-button" data-testid="grant-drilldown" onClick={() => onSelect({ kind: "grant", item: grant })}>{grant.name}</button><span className="cell-detail">{grant.namespace}</span></> },
    { id: "server", header: "Server", sortValue: grant => grant.server_ref?.name || "", cell: grant => grant.server_ref?.name || "—" },
    { id: "subject", header: "Subject", cell: grant => <SubjectList subject={grant.subject} /> },
    { id: "limits", header: "What it permits", cell: grant => <div className="access-permits"><span>{toolScopeLabel(grant)}</span><span className="cell-detail">Maximum trust: {grant.max_trust || "unreported"}</span><span className="cell-detail" title={sideEffectSentence(grant.allowed_side_effects)}>Side effects: {(grant.allowed_side_effects || []).join(", ") || "none reported"}</span></div> },
    { id: "expires", header: "Expires", sortValue: grant => grant.expires_at || "", cell: grant => grant.expires_at ? formatTimestamp(grant.expires_at) : "No expiry" },
    { id: "status", header: "Status", sortValue: grant => grantStatus(grant).label, cell: grant => { const status = grantStatus(grant); return <><StatusBadge tone={status.tone}>{status.label}</StatusBadge>{status.detail ? <span className="cell-detail access-status-reason">{status.detail}</span> : null}<span className="cell-detail">{grant.mode === "monitor" ? "Monitor mode: records, does not block" : "Enforce mode"}</span></>; } },
    { id: "actions", header: "Actions", cell: grant => canManage ? <RowActions label={`Actions for grant ${grant.name}`}>
      <Button variant="ghost" size="sm" data-testid="grant-toggle" title={grant.disabled ? "Match this grant again at the gateway" : "Stop the gateway matching this grant."} busy={busyKey === `grant:${accessKey(grant)}`} onClick={() => askToggleGrant(grant)}>{grant.disabled ? "Enable grant" : "Disable grant"}</Button>
      <Button variant="ghost" size="sm" data-testid="grant-mode-toggle" busy={busyKey === `mode:${accessKey(grant)}`} onClick={() => askChangeGrantMode(grant)}>{grant.mode === "monitor" ? "Switch to enforce mode" : "Switch to monitor mode"}</Button>
      <Button variant="danger-outline" size="sm" data-testid="grant-revoke-sessions" title="Revoke every active session issued from this grant" busy={busyKey === `grant-sessions:${accessKey(grant)}`} onClick={() => askRevokeGrantSessions(grant)}>Revoke sessions</Button>
    </RowActions> : null },
  // sessions and sessionsLoaded feed the revoke-sessions confirmation count.
  ]).filter(column => canManage || column.id !== "actions"), [busyKey, onSelect, canManage, sessions, sessionsLoaded]);
  const sessionColumns = useMemo(() => buildColumns<SessionSummary>([
    { id: "name", header: "Session", rowHeader: true, sortValue: session => session.name, cell: session => <><button type="button" className="link-button" data-testid="session-drilldown" onClick={() => onSelect({ kind: "session", item: session })}>{session.name}</button><span className="cell-detail">{session.namespace}</span></> },
    { id: "server", header: "Server", sortValue: session => session.server_ref?.name || "", cell: session => session.server_ref?.name || "—" },
    { id: "subject", header: "Subject", cell: session => <SubjectList subject={session.subject} /> },
    { id: "grant", header: "Issued under grant", sortValue: session => session.grant_name || "", cell: session => session.grant_name && session.grant_namespace ? <AccessLink kind="grant" namespace={session.grant_namespace} name={session.grant_name} agent={session.subject?.agent_id} /> : <span className="muted">Grant not recorded</span> },
    { id: "trust", header: "Consented trust", sortValue: session => session.consented_trust || "", cell: session => session.consented_trust || "—" },
    { id: "expires", header: "Expires", sortValue: session => Date.parse(session.expires_at || "") || 0, cell: session => <span title={formatAbsolute(session.expires_at)}>{expiryText(session.expires_at)}</span> },
    { id: "status", header: "Status", sortValue: session => sessionState(session).label, cell: session => { const state = sessionState(session); return <><StatusBadge tone={state.tone}>{state.label}</StatusBadge>{state.detail ? <span className="cell-detail access-status-reason">{state.detail}</span> : null}</>; } },
    { id: "actions", header: "Actions", cell: session => canManage ? <RowActions label={`Actions for session ${session.name}`}><Button variant={session.revoked ? "secondary" : "danger-outline"} size="sm" data-testid="session-toggle" title={session.revoked ? "Try to make this session usable again" : "Deny all further tool calls made with this session"} busy={busyKey === `session:${accessKey(session)}`} onClick={() => askToggleSession(session)}>{session.revoked ? "Restore" : "Revoke"}</Button></RowActions> : null },
  ]).filter(column => canManage || column.id !== "actions"), [busyKey, onSelect, canManage]);

  const chips: FilterChip[] = [];
  if (filter.trim()) {
    chips.push({ id: "filter", label: "Search", value: filter.trim(), onRemove: () => setFilter("") });
  }
  if (statusFilter) {
    chips.push({ id: "status", label: "Status", value: statusFilter === "active" ? "Active" : "Not active", onRemove: () => setStatusFilter("") });
  }
  if (namespace.trim()) {
    chips.push({
      id: "namespace",
      label: "Namespace",
      value: namespace.trim(),
      onRemove: () => onNamespaceChange(""),
    });
  }

  return (
    <div className="access-page">
      <PageHeader
        title="Access control"
        description="Grants decide who may use which server. Sessions are the connections issued under those grants."
        actions={
          <>
            <Button variant="secondary" icon="refresh" onClick={reload} data-testid="access-refresh">
              Refresh
            </Button>
            {canManage ? <Button
              variant="primary"
              icon="plus"
              data-testid="grant-create-toggle"
              aria-expanded={Boolean(grantDraft)}
              onClick={() => {
                setSessionDraft(null);
                setGrantDraft((current) => (current ? null : emptyGrantDraft(namespace)));
              }}
            >
              Create grant
            </Button> : null}
          </>
        }
      />

      <div className="access-introduction" style={{ marginBottom: 0 }}>
        <Icon name="shield" />
        <ol style={{ listStyle: "decimal", margin: 0, paddingLeft: "var(--space-5)" }}>
          <li><strong>Grant first.</strong> A grant says who may use which server, up to what trust and side effects.</li>
          <li><strong>Sessions follow.</strong> When an agent connects under a grant it gets a session: one identity's consent, until it expires or is revoked. You rarely create one by hand.</li>
          <li>The gateway checks each tool call against the grant, and against the session where the server requires one.</li>
        </ol>
      </div>
      <details className="access-explanation" style={{ marginTop: 0, marginBottom: "var(--space-6)" }}>
        <summary>How grants and sessions work together</summary>
        <p>A grant sets who may use a server, the maximum trust and the allowed side effects. A session records consented trust for one identity and period; the lower of the two trust levels applies. Active counts exclude expired or unreadable expiry values. A grant stops being active when an operator disables it or its expiry passes. A session stops being active when it is revoked (by hand, with its grant's sessions, or because its agent or server went away) or its expiry passes. Each row's Status column gives the reason. Open a grant or session to see its gateway decisions.</p>
        <p>Same from the CLI: <code>mcp-runtime access grant list</code>, <code>mcp-runtime access session list</code>, <code>mcp-runtime access explain</code></p>
      </details>
      <div role="group" aria-label="Access control summary" data-testid="access-stats"><dl className="access-summary">{[
        { label: "Active grants", value: grantsLoaded ? activeGrants : undefined },
        { label: "Inactive grants", value: grantsLoaded ? grants.length - activeGrants : undefined },
        { label: "Active sessions", value: sessionsLoaded ? activeSessions : undefined },
        { label: "Revoked or expired sessions", value: sessionsLoaded ? sessions.length - activeSessions : undefined },
      ].map(metric => <div key={metric.label}><dt>{metric.label}</dt><dd>{metric.value === undefined ? "—" : metric.value.toLocaleString()}</dd></div>)}</dl>
        <p className="access-summary-reasons" data-testid="access-stats-breakdown">
          {grantsLoaded ? <span>Inactive grants: {grantReasons}.</span> : null}
          {sessionsLoaded ? <span>Revoked or expired sessions: {sessionReasons}.</span> : null}
        </p>
      </div>
      <section className="access-filter-panel" aria-label="Access record filters">
      <FilterBar label="Filter access records">
        <TextField
          label="Search"
          type="search"
          fieldClassName="grow"
          leadingIcon
          placeholder="Name, server, human, agent, or team…"
          name="access-search"
          autoComplete="off"
          value={filter}
          data-testid="access-filter"
          onChange={(event) => setFilter(event.target.value)}
        />
        <SelectField
          label="Status"
          value={statusFilter}
          data-testid="access-status-filter"
          hint="Not active: disabled, revoked or expired."
          options={[
            { value: "", label: "Any status" },
            { value: "active", label: "Active" },
            { value: "inactive", label: "Not active" },
          ]}
          onChange={(event) => setStatusFilter(event.target.value as StatusFilter)}
        />
        <SelectField
          label="Namespace"
          value={namespace}
          data-testid="access-namespace"
          hint="Records are stored and managed within a namespace."
          options={[
            { value: "", label: "All namespaces" },
            ...namespaceOptions.map((ns) => ({ value: ns, label: ns })),
          ]}
          onChange={(event) => onNamespaceChange(event.target.value)}
        />
      </FilterBar>

      <FilterSummary
        chips={chips}
        count={`${grantsLoaded ? `${visibleGrants.length} ${visibleGrants.length === 1 ? "grant" : "grants"}` : grantsQuery.isPending ? "Loading grants…" : "Grant count unavailable"}, ${sessionsLoaded ? `${visibleSessions.length} ${visibleSessions.length === 1 ? "session" : "sessions"}` : sessionsQuery.isPending ? "loading sessions…" : "session count unavailable"}`}
        onClear={() => {
          setFilter("");
          setStatusFilter("");
          onNamespaceChange("");
        }}
        testId="access-summary"
      />
      </section>
      {!canManage ? <p className="access-readonly"><Icon name="info" /> View-only access. A team owner or platform administrator can change permissions.</p> : null}

      {actionNotice ? (
        <p className="notice notice-success" role="status" data-testid="access-action-notice">
          <Icon name="check" />
          <span className="notice-body">{actionNotice}</span>
        </p>
      ) : null}
      {actionError ? (
        <p className="notice notice-danger" role="alert" data-testid="access-action-error">
          <Icon name="alert" />
          <span className="notice-body">{actionError}</span>
        </p>
      ) : null}

      {grantDraft ? (
        <GrantForm
          draft={grantDraft}
          servers={catalog.servers}
          namespaces={namespaceOptions}
          busy={busyKey === "create-grant"}
          submitError={actionError}
          onChange={setGrantDraft}
          onCancel={() => setGrantDraft(null)}
          onSubmit={() =>
            void runAction("create-grant", `Grant "${grantDraft.name}" created. Next: connect the agent from Agents > agent > Connect.`, async () => {
              await createGrant({
                mode: grantDraft.mode || "enforce",
                name: grantDraft.name.trim(),
                namespace: grantDraft.namespace.trim(),
                server_ref: { name: grantDraft.server.trim() },
                subject: {
                  human_id: grantDraft.humanID.trim() || undefined,
                  agent_id: grantDraft.agentID.trim() || undefined,
                  team_id: grantDraft.teamID.trim() || undefined,
                },
                max_trust: grantDraft.maxTrust,
                allowed_side_effects: grantDraft.allowedSideEffects,
                expires_at: grantDraft.expiresAt ? new Date(grantDraft.expiresAt).toISOString() : undefined,
              });
              setGrantDraft(null);
            })
          }
        />
      ) : null}

      <section className="access-directory" aria-labelledby="grants-title" data-testid="grants-panel">
        <div className="access-directory-head">
          <h2 id="grants-title">
            Access grants
          </h2>
          <p className="section-note">Who may use which server, and up to what limits.</p>
        </div>
        <AsyncSection
          query={grantsQuery}
          loadingLabel="Loading access grants…"
          errorTitle="Access grants could not be loaded."
          onRetry={reload}
          onSignIn={onSignIn}
          testId="grants"
        >
          {grants.length ? <DataTable
            columns={grantColumns}
            rows={visibleGrants}
            rowKey={accessKey}
            caption="Access grants with server, subject, the tools, trust ceiling and side effects each permits, and status."
            regionLabel="Grant directory table"
            testId="grants-table"
            minWidth={canManage ? 900 : 850}
            emptyMessage={
              grants.length === 0 ? "No grants yet." : "No grants match these filters. Clear filters to see all."
            }
          /> : <EmptyState icon="shield" title="No access grants yet" detail={canManage ? "Create a grant to let a human, agent or team use a server, with trust and side-effect limits." : "Ask a team owner or administrator to grant you access to a server."} action={canManage ? <Button variant="primary" icon="plus" onClick={() => { setSessionDraft(null); setGrantDraft(current => current || emptyGrantDraft(namespace)); }}>Create a grant</Button> : undefined} testId="grants-empty" />}
        </AsyncSection>
      </section>

      <section className="access-directory" aria-labelledby="sessions-title" data-testid="sessions-panel">
        <div className="access-directory-head">
          <h2 id="sessions-title">
            Agent sessions
          </h2>
          <p className="section-note">Who is connected under a grant, at what trust, and until when. Sessions are issued automatically when an agent connects.</p>
          {canManage ? <div className="access-directory-actions">
            <Button
              variant="secondary"
              size="sm"
              icon="plus"
              data-testid="session-create-toggle"
              aria-expanded={Boolean(sessionDraft)}
              onClick={() => {
                setGrantDraft(null);
                setSessionDraft((current) => (current ? null : emptySessionDraft(namespace)));
              }}
            >
              Create session by hand
            </Button>
          </div> : null}
        </div>
      {sessionDraft ? (
        <SessionForm
          draft={sessionDraft}
          servers={catalog.servers}
          namespaces={namespaceOptions}
          activeGrants={grantsLoaded ? activeGrantList : undefined}
          activeGrantsNamespace={namespace.trim()}
          busy={busyKey === "create-session"}
          submitError={actionError}
          onChange={setSessionDraft}
          onCancel={() => setSessionDraft(null)}
          onSubmit={() =>
            void runAction("create-session", `Session "${sessionDraft.name}" created.`, async () => {
              await createSession({
                name: sessionDraft.name.trim(),
                namespace: sessionDraft.namespace.trim(),
                server_ref: { name: sessionDraft.server.trim() },
                subject: {
                  human_id: sessionDraft.humanID.trim() || undefined,
                  agent_id: sessionDraft.agentID.trim() || undefined,
                  team_id: sessionDraft.teamID.trim() || undefined,
                },
                consented_trust: sessionDraft.consentedTrust,
                expires_at: sessionDraft.expiresAt
                  ? new Date(sessionDraft.expiresAt).toISOString()
                  : undefined,
              });
              setSessionDraft(null);
            })
          }
        />
      ) : null}
        <AsyncSection
          query={sessionsQuery}
          loadingLabel="Loading agent sessions…"
          errorTitle="Agent sessions could not be loaded."
          onRetry={reload}
          onSignIn={onSignIn}
          testId="sessions"
        >
          {sessions.length ? <DataTable
            columns={sessionColumns}
            rows={visibleSessions}
            rowKey={accessKey}
            caption="Agent sessions with server, subject, authorizing grant, consented trust, expiry, and status."
            regionLabel="Session directory table"
            testId="sessions-table"
            minWidth={canManage ? 1020 : 960}
            emptyMessage={
              sessions.length === 0 ? "No sessions yet." : "No sessions match these filters. Clear filters to see all."
            }
          /> : <EmptyState icon="key" title="No agent sessions yet" detail={canManage ? "Create an access grant first, then connect an agent. A session is usually created for you when it connects." : "Sessions appear here when an agent connects under a grant. To get a grant, ask a team owner or administrator."} action={canManage ? <Button variant="secondary" icon="plus" onClick={() => { setGrantDraft(null); setSessionDraft(current => current || emptySessionDraft(namespace)); }}>Create a session</Button> : undefined} testId="sessions-empty" />}
        </AsyncSection>
      </section>

      {confirm ? (
        <ConfirmDialog
          {...confirm}
          busy={busyKey !== ""}
          onCancel={() => setConfirm(null)}
          testId="access-confirm"
          confirmTestId="access-confirm-yes"
          cancelTestId="access-confirm-cancel"
        />
      ) : null}
    </div>
  );
}
