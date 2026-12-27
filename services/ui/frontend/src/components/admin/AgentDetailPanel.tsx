import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";

import { createGrant, getAgent, revokeGrantSessions, setGrantDisabled, setSessionRevoked } from "../../api/admin";
import { ForbiddenError, UnauthorizedError } from "../../api/client";
import type { AgentRecord, CertificateIssuance, GrantSummary, SessionSummary } from "../../api/types";
import { useAdminReload, useTeams, ADMIN_QUERY_KEY } from "../../hooks/useAdminData";
import { useCatalog } from "../../hooks/useCatalog";
import { expiryState, formatTimestamp, readableError } from "../../lib/format";
import { StatusBadge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { ConfirmDialog, type ConfirmRequest } from "../../ui/ConfirmDialog";
import { CopyButton } from "../../ui/CopyButton";
import { DataTable, buildColumns } from "../../ui/DataTable";
import { PageHeader } from "../../ui/PageHeader";
import { EmptyState, ErrorState, LoadingState } from "../../ui/States";
import { GrantForm, type GrantDraft } from "./accessForms";
import { sessionState } from "./AccessControlPanel";
import { AgentLifecycleDialog } from "./AgentLifecycleDialog";
import { AccessLink, AuthorizingGrant, revocationLabel } from "../access/accessLinks";
import { MetricGrid } from "../../ui/MetricCard";
import { AgentActivityPanel } from "./AgentActivityPanel";
import { AgentCliHelp } from "./AgentCliHelp";
import { Tabs } from "../../ui/Tabs";
import { Icon } from "../../ui/Icon";

const AGENT_VIEWS = ["access", "connect", "activity", "certificates"] as const;
type AgentView = typeof AGENT_VIEWS[number];
function agentView(value?: string): AgentView { return AGENT_VIEWS.includes(value as AgentView) ? value as AgentView : "access"; }
function grantStatus(grant: GrantSummary) {
  if (grant.disabled) return { tone: "attention" as const, label: "Disabled" };
  switch (expiryState(grant.expires_at)) {
    case "expired": return { tone: "attention" as const, label: "Expired" };
    case "unparseable": return { tone: "unknown" as const, label: "Unknown expiry" };
    default: return { tone: "ready" as const, label: "Active" };
  }
}
function toggleGrantBody(grant: GrantSummary, agentID: string) {
  if (grant.disabled) return "The gateway will match this grant again.";
  const who = grant.subject?.agent_id === agentID ? "this agent loses" : "every agent this grant covers, including this one, loses";
  return `The gateway will stop matching this grant, so ${who} access to ${grant.server_ref?.name || "its server"} unless another grant allows it.`;
}
type Props = { id: string; platformAdmin: boolean; onBack: () => void; initialView?: string; onViewChange?: (view: string) => void };

function initialGrant(agent: AgentRecord, namespace: string): GrantDraft {
  return {
    name: "", namespace, server: "", humanID: "", agentID: agent.id,
    teamID: agent.team_id, maxTrust: "low", allowedSideEffects: ["read"], expiresAt: "",
  };
}

// Where an agent stands and the one thing to do next, from data the page already
// loads: its state, the grants that currently let it use a server, and its
// active sessions. Counts cover only records the viewer may see.
export function agentStanding({ active, usableGrants, activeSessions, canManage = true }: { active: boolean; usableGrants: number; activeSessions: number; canManage?: boolean }): { tone: "ready" | "attention"; text: string } {
  if (!active) return { tone: "attention", text: canManage ? "This agent is inactive, so it cannot connect. Reactivate it from Agent lifecycle to use it again." : "This agent is inactive, so it cannot connect. Ask a team owner or platform administrator to reactivate it." };
  if (usableGrants === 0) return { tone: "attention", text: canManage ? "No usable access grant yet, so every tool call is denied. Next: Grant access to a server." : "No usable access grant yet, so every tool call is denied. Next: ask a team owner or platform administrator to grant access to a server." };
  if (activeSessions === 0) return { tone: "attention", text: "Granted but not connected. Next: open Connect and start the adapter for this agent." };
  return { tone: "ready", text: `Connected with ${activeSessions.toLocaleString()} active session${activeSessions === 1 ? "" : "s"}. Calls are checked against its grants.` };
}

export function AgentDetailPanel({ id, platformAdmin, onBack, initialView, onViewChange }: Props) {
  const reload = useAdminReload();
  const query = useQuery({ queryKey: [ADMIN_QUERY_KEY, "agent", id], queryFn: () => getAgent(id) });
  const teamsQuery = useTeams(true);
  const teamNamespace = teamsQuery.data?.find((team) => team.slug === query.data?.agent.team_slug)?.namespace || "";
  const catalog = useCatalog(Boolean(query.data?.can_manage) && Boolean(teamNamespace), platformAdmin ? "" : teamNamespace);
  const [draft, setDraft] = useState<GrantDraft | null>(null);
  const [confirm, setConfirm] = useState<ConfirmRequest | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [lifecycle, setLifecycle] = useState(false);
  const [view, setView] = useState<AgentView>(() => agentView(initialView));
  useEffect(() => { setView(agentView(initialView)); }, [initialView, id]);
  function selectView(next: AgentView) { setView(next); onViewChange?.(next === "access" ? "" : next); }

  async function act(message: string, run: () => Promise<unknown>) {
    setBusy(true); setError(""); setNotice("");
    try { await run(); setNotice(message); setDraft(null); reload(); }
    catch (cause) { setError(readableError(cause, "The change could not be applied. Try again.")); }
    finally { setBusy(false); setConfirm(null); }
  }

  if (query.isPending) return <LoadingState label="Loading agent details…" testId="agent-detail-loading" />;
  if (query.error) return <ErrorState title={query.error instanceof ForbiddenError ? "You cannot view this agent." : query.error instanceof UnauthorizedError ? "Sign in to view this agent." : "Agent details could not be loaded."} detail={readableError(query.error, "Could not load this agent. Try again.")} onRetry={() => void query.refetch()} testId="agent-detail-error" />;
  const { agent, grants, sessions, can_manage: canManage } = query.data;
  const canManageResource = (namespace: string) => canManage && (platformAdmin || namespace === teamNamespace);
  const grantColumns = buildColumns<GrantSummary>([
    { id: "name", header: "Grant", rowHeader: true, cell: (grant) => <AccessLink kind="grant" namespace={grant.namespace} name={grant.name} agent={agent.id} /> },
    { id: "server", header: "Server", cell: (grant) => grant.server_ref?.name || "—" },
    { id: "subject", header: "Human", cell: (grant) => grant.subject?.human_id || "Any team member" },
    { id: "trust", header: "Trust", cell: (grant) => grant.max_trust || "—" },
    { id: "effects", header: "Side effects", cell: (grant) => grant.allowed_side_effects?.join(", ") || "—" },
    { id: "expires", header: "Expires", cell: (grant) => grant.expires_at ? formatTimestamp(grant.expires_at) : "No expiry" },
    { id: "status", header: "Status", cell: (grant) => { const state = grantStatus(grant); return <StatusBadge tone={state.tone}>{state.label}</StatusBadge>; } },
    { id: "actions", header: "Actions", cell: (grant) => canManageResource(grant.namespace) ? <div className="cell-actions">
      <Button variant="ghost" size="sm" disabled={busy} onClick={() => setConfirm({ title: `${grant.disabled ? "Enable" : "Disable"} grant “${grant.name}”?`, body: toggleGrantBody(grant, agent.id), confirmLabel: grant.disabled ? "Enable grant" : "Disable grant", destructive: !grant.disabled, onConfirm: () => act(`Grant “${grant.name}” ${grant.disabled ? "enabled" : "disabled"}.`, () => setGrantDisabled(grant.namespace, grant.name, !grant.disabled)) })}>{grant.disabled ? "Enable" : "Disable"}</Button>
      <Button variant="ghost" size="sm" disabled={busy} onClick={() => setConfirm({ title: `Revoke sessions for grant “${grant.name}”?`, body: `Active sessions made under this grant will be revoked${grant.subject?.agent_id === agent.id ? " (only this agent’s sessions, since the grant is for this agent)" : ", for every agent this grant covers, not only this one"}. Clients must reconnect to get a new session. ${grant.disabled ? "The grant stays disabled." : "The grant stays enabled, so they can reconnect."}`, confirmLabel: "Revoke sessions", destructive: true, onConfirm: () => act(`Sessions for grant “${grant.name}” revoked.`, () => revokeGrantSessions(grant.namespace, grant.name)) })}>Revoke sessions</Button>
    </div> : null },
  ]);
  const sessionColumns = buildColumns<SessionSummary>([
    { id: "name", header: "Session", rowHeader: true, cell: (session) => <AccessLink kind="session" namespace={session.namespace} name={session.name} agent={agent.id} /> },
    { id: "server", header: "Server", cell: (session) => session.server_ref?.name || "—" },
    { id: "human", header: "Human", cell: (session) => session.subject?.human_id || "—" },
    { id: "grant", header: "Authorizing grant", cell: (session) => <AuthorizingGrant session={session} /> },
    { id: "expires", header: "Expires", cell: (session) => session.expires_at ? formatTimestamp(session.expires_at) : "No expiry" },
    { id: "status", header: "Status", cell: (session) => { const state = sessionState(session); return <StatusBadge tone={state.tone}>{state.label}</StatusBadge>; } },
    { id: "cause", header: "Revocation cause", cell: revocationLabel },
    { id: "actions", header: "Actions", cell: (session) => canManageResource(session.namespace) && !session.revoked ? <Button variant="ghost" size="sm" disabled={busy} onClick={() => setConfirm({ title: `Revoke session “${session.name}”?`, body: "Future tool calls made with this session will be denied.", confirmLabel: "Revoke session", destructive: true, onConfirm: () => act(`Session “${session.name}” revoked.`, () => setSessionRevoked(session.namespace, session.name, true)) })}>Revoke</Button> : null },
  ]);
  const certificates = query.data.certificates;
  const certificateColumns = buildColumns<CertificateIssuance>([
    { id: "issued", header: "Issued", rowHeader: true, cell: row => formatTimestamp(row.issued_at) },
    { id: "session", header: "Session", cell: row => <AccessLink kind="session" name={row.session} namespace={row.namespace} agent={agent.id} /> },
    { id: "server", header: "Server", cell: row => `${row.namespace}/${row.server}` },
    { id: "human", header: "Delegating human", cell: row => row.human_id || "Unreported" },
    { id: "expires", header: "Certificate expires", cell: row => formatTimestamp(row.not_after) },
    { id: "serial", header: "Serial / fingerprint", cell: row => <><span className="copy-row"><span className="copy-value">{row.serial}</span><CopyButton value={row.serial} label={`Copy certificate serial ${row.serial}`} /></span><span className="cell-detail copy-row"><span className="copy-value">{row.fingerprint_sha256}</span><CopyButton value={row.fingerprint_sha256} label={`Copy certificate fingerprint ${row.fingerprint_sha256}`} /></span></> },
  ]);

  const activeSessions = sessions.filter(session => sessionState(session).label === "Active").length;
  const owningTeam = teamsQuery.data?.find(team => team.slug === agent.team_slug);
  function openGrant() { selectView("access"); setDraft(initialGrant(agent, teamNamespace)); }
  // Servers this agent can use now, one entry per server and namespace.
  const granted = [...new Map(grants.filter((grant) => grant.server_ref?.name && ["none", "valid"].includes(expiryState(grant.expires_at)) && !grant.disabled)
    .map((grant) => { const target = { server: grant.server_ref!.name, namespace: grant.server_ref!.namespace || grant.namespace }; return [`${target.namespace}/${target.server}`, target] as const; })).values()];
  const only = granted.length === 1 ? granted[0] : undefined;
  const grantsEmptyDetail = agent.status !== "active"
    ? (canManage ? "This agent is inactive. Reactivate it from Agent lifecycle before granting access." : "This agent is inactive. Ask a team owner or administrator to reactivate it before granting access.")
    : !canManage ? "Ask a team owner or administrator to grant this agent access to a server."
    : teamNamespace || teamsQuery.isPending ? "Create a grant to let this agent use a server."
    : "Create a grant to let this agent use a server. The owning team could not be resolved here, so Grant access is unavailable; refresh the agent or use the CLI.";
  const loginCommand = `mcp-runtime auth login --api-url ${window.location.origin}`;
  const proxyCommand = `mcp-runtime adapter proxy --runtime-url https://<mcp-host>/${only?.server ?? "<server>"}/mcp --server ${only?.server ?? "<server>"} --namespace ${only?.namespace ?? "<namespace>"} --agent ${agent.id} --auto-refresh`;

  return <div className="agent-detail-page" data-testid="agent-detail">
    <PageHeader title={agent.name} description="Team-owned agent identity" breadcrumb={[{ label: "Agents", onClick: onBack }, { label: agent.name }]}
      actions={<><Button variant="secondary" icon="refresh" busy={query.isFetching} onClick={() => void query.refetch()}>Refresh agent</Button><Button variant="primary" icon="key" onClick={() => selectView("connect")}>Connect agent</Button></>} />
    <section className="agent-identity" aria-label="Agent identity">
      <div className="agent-identity-heading"><div className="agent-owner"><Icon name="shield" size={22} /><div><span className="agent-meta-label">Owning team</span><a href={`#/agents?team=${encodeURIComponent(agent.team_slug)}`}>{owningTeam?.name || agent.team_slug}</a></div></div><StatusBadge tone={agent.status === "active" ? "ready" : "attention"}>{agent.status === "active" ? "Active" : "Inactive"}</StatusBadge></div>
      <div className="agent-stable-id"><span className="agent-meta-label">Agent ID</span><div><code translate="no">{agent.id}</code><CopyButton value={agent.id} label="Copy agent ID" /></div></div>
      <p className="agent-id-purpose">Permanent, even if the agent is renamed. Use it to name this agent in access grants and in CLI commands such as <code translate="no">--agent &lt;agent-id&gt;</code>.</p>
      <dl className="agent-team-ids">
        <div><dt>Team ID</dt><dd><span className="copy-row"><code translate="no" className="copy-value" title={agent.team_id}>{agent.team_id}</code><CopyButton value={agent.team_id} label="Copy team ID" /></span><span className="agent-id-purpose">Goes with the agent ID in access grants.</span></dd></div>
        <div><dt>Team slug</dt><dd><span className="copy-row"><code translate="no" className="copy-value" title={agent.team_slug}>{agent.team_slug}</code><CopyButton value={agent.team_slug} label="Copy team slug" /></span><span className="agent-id-purpose">Names the team in CLI commands.</span></dd></div>
      </dl>
      <dl className="agent-metadata"><div><dt>Created by (user ID)</dt><dd>{agent.created_by || "Not recorded"}</dd></div><div><dt>Created</dt><dd>{formatTimestamp(agent.created_at)}</dd></div><div><dt>Last updated</dt><dd>{formatTimestamp(agent.updated_at)}</dd></div></dl>
    </section>
    {(() => { const standing = agentStanding({ active: agent.status === "active", usableGrants: granted.length, activeSessions, canManage }); return <p className={`notice ${standing.tone === "ready" ? "notice-success" : "notice-warning"}`} role="status" data-testid="agent-standing">{standing.text}</p>; })()}
    <div role="group" aria-label="Visible session lifecycle"><dl className="agent-summary">
      <div><dt>Servers with usable access</dt><dd>{granted.length.toLocaleString()}</dd></div>
      <div><dt>Visible sessions issued</dt><dd>{sessions.length.toLocaleString()}</dd></div>
      <div><dt>Active sessions</dt><dd>{activeSessions.toLocaleString()}</dd></div>
      <div><dt>Certificates recorded <span>Last 7 days</span></dt><dd>{certificates?.recorded.toLocaleString() ?? "—"}</dd></div>
    </dl></div>
    <p className="agent-scope-caption">Access and session counts cover records visible to your account.</p>
    {notice ? <p className="notice notice-success" role="status">{notice}</p> : null}
    {error ? <p className="notice notice-danger" role="alert">{error}</p> : null}
    <Tabs items={[{ id: "access", label: "Access & sessions" }, { id: "connect", label: "Connect" }, { id: "activity", label: "Activity" }, { id: "certificates", label: "Certificates" }]} active={view} onSelect={selectView} label="Agent sections" testIdPrefix="agent-tab" />
    <div role="tabpanel" id="panel-access" aria-labelledby="tab-access" tabIndex={0} hidden={view !== "access"}>
      <section className="agent-panel" aria-labelledby="agent-grants-title">
        <div className="agent-section-head"><div><h2 id="agent-grants-title">Access grants</h2><p>A grant lets this agent use a server, up to a trust level.</p></div>{canManage && agent.status === "active" && teamNamespace ? <Button variant="primary" icon="plus" onClick={openGrant} data-testid="agent-grant-access">Grant access</Button> : null}</div>
    {canManage && agent.status === "active" && teamsQuery.isPending ? <LoadingState label="Loading agent team…" testId="agent-team-loading" /> : null}
    {canManage && agent.status === "active" && teamsQuery.error ? <ErrorState title="Agent team could not be loaded." onRetry={() => void teamsQuery.refetch()} testId="agent-team-error" /> : null}
    {canManage && agent.status === "active" && teamNamespace ? <section className="agent-grant-form">
      {draft && catalog.status === "loading" ? <LoadingState label="Loading servers for grant…" testId="agent-grant-catalog-loading" /> : null}
      {draft && catalog.status === "error" ? <ErrorState title="Servers could not be loaded." detail={catalog.error} onRetry={catalog.reload} testId="agent-grant-catalog-error" /> : null}
      {draft && catalog.status === "unauthorized" ? <ErrorState title="Sign in to load servers." testId="agent-grant-catalog-unauthorized" /> : null}
      {draft && catalog.status === "ready" ? <GrantForm draft={draft} fixedAgent={{ id: agent.id, teamID: agent.team_id, teamSlug: agent.team_slug }} servers={catalog.servers} namespaces={catalog.namespaces.map((item) => item.namespace)} busy={busy} submitError={error} onChange={setDraft} onCancel={() => setDraft(null)} onSubmit={() => void act(`Grant “${draft.name}” created.`, () => createGrant({ name: draft.name.trim(), namespace: draft.namespace, server_ref: { name: draft.server.trim() }, subject: { agent_id: agent.id, team_id: agent.team_id }, mode: draft.mode || "enforce", max_trust: draft.maxTrust, allowed_side_effects: draft.allowedSideEffects, expires_at: draft.expiresAt ? new Date(draft.expiresAt).toISOString() : undefined }))} /> : null}
    </section> : null}

        {grants.length ? <DataTable columns={grantColumns} rows={grants} rowKey={grant => `${grant.namespace}/${grant.name}`} caption="Access grants for this agent that you can see." regionLabel="Agent grants" testId="agent-grants-table" emptyMessage="No grants yet." /> : <EmptyState icon="shield" title="No access grants yet" detail={grantsEmptyDetail} testId="agent-grants-empty" />}
      </section>
      <section className="agent-panel" aria-labelledby="agent-sessions-title">
        <div className="agent-section-head"><div><h2 id="agent-sessions-title">Sessions</h2><p>A session is a time-limited connection made under a grant, including revoked and expired ones.</p></div></div>
        {sessions.length ? <DataTable columns={sessionColumns} rows={sessions} rowKey={session => `${session.namespace}/${session.name}`} caption="Agent sessions visible to you, including expired and revoked history." regionLabel="Agent sessions" testId="agent-sessions-table" emptyMessage="No sessions visible." /> : <EmptyState icon="key" title="No sessions yet" detail="Connect your MCP client through the adapter to create a session for this agent." action={<Button variant="secondary" onClick={() => selectView("connect")}>View connection steps</Button>} testId="agent-sessions-empty" />}
      </section>
    </div>
    <div role="tabpanel" id="panel-connect" aria-labelledby="tab-connect" tabIndex={0} hidden={view !== "connect"}>
      <section className="agent-panel agent-connect" aria-labelledby="agent-connect-title"><h2 id="agent-connect-title">Connect this agent</h2><p className="agent-section-description">Use this agent with your MCP client: grant access, sign in, run the adapter, then point the client at it.</p>
        {agent.status !== "active" ? <p className="notice notice-danger">This agent is inactive. A team owner or platform administrator must reactivate it before new connections can be created.</p> : null}
        <ol className="agent-connection-steps">
          <li><div className="agent-step-content"><h3>Grant access to a server</h3><p>Use an enabled grant for this agent and your target server. A team owner or platform administrator can create one.</p>{granted.length === 0 ? <p>No enabled, unexpired grant for this agent yet.</p> : null}{granted.map((target) => <p key={`${target.namespace}/${target.server}`}>Granted: <code translate="no">{target.server}</code> in <code translate="no">{target.namespace}</code></p>)}{canManage && agent.status === "active" && teamNamespace ? <Button variant="secondary" size="sm" onClick={openGrant}>Choose a server and grant access</Button> : null}</div></li>
          <li><div className="agent-step-content"><h3>Sign in to your platform</h3><p>This uses the address of this console. Change it if your platform API is on another host.</p><div className="agent-command"><pre><code translate="no">{loginCommand}</code></pre><CopyButton value={loginCommand} label="Copy sign-in command" /></div></div></li>
          <li><div className="agent-step-content"><h3>Start the local adapter</h3><p>{only ? "Replace the MCP URL. The server, namespace and agent ID are filled in." : "Replace the MCP URL, server and namespace. The agent ID is filled in."}</p><div className="agent-command"><pre><code translate="no">{proxyCommand}</code></pre><CopyButton value={proxyCommand} label="Copy adapter command" /></div><p className="agent-command-note">The adapter creates a session and keeps its certificate in memory.</p><p className="agent-command-note">Find the MCP URL on the server’s page under <a href="#/servers">Servers</a>.</p></div></li>
          <li><div className="agent-step-content"><h3>Point your MCP client at the adapter</h3><p>In Claude, Cursor or VS Code, use <code translate="no">http://127.0.0.1:8099/mcp</code> as the server address. Leave the adapter running, make a tool call, then open the Activity tab.</p><p className="agent-command-note">On the public platform, a call made without an adapter identity is recorded as Denied with 401 missing_identity. That denial is expected.</p></div></li>
        </ol>
        <details className="agent-help"><summary>Saved certificates and OAuth targets</summary><p>For a saved certificate, use <code>mcp-runtime adapter enroll</code> with the same server, namespace, and agent. The private key stays local. OAuth targets also require a bearer token from the MCP client. A grant alone does not establish a connection; direct clients follow the server’s gateway policy.</p></details>
      </section>
      <AgentCliHelp teamSlug={agent.team_slug} agentID={agent.id} />
    </div>
    <div role="tabpanel" id="panel-activity" aria-labelledby="tab-activity" tabIndex={0} hidden={view !== "activity"}>{view === "activity" ? <AgentActivityPanel key={agent.id} agentID={agent.id} platformAdmin={platformAdmin} onConnect={() => selectView("connect")} /> : null}</div>
    <div role="tabpanel" id="panel-certificates" aria-labelledby="tab-certificates" tabIndex={0} hidden={view !== "certificates"}>
    <section className="agent-panel" aria-label="Agent certificate issuance">
      <h2 className="section-title">Recorded certificate issuance</h2>
      <p className="section-note">Public certificate issuance recorded in the last 7 days.</p>
      <details className="agent-help"><summary>About certificate history</summary><p>Each certificate belongs to a session that a person delegated to this agent. A session can have several certificates. Only recorded issuance is shown; older certificates may not appear. A revoked or expired session loses access even if its certificate is still valid.</p></details>
      {certificates ? <>
        <MetricGrid label="Recorded certificates" metrics={[{ label: "Recorded certificates issued", value: certificates.recorded, hint: "Last 7 days, within your agent visibility" }]} />
        <p className="section-note">{formatTimestamp(certificates.since)} – {formatTimestamp(certificates.until)}. Showing the latest {certificates.recent.length} of {certificates.recorded} recorded issuances (maximum 100).</p>
        <DataTable columns={certificateColumns} rows={certificates.recent} rowKey={row => `${row.fingerprint_sha256}/${row.issued_at}`} caption="Recorded certificate issuance; private keys and certificate PEM are never displayed." regionLabel="Agent certificate history" testId="agent-certificates-table" emptyMessage="No certificate issuance recorded in this window. This does not establish that no older certificates exist. Certificates are issued when the adapter starts a session; see the Connect tab." />
      </> : <ErrorState title="Certificate history is unavailable." detail={query.data.certificates_error || "The service did not return recorded issuance data."} onRetry={() => void query.refetch()} testId="agent-certificates-error" />}
    </section>
    </div>
    {canManage ? <details className="agent-maintenance"><summary>Agent lifecycle</summary><div><h2>{agent.status === "active" ? "Deactivate this identity" : "Reactivate this identity"}</h2><p>{agent.status === "active" ? "Deactivation revokes this agent’s sessions right away and denies its tool calls. You can reactivate it later with the same agent ID and grants; clients then reconnect. You review the affected sessions before confirming." : "Reactivation lets this agent connect again with the same agent ID and grants. Previously revoked sessions stay revoked, so clients must reconnect."}</p><Button variant={agent.status === "active" ? "danger-outline" : "secondary"} onClick={() => setLifecycle(true)}>{agent.status === "active" ? "Deactivate agent" : "Reactivate agent"}</Button></div></details> : null}
    {confirm ? <ConfirmDialog {...confirm} busy={busy} onCancel={() => setConfirm(null)} /> : null}
    {lifecycle ? <AgentLifecycleDialog agent={agent} onClose={() => setLifecycle(false)} onChanged={reload} /> : null}
  </div>;
}
