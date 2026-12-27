import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { listEvents } from "../../api/admin";
import type { GatewayEvent } from "../../api/types";
import { ADMIN_QUERY_KEY, useTeams } from "../../hooks/useAdminData";
import { StatusBadge, decisionTone } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { DataTable, buildColumns } from "../../ui/DataTable";
import { ErrorState, LoadingState } from "../../ui/States";
import { formatAbsolute, formatTimestamp, readableError } from "../../lib/format";
import { AccessLink } from "../access/accessLinks";
import { actorLabel, decisionLabel, reasonText } from "../usage/labels";

export function EventAccessLink({ event, kind }: { event: GatewayEvent; kind: "grant" | "session" }) {
  const name = event.payload?.[`matched_${kind}`];
  const namespace = event.payload?.[`matched_${kind}_namespace`];
  return typeof name === "string" && name && typeof namespace === "string" && namespace
    ? <AccessLink kind={kind} name={name} namespace={namespace} />
    : <span>{typeof name === "string" && name ? `${name} (namespace not recorded)` : "Not recorded"}</span>;
}

const payloadString = (event: GatewayEvent, key: string) => {
  const value = event.payload?.[key];
  return typeof value === "string" ? value : "";
};

function Decision({ event }: { event: GatewayEvent }) {
  // Monitor mode lets the call through and records what enforce mode would do.
  const wouldDeny = event.payload?.would_deny === true;
  const denied = decisionTone(event.decision) === "attention";
  const code = wouldDeny ? payloadString(event, "would_deny_reason") : denied ? payloadString(event, "reason") : "";
  const explanation = reasonText(code);
  return <>
    <StatusBadge tone={wouldDeny ? "warning" : decisionTone(event.decision)}>{wouldDeny ? "Would be denied" : decisionLabel(event.decision)}</StatusBadge>
    {code ? <span className="cell-detail">{explanation ? <>{explanation} (<code>{code}</code>)</> : <code>{code}</code>}</span> : null}
  </>;
}

export function GatewayAuditPanel() {
  const [enabled, setEnabled] = useState(false);
  const [deniedOnly, setDeniedOnly] = useState(false);
  const query = useQuery({ queryKey: [ADMIN_QUERY_KEY, "gateway-audit"], queryFn: () => listEvents({ limit: "100" }), enabled });
  const teamsQuery = useTeams(enabled);
  const teamNames = new Map((teamsQuery.data ?? []).map((team) => [team.id, team.name || team.slug]));
  const team = (id: string) => id ? <span title={id}>{actorLabel(id, teamNames)}</span> : "Not recorded";
  const events = query.data ?? [];
  // Monitor-mode "would be denied" calls count: they are what enforce mode would block.
  const denied = events.filter((event) => decisionTone(event.decision) === "attention" || event.payload?.would_deny === true);
  const columns = buildColumns<GatewayEvent>([
    { id: "time", header: "Time", rowHeader: true, sortValue: (event) => Date.parse(event.timestamp ?? "") || 0, cell: (event) => <span title={formatAbsolute(event.timestamp)}>{formatTimestamp(event.timestamp)}</span> },
    { id: "server", header: "Server", sortValue: (event) => event.server ? `${event.namespace || "?"}/${event.server}` : "", cell: (event) => event.server ? `${event.namespace || "?"}/${event.server}` : "Not recorded" },
    { id: "tool", header: "Tool / method", cell: (event) => event.tool_name || String(event.payload?.rpc_method || "—") },
    { id: "decision", header: "Decision", sortValue: (event) => decisionLabel(event.decision), cell: (event) => <Decision event={event} /> },
    { id: "actor", header: "Caller team", cell: (event) => team(event.subject_team_id || payloadString(event, "subject_team_id")) },
    { id: "authority", header: "Server team", cell: (event) => team(event.resource_team_id || payloadString(event, "resource_team_id")) },
    { id: "grant", header: "Matched grant", cell: (event) => <EventAccessLink event={event} kind="grant" /> },
    { id: "session", header: "Matched session", cell: (event) => <EventAccessLink event={event} kind="session" /> },
  ]);
  return <section className="section" aria-label="Gateway decisions">
    <h2 className="section-title">Gateway decisions</h2>
    <p className="section-note">The latest 100 gateway decisions. Use this to see which grant and session allowed or denied each call.</p>
    <Button variant="secondary" busy={enabled && query.isFetching && !query.isPending} onClick={() => { if (enabled) void query.refetch(); else setEnabled(true); }}>{query.data ? "Refresh decisions" : "Load decisions"}</Button>
    {enabled ? query.isPending ? <LoadingState label="Loading gateway decisions…" /> : query.error ? <ErrorState title="Could not load gateway decisions. This does not mean there were none." detail={readableError(query.error, "The gateway decisions request failed. Try again.")} onRetry={() => void query.refetch()} /> : <>
      <div className="gateway-audit-bar">
        <p className="refresh-status" role="status" data-testid="gateway-audit-status">{events.length === 1 ? "1 decision" : `${events.length} decisions`} loaded, {denied.length} denied · updated <time dateTime={new Date(query.dataUpdatedAt).toISOString()}>{new Date(query.dataUpdatedAt).toLocaleTimeString()}</time></p>
        {events.length ? <label className="row-toggle"><input type="checkbox" checked={deniedOnly} onChange={(event) => setDeniedOnly(event.target.checked)} data-testid="gateway-audit-denied-only" /><span>Only denied or would-be-denied calls</span></label> : null}
      </div>
      <DataTable columns={columns} rows={deniedOnly ? denied : events} rowKey={(event) => JSON.stringify(event)} caption="Recent gateway decisions with the grant and session that matched." regionLabel="Gateway decision events" testId="gateway-audit-table" emptyMessage={deniedOnly && events.length ? `None of the ${events.length} loaded decisions was a denial.` : "No gateway decisions yet. They appear after an agent uses a tool through the gateway."} />
    </> : null}
  </section>;
}
