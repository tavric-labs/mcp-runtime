import { useMemo, useState } from "react";

import { AsyncSection, RefreshStatus } from "./AsyncSection";
import { traceExploreURL } from "./UsageAnalyticsPanel";
import { StatusBadge, outcomeTone } from "../../ui/Badge";
import { Button, ButtonLink } from "../../ui/Button";
import { Icon } from "../../ui/Icon";
import { DataTable, buildColumns } from "../../ui/DataTable";
import { CopyButton } from "../../ui/CopyButton";
import { DetailSheet } from "../../ui/DetailSheet";
import { TextField } from "../../ui/Field";
import { FilterBar, FilterSummary, type FilterChip } from "../../ui/FilterBar";
import { MetricGrid } from "../../ui/MetricCard";
import { PageHeader } from "../../ui/PageHeader";
import { TabPanel, Tabs } from "../../ui/Tabs";
import { formatAbsolute, formatTimestamp } from "../../lib/format";
import { OPERATIONS_LIMIT, useAdminReload, useOperations } from "../../hooks/useAdminData";
import type { AuditLogEntry, ImageActivity, UserActivity } from "../../api/types";

type OperationsPanelProps = {
  onSignIn: () => void;
};

type OperationsTab = "users" | "audit" | "images";

const WINDOW_NOTE = `Most recent, up to ${OPERATIONS_LIMIT}`;
const PAGE_NOTE = `(most recent, up to ${OPERATIONS_LIMIT})`;

function plural(count: number, one: string, many: string): string {
  return `${count} ${count === 1 ? one : many}`;
}

function failed(status: string | undefined): boolean {
  return outcomeTone(status) === "attention";
}

// Client-side narrowing of the rows already loaded; it never changes the request.
function FailedOnlyToggle({ label, checked, onChange, testId }: { label: string; checked: boolean; onChange: (next: boolean) => void; testId: string }) {
  return (
    <label className="row-toggle">
      <input type="checkbox" checked={checked} onChange={(event) => onChange(event.target.checked)} data-testid={testId} />
      <span>{label}</span>
    </label>
  );
}

// Opens the trace in Grafana's Tempo view. Entries recorded without a valid
// trace id (older rows, or requests with no span context) show a dash.
function TraceLink({ traceId, showId = false }: { traceId?: string; showId?: boolean }) {
  const url = traceId ? traceExploreURL(traceId) : undefined;
  if (!url) return <span title="No trace was recorded for this entry">—</span>;
  return (
    <ButtonLink variant="ghost" size="sm" href={url} target="_blank" rel="noreferrer" trailingIcon="external" data-testid="audit-trace-link" title={traceId}>
      {showId ? <span className="cell-code wrap-anywhere">{traceId}</span> : "Open trace"}
    </ButtonLink>
  );
}

export function OperationsPanel({ onSignIn }: OperationsPanelProps) {
  const [tab, setTab] = useState<OperationsTab>("users");
  const [draft, setDraft] = useState({ user: "", since: "", until: "" });
  const [applied, setApplied] = useState({ user: "", since: "", until: "" });
  const [inspected, setInspected] = useState<AuditLogEntry | null>(null);
  const [failedOnly, setFailedOnly] = useState(false);
  const [rangeError, setRangeError] = useState("");
  const reload = useAdminReload();

  const operationsQuery = useOperations(true, applied);
  const operations = operationsQuery.data;
  const users = operations?.users ?? [];
  const audit = operations?.audit_logs ?? [];
  const images = operations?.images ?? [];
  const failedAudit = audit.filter((entry) => failed(entry.status));
  const failedImages = images.filter((image) => failed(image.status));
  const failingUsers = users.filter((user) => (user.failed_action_count ?? 0) > 0);
  // A tile without a value says why, so a dash is never read as zero.
  const unknownHint = operations ? undefined : operationsQuery.isError ? "Unavailable" : "Loading…";
  const loadedSummary = operations
    ? `${plural(users.length, "user", "users")} · ${plural(audit.length, "audit entry", "audit entries")} · ${plural(images.length, "image event", "image events")} loaded`
    : operationsQuery.isError
      ? "Users, audit entries and image events could not be loaded."
      : "Loading users, audit entries and image events…";
  const attention = [
    failedAudit.length ? plural(failedAudit.length, "failed audit entry", "failed audit entries") : "",
    failedImages.length ? plural(failedImages.length, "failed image event", "failed image events") : "",
    failingUsers.length ? plural(failingUsers.length, "user with failed actions", "users with failed actions") : "",
  ].filter(Boolean);
  const filtered = Boolean(applied.user || applied.since || applied.until);

  const userColumns = useMemo(
    () =>
      buildColumns<UserActivity>([
        {
          id: "email",
          header: "User",
          rowHeader: true,
          sortValue: (user) => user.email,
          cell: (user) => (
            <>
              {user.email}
              <span className="cell-detail">{user.role || "no role"}</span>
              {user.id ? (
                <span className="copy-row">
                  <span className="cell-detail">User ID</span>
                  <span className="copy-value" title={user.id}>{user.id}</span>
                  <CopyButton value={user.id} label={`Copy the user ID for ${user.email}`} />
                </span>
              ) : null}
            </>
          ),
        },
        {
          id: "namespace",
          header: "Namespace",
          sortValue: (user) => user.namespace || "",
          cell: (user) => user.namespace || "—",
        },
        { id: "logins", header: "Logins", numeric: true, sortValue: (user) => user.login_count ?? 0, cell: (user) => String(user.login_count ?? 0) },
        {
          id: "failures",
          header: "Failed actions",
          numeric: true,
          sortValue: (user) => user.failed_action_count ?? 0,
          cell: (user) =>
            (user.failed_action_count ?? 0) > 0 ? (
              <StatusBadge tone="warning">{String(user.failed_action_count)}</StatusBadge>
            ) : (
              "0"
            ),
        },
        { id: "keys", header: "API keys", numeric: true, sortValue: (user) => user.api_keys ?? 0, cell: (user) => String(user.api_keys ?? 0) },
        {
          id: "last",
          header: "Last activity",
          sortValue: (user) => Date.parse(user.last_activity_at || "") || 0,
          cell: (user) => (
            <span title={formatAbsolute(user.last_activity_at)}>{formatTimestamp(user.last_activity_at)}</span>
          ),
        },
      ]),
    []
  );

  const auditColumns = useMemo(
    () =>
      buildColumns<AuditLogEntry>([
        {
          id: "time",
          header: "Time",
          rowHeader: true,
          sortValue: (entry) => Date.parse(entry.created_at || "") || 0,
          cell: (entry) => (
            <span title={formatAbsolute(entry.created_at)}>{formatTimestamp(entry.created_at)}</span>
          ),
        },
        { id: "action", header: "Action", sortValue: (entry) => entry.action || "", cell: (entry) => entry.action || "—" },
        {
          id: "resource",
          header: "Resource",
          sortValue: (entry) => entry.resource || "",
          cell: (entry) => <span className="cell-code wrap-anywhere">{entry.resource || "—"}</span>,
        },
        {
          id: "identity",
          header: "Identity",
          sortValue: (entry) => entry.auth_identity || entry.user_id || "",
          cell: (entry) => entry.auth_identity || entry.user_id || "—",
        },
        {
          id: "status",
          header: "Status",
          sortValue: (entry) => entry.status || "",
          cell: (entry) => <StatusBadge tone={outcomeTone(entry.status)}>{entry.status || "Unknown"}</StatusBadge>,
        },
        {
          id: "trace",
          header: "Trace",
          cell: (entry) => <TraceLink traceId={entry.trace_id} />,
        },
        {
          id: "details",
          header: "Details",
          cell: (entry) => (
            <Button variant="ghost" size="sm" data-testid="audit-inspect" onClick={() => setInspected(entry)}>
              Inspect
            </Button>
          ),
        },
      ]),
    []
  );

  const imageColumns = useMemo(
    () =>
      buildColumns<ImageActivity>([
        {
          id: "image",
          header: "Image",
          rowHeader: true,
          sortValue: (image) => image.image_ref,
          cell: (image) => <span className="cell-code wrap-anywhere">{image.image_ref}</span>,
        },
        { id: "server", header: "Server", sortValue: (image) => image.server_name || "", cell: (image) => image.server_name || "—" },
        { id: "namespace", header: "Namespace", sortValue: (image) => image.namespace || "", cell: (image) => image.namespace || "—" },
        { id: "email", header: "By", sortValue: (image) => image.email || "", cell: (image) => image.email || "—" },
        { id: "action", header: "Action", sortValue: (image) => image.action || "", cell: (image) => image.action || "—" },
        {
          id: "status",
          header: "Status",
          sortValue: (image) => image.status || "",
          cell: (image) => <StatusBadge tone={outcomeTone(image.status)}>{image.status || "Unknown"}</StatusBadge>,
        },
        {
          id: "time",
          header: "When",
          sortValue: (image) => Date.parse(image.created_at || "") || 0,
          cell: (image) => (
            <span title={formatAbsolute(image.created_at)}>{formatTimestamp(image.created_at)}</span>
          ),
        },
      ]),
    []
  );

  function apply() {
    // ISO dates compare correctly as text.
    if (draft.since && draft.until && draft.until < draft.since) {
      setRangeError("To must be on or after From.");
      return;
    }
    setRangeError("");
    setApplied({ user: draft.user.trim(), since: draft.since, until: draft.until });
  }

  const chips: FilterChip[] = [];
  if (applied.user) {
    chips.push({
      id: "user",
      label: "User",
      value: applied.user,
      onRemove: () => {
        setDraft((current) => ({ ...current, user: "" }));
        setApplied((current) => ({ ...current, user: "" }));
      },
    });
  }
  if (applied.since) {
    chips.push({
      id: "since",
      label: "From",
      value: applied.since,
      onRemove: () => {
        setDraft((current) => ({ ...current, since: "" }));
        setApplied((current) => ({ ...current, since: "" }));
      },
    });
  }
  if (applied.until) {
    chips.push({
      id: "until",
      label: "To",
      value: applied.until,
      onRemove: () => {
        setDraft((current) => ({ ...current, until: "" }));
        setApplied((current) => ({ ...current, until: "" }));
      },
    });
  }

  return (
    <>
      <PageHeader
        title="Operations"
        breadcrumb={[{ label: "Administration" }, { label: "Operations" }]}
        description="Users, the audit log of actions, and image publishes. Filter by email or date."
        actions={
          <>
            <RefreshStatus refreshing={operationsQuery.isFetching} updatedAt={operationsQuery.dataUpdatedAt} incomplete={operationsQuery.isError} testId="operations-refresh-status" />
            <Button variant="secondary" icon="refresh" onClick={reload} busy={operationsQuery.isFetching} data-testid="operations-refresh">
              Refresh
            </Button>
          </>
        }
      />

      <MetricGrid
        label="Operations summary"
        testId="operations-stats"
        metrics={[
          { label: "Users", value: operations ? users.length : undefined, icon: "users", hint: unknownHint },
          { label: "Audit entries", value: operations ? audit.length : undefined, icon: "clock", hint: unknownHint ?? WINDOW_NOTE },
          { label: "Image events", value: operations ? images.length : undefined, icon: "inbox", hint: unknownHint ?? WINDOW_NOTE },
        ]}
      />

      <FilterBar label="Filter operations" onSubmit={apply}>
        <TextField
          label="User"
          type="search"
          fieldClassName="grow"
          leadingIcon
          placeholder="Email address"
          value={draft.user}
          data-testid="operations-user-filter"
          onChange={(event) => setDraft({ ...draft, user: event.target.value })}
        />
        <TextField
          label="From"
          type="date"
          value={draft.since}
          data-testid="operations-since"
          onChange={(event) => { setRangeError(""); setDraft({ ...draft, since: event.target.value }); }}
        />
        <TextField
          label="To"
          type="date"
          value={draft.until}
          data-testid="operations-until"
          error={rangeError || undefined}
          announceError
          onChange={(event) => { setRangeError(""); setDraft({ ...draft, until: event.target.value }); }}
        />
        <Button type="submit" variant="primary" data-testid="operations-apply">
          Apply
        </Button>
      </FilterBar>

      <FilterSummary
        chips={chips}
        count={loadedSummary}
        onClear={() => {
          setRangeError("");
          setDraft({ user: "", since: "", until: "" });
          setApplied({ user: "", since: "", until: "" });
        }}
        testId="operations-summary"
      />

      <AsyncSection
        query={operationsQuery}
        loadingLabel="Loading platform operations…"
        errorTitle="Platform operations could not be loaded."
        onRetry={reload}
        onSignIn={onSignIn}
        testId="operations"
      >
        <>
          {attention.length ? (
            <div className="notice notice-warning operations-attention" data-testid="operations-attention">
              <Icon name="alert" />
              <div className="notice-body">
                <p><strong>Needs attention:</strong> {attention.join(", ")}{filtered ? " in the filtered results." : " in the loaded results."}</p>
                <div className="operations-attention-actions">
                  {failedAudit.length ? <Button size="sm" onClick={() => { setFailedOnly(true); setTab("audit"); }}>Show failed audit entries</Button> : null}
                  {failedImages.length ? <Button size="sm" onClick={() => { setFailedOnly(true); setTab("images"); }}>Show failed image events</Button> : null}
                  {failingUsers.length ? <Button size="sm" onClick={() => { setFailedOnly(true); setTab("users"); }}>Show users with failed actions</Button> : null}
                </div>
              </div>
            </div>
          ) : users.length + audit.length + images.length > 0 ? (
            <p className="notice notice-success operations-attention" data-testid="operations-attention">
              <Icon name="check" />
              <span className="notice-body">No failed actions in the loaded users, audit entries and image events.</span>
            </p>
          ) : null}
          <Tabs
          label="Operations sections"
            active={tab}
            onSelect={setTab}
            testIdPrefix="operations-tab"
            items={[
              { id: "users", label: "Users", count: users.length },
              { id: "audit", label: "Audit trail", count: audit.length },
              { id: "images", label: "Image activity", count: images.length },
            ]}
          />

          {tab === "users" ? (
            <TabPanel id="users">
              <FailedOnlyToggle label="Only users with failed actions" checked={failedOnly} onChange={setFailedOnly} testId="operations-users-failed-only" />
              <DataTable
                columns={userColumns}
                rows={failedOnly ? failingUsers : users}
                rowKey={(user) => user.id || user.email}
                caption="Platform users with role, namespace, login counts, and last activity."
                regionLabel="Platform users"
                testId="operations-users-table"
                emptyMessage={failedOnly && users.length ? `None of the ${plural(users.length, "loaded user has", "loaded users have")} failed actions.` : chips.length ? "No users match these filters. Clear filters to see all." : "No users yet."}
                pageNote={PAGE_NOTE}
              />
            </TabPanel>
          ) : tab === "audit" ? (
            <TabPanel id="audit">
              <FailedOnlyToggle label="Only failed entries" checked={failedOnly} onChange={setFailedOnly} testId="operations-audit-failed-only" />
              <DataTable
                columns={auditColumns}
                rows={failedOnly ? failedAudit : audit}
                rowKey={(entry) =>
                  `${entry.created_at || ""}-${entry.action}-${entry.resource}-${entry.user_id || ""}`
                }
                caption="Platform audit entries with action, resource, identity, and status."
                regionLabel="Audit trail"
                testId="operations-audit-table"
                emptyMessage={failedOnly && audit.length ? `None of the ${plural(audit.length, "loaded audit entry", "loaded audit entries")} failed.` : chips.length ? "No audit entries match these filters. Clear filters to see all." : "No audit entries yet."}
                pageNote={PAGE_NOTE}
              />
            </TabPanel>
          ) : (
            <TabPanel id="images">
              <FailedOnlyToggle label="Only failed events" checked={failedOnly} onChange={setFailedOnly} testId="operations-images-failed-only" />
              <DataTable
                columns={imageColumns}
                rows={failedOnly ? failedImages : images}
                rowKey={(image) => `${image.created_at || ""}-${image.image_ref}-${image.action}`}
                caption="Image publish and deployment activity with the user and resulting status."
                regionLabel="Image activity"
                testId="operations-images-table"
                emptyMessage={failedOnly && images.length ? `None of the ${plural(images.length, "loaded image event", "loaded image events")} failed.` : chips.length ? "No image activity matches these filters. Clear filters to see all." : "No image activity yet. Publishing an image records it here."}
                pageNote={PAGE_NOTE}
              />
            </TabPanel>
          )}
        </>
      </AsyncSection>

      {inspected ? (
        <DetailSheet
          title={inspected.action || "Audit entry"}
          eyebrow={formatTimestamp(inspected.created_at)}
          onClose={() => setInspected(null)}
          testId="audit-detail"
          closeTestId="audit-detail-close"
        >
          <dl className="detail-rows">
            <div>
              <dt>Resource</dt>
              <dd className="cell-code">{inspected.resource || "—"}</dd>
            </div>
            <div>
              <dt>Namespace</dt>
              <dd>{inspected.namespace || "—"}</dd>
            </div>
            <div>
              <dt>Status</dt>
              <dd>
                <StatusBadge tone={outcomeTone(inspected.status)}>{inspected.status || "Unknown"}</StatusBadge>
              </dd>
            </div>
            <div>
              <dt>Identity</dt>
              <dd>{inspected.auth_identity || inspected.user_id || "—"}</dd>
            </div>
            <div>
              <dt>Source</dt>
              <dd>{inspected.source || "—"}</dd>
            </div>
            <div>
              <dt>Actor IP</dt>
              <dd>{inspected.actor_ip || "—"}</dd>
            </div>
            <div>
              <dt>Server</dt>
              <dd>{inspected.server_name || "—"}</dd>
            </div>
            <div>
              <dt>Image</dt>
              <dd className="cell-code">{inspected.image_ref || "—"}</dd>
            </div>
            <div>
              <dt>Trace</dt>
              <dd>
                <TraceLink traceId={inspected.trace_id} showId />
              </dd>
            </div>
            <div>
              <dt>Request ID</dt>
              <dd className="cell-code wrap-anywhere">{inspected.request_id || "—"}</dd>
            </div>
            <div>
              <dt>Recorded at</dt>
              <dd>{formatAbsolute(inspected.created_at)}</dd>
            </div>
            <div>
              <dt>Message</dt>
              <dd className="wrap-anywhere">{inspected.message || "—"}</dd>
            </div>
          </dl>
        </DetailSheet>
      ) : null}
    </>
  );
}
