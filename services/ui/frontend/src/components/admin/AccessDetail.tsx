import { useMemo } from "react";

import type { AccessSelection } from "./AccessControlPanel";
import { expiryText, grantStatus, sessionState, SubjectList } from "./AccessControlPanel";
import { StatusBadge, decisionTone } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { DataTable, buildColumns } from "../../ui/DataTable";
import { PageHeader } from "../../ui/PageHeader";
import { ErrorState, LoadingState } from "../../ui/States";
import { formatAbsolute, formatTimestamp } from "../../lib/format";
import { ForbiddenError } from "../../api/client";
import { useAccessActivity } from "../../hooks/useAdminData";
import type { GatewayEvent, GrantSummary, SessionSummary } from "../../api/types";
import { AuthorizingGrant, revocationLabel } from "../access/accessLinks";
import { GrantToolRules, grantPermissionLines, toolRulesOf } from "../access/grantPermissions";

type AccessDetailProps = {
  selection: AccessSelection;
  onBack: () => void;
  sectionLabel: string;
};

const WEEK_MS = 7 * 24 * 60 * 60 * 1000;

const DECISION_LABELS: Record<string, string> = {
  allow: "Allowed",
  deny: "Denied",
  would_deny: "Would be denied (monitor mode)",
};

// Plain wording for the reason codes emitted by pkg/policy and the gateway. The
// code itself stays on screen; unknown codes are shown without a gloss.
const REASON_GLOSSES: Record<string, string> = {
  allowed: "Passed the policy checks",
  authentication_failed: "The caller could not be authenticated",
  missing_identity: "No human, agent or team identity was presented",
  missing_session: "The server requires a session and none was presented",
  session_not_found: "No matching session was found",
  session_revoked: "The session was revoked",
  session_expired: "The session has expired",
  no_matching_grant: "No grant covers this identity",
  grant_expired: "Every matching grant has expired",
  grant_without_trust: "The grant sets no maximum trust",
  tool_not_granted: "No active grant allows this tool",
  tool_denied: "A grant rule denies this tool",
  trust_too_low: "The tool needs more trust than the grant and session allow",
  side_effect_not_allowed: "The grant does not allow this side effect",
  tool_side_effect_unknown: "The server does not declare this tool's side effect",
  primitive_not_granted: "No grant allows this resource, prompt or skill",
  primitive_denied: "A grant rule denies this resource, prompt or skill",
  policy_unavailable: "The gateway could not load its access policy",
};

function eventToolName(event: GatewayEvent): string {
  const payload = event.payload || {};
  return event.tool_name || (payload.tool_name as string) || (payload.rpc_method as string) || "—";
}

// Defensive checks mirror the server's exact attribution filters. A missing
// namespace must never be filled from the server resource or the selected row.
export function filterGrantActivity(
  events: GatewayEvent[],
  name: string,
  namespace: string,
  now = Date.now()
): GatewayEvent[] {
  const since = now - WEEK_MS;
  return events.filter((event) => {
    const payload = event.payload || {};
    if (payload.matched_grant !== name) {
      return false;
    }
    const eventNamespace =
      payload.matched_grant_namespace as string;
    if (eventNamespace !== namespace) {
      return false;
    }
    const timestamp = Date.parse(event.timestamp || "");
    return !Number.isNaN(timestamp) && timestamp >= since && timestamp <= now;
  });
}

export function filterSessionTimeline(events: GatewayEvent[], namespace: string, name: string): GatewayEvent[] {
  return events.filter((event) => {
    const payload = event.payload || {};
    const eventNamespace =
      payload.matched_session_namespace as string;
    return eventNamespace === namespace && payload.matched_session === name;
  });
}

export function AccessDetail({ selection, onBack, sectionLabel }: AccessDetailProps) {
  const { kind, item } = selection;
  const isGrant = kind === "grant";
  const activityQuery = useAccessActivity(true, kind, item.name, item.namespace);

  const events = activityQuery.data ?? [];
  const rows = isGrant
    ? filterGrantActivity(events, item.name, item.namespace)
    : filterSessionTimeline(events, item.namespace, item.name);

  const columns = useMemo(
    () =>
      buildColumns<GatewayEvent>([
        {
          id: "time",
          header: "Time",
          rowHeader: true,
          sortValue: (event) => Date.parse(event.timestamp || "") || 0,
          cell: (event) => (
            <span title={formatAbsolute(event.timestamp)}>{formatTimestamp(event.timestamp)}</span>
          ),
        },
        { id: "tool", header: "Tool", sortValue: eventToolName, cell: eventToolName },
        {
          id: "decision",
          header: "Decision",
          sortValue: (event) => event.decision || "",
          cell: (event) => (
            <StatusBadge tone={decisionTone(event.decision)}>{DECISION_LABELS[event.decision || ""] || event.decision || "unknown"}</StatusBadge>
          ),
        },
        {
          id: "reason",
          header: "Reason",
          cell: (event) => {
            const reason = (event.payload?.reason as string) || "";
            const gloss = REASON_GLOSSES[reason];
            return <><span className="wrap-anywhere">{reason || "—"}</span>{gloss ? <span className="cell-detail">{gloss}</span> : null}</>;
          },
        },
      ]),
    []
  );

  const session = !isGrant ? item as SessionSummary : null;
  const grant = isGrant ? item as GrantSummary : null;
  const status = grant ? grantStatus(grant) : sessionState(item as SessionSummary);
  const expiresAt = (grant ?? session)?.expires_at;

  return (
    <div data-testid="access-detail">
      <PageHeader
        title={item.name}
        breadcrumb={[
          { label: sectionLabel, onClick: onBack },
          { label: item.name },
        ]}
        description={
          <span className="cell-code" data-testid="access-detail-kicker">
            {item.namespace} · {isGrant ? "Access grant" : "Agent session"}
          </span>
        }
        actions={
          <Button variant="secondary" icon="chevronLeft" onClick={onBack} data-testid="access-detail-back">
            Back to Access control
          </Button>
        }
      />

      <dl className="detail-grid" style={{ marginBottom: "var(--space-6)" }}>
        {isGrant ? <div><dt>Policy mode</dt><dd>{grant?.mode === "monitor" ? "Monitor" : "Enforce"}<span className="cell-detail">{grant?.mode === "monitor" ? "Records calls it would deny; does not block them" : "Blocks calls outside its limits"}</span></dd></div> : null}
        <div>
          <dt>Server</dt>
          <dd>{item.server_ref?.name || "—"}</dd>
        </div>
        <div>
          <dt>Subject</dt>
          <dd><SubjectList subject={item.subject} /></dd>
        </div>
        <div>
          <dt>{isGrant ? "Maximum trust" : "Consented trust"}</dt>
          <dd>{(isGrant ? grant?.max_trust : session?.consented_trust) || "—"}</dd>
        </div>
        {grant ? (
          <div>
            <dt>Allowed side effects</dt>
            <dd>{(grant.allowed_side_effects || []).join(", ") || "—"}</dd>
          </div>
        ) : null}
        <div>
          <dt>Expires</dt>
          <dd title={formatAbsolute(expiresAt)}>{expiryText(expiresAt)}</dd>
        </div>
        <div>
          <dt>Status</dt>
          <dd><StatusBadge tone={status.tone}>{status.label}</StatusBadge>{status.detail && !session?.revoked ? <span className="cell-detail">{status.detail}</span> : null}</dd>
        </div>
      </dl>
      {grant ? (
        <section className="section access-permits-panel" aria-labelledby="grant-permits-title" data-testid="grant-permits">
          <h2 className="section-title" id="grant-permits-title">What this grant permits</h2>
          {status.label !== "Active" ? (
            <p className="notice notice-warning" role="status">
              <span className="notice-body">
                {grant.disabled
                  ? "This grant is disabled, so it permits nothing right now. The limits below apply again if it is enabled."
                  : status.label === "Expired"
                    ? "This grant has expired, so it permits nothing right now. The limits below are what it allowed."
                    : "This grant's expiry cannot be read, so it is not treated as active."}
              </span>
            </p>
          ) : null}
          <ul className="access-permits-list">
            {grantPermissionLines(grant).map((line) => <li key={line}>{line}</li>)}
          </ul>
          {toolRulesOf(grant).length ? <><h3 className="access-permits-subtitle">Tool rules</h3><GrantToolRules grant={grant} /></> : null}
        </section>
      ) : null}
      {session ? <dl className="detail-grid" style={{ marginBottom: "var(--space-6)" }}>
        <div><dt>Authorizing human</dt><dd className="wrap-anywhere">{session.subject?.human_id || "Unknown — no human recorded"}</dd></div>
        <div><dt>Authorizing grant</dt><dd><AuthorizingGrant session={session} /></dd></div>
        {session.revoked ? <><div><dt>Revocation cause</dt><dd>{revocationLabel(session)}</dd></div><div><dt>Revoked at</dt><dd>{session.revoked_at ? formatTimestamp(session.revoked_at) : "Not recorded"}</dd></div></> : null}
      </dl> : null}

      <section className="section">
        <div style={{ marginBottom: "var(--space-3)" }}>
          <h2 className="section-title" id="access-activity-title">
            Gateway decisions
          </h2>
          <p className="section-note">Up to 1,000 matching decisions from the last 7 days. Older or undelivered events are not counted.</p>
        </div>

        {activityQuery.isPending ? (
          <LoadingState
            label={isGrant ? "Loading activity…" : "Loading timeline…"}
            testId="access-activity-loading"
          />
        ) : activityQuery.error instanceof ForbiddenError ? (
          <ErrorState
            title="You do not have permission to view gateway decisions."
            detail="Ask a platform administrator. The grant or session itself is shown above."
            testId="access-activity-forbidden"
          />
        ) : activityQuery.error ? (
          <ErrorState
            title="Could not load activity."
            detail="This does not mean there was none. Try again. If it keeps failing, ask a platform administrator to check the analytics service."
            onRetry={() => void activityQuery.refetch()}
            testId="access-activity-error"
          />
        ) : (
          <>
          <p className="access-decision-breakdown" aria-label="Loaded decision breakdown">{Object.entries(DECISION_LABELS).map(([decision, label]) => `${label} ${rows.filter((row) => row.decision === decision).length}`).join(" · ")}</p>
          <DataTable
            columns={columns}
            rows={rows}
            rowKey={(event) => JSON.stringify(event)}
            caption="Gateway decisions recorded against this access record."
            regionLabel="Gateway decisions"
            testId="access-activity-table"
            emptyMessage={isGrant ? "No decisions yet. They appear after an agent calls a tool under this grant." : "No decisions yet. They appear after an agent calls a tool in this session."}
          />
          </>
        )}
      </section>
    </div>
  );
}
