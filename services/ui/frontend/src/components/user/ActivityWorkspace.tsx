import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";

import { TeamMembershipPanel } from "./TeamMembershipPanel";
import { UsageMetrics } from "../usage/UsageMetrics";
import { RecentActivityTable, ServerUsageRanking, ServerUsageTable, ToolUsageTable } from "../usage/UsageTables";
import { Button, ButtonLink } from "../../ui/Button";
import { SelectField } from "../../ui/Field";
import { FilterBar } from "../../ui/FilterBar";
import { PageHeader } from "../../ui/PageHeader";
import { EmptyState, ErrorState, LoadingState } from "../../ui/States";
import { UnauthorizedError } from "../../api/client";
import { listTeams, readUserUsage } from "../../api/userWorkflows";
import type { AuthStatus } from "../../api/types";
import { isTenantUser } from "../../api/types";
import { readableError } from "../../lib/format";

const WINDOW_OPTIONS = [
  { value: "1", label: "Last 24 hours" },
  { value: "7", label: "Last 7 days" },
  { value: "30", label: "Last 30 days" },
  { value: "90", label: "Last 90 days" },
];

type ActivityWorkspaceProps = {
  auth: AuthStatus;
  onSignIn: () => void;
};

export function ActivityWorkspace({ auth, onSignIn }: ActivityWorkspaceProps) {
  const [windowDays, setWindowDays] = useState(7);
  const [server, setServer] = useState("");

  // Activity is the tenant view. Admins use the
  // org-wide Analytics surface instead.
  const enabled = isTenantUser(auth);

  const usageQuery = useQuery({
    queryKey: ["user", "usage", windowDays, server],
    queryFn: () => readUserUsage(windowDays, server || undefined),
    enabled,
    // Changing a filter keeps the filters and the current figures on screen
    // (marked as updating) instead of swapping the page for a skeleton, which
    // also dropped keyboard focus from the filter that was just changed.
    placeholderData: keepPreviousData,
  });

  const teamsQuery = useQuery({
    queryKey: ["user", "teams"],
    queryFn: listTeams,
    enabled,
  });

  // A response filtered to one server no longer lists the others, so the
  // options are remembered from the unfiltered reads instead of collapsing to
  // the single selected server.
  const [knownServers, setKnownServers] = useState<string[]>([]);
  useEffect(() => {
    const names = (usageQuery.data?.servers ?? []).map((row) => row.server).filter(Boolean);
    if (names.length === 0) {
      return;
    }
    setKnownServers((current) => {
      const merged = new Set([...current, ...names]);
      const next = [...merged].sort();
      return next.length === current.length && next.every((name, index) => name === current[index])
        ? current
        : next;
    });
  }, [usageQuery.data]);

  const serverOptions = useMemo(
    () => [
      { value: "", label: "All servers" },
      ...knownServers.map((name) => ({ value: name, label: name })),
    ],
    [knownServers]
  );

  if (!auth.authenticated) {
    return (
      <>
        <PageHeader title="Activity" />
        <EmptyState
          icon="activity"
          title="Sign in to see your activity."
          detail="Activity covers the MCP servers in your namespace and your teams’ namespaces."
          testId="activity-signed-out"
          action={
            <Button variant="primary" icon="login" onClick={onSignIn}>
              Sign in
            </Button>
          }
        />
      </>
    );
  }

  if (!enabled) {
    return (
      <>
        <PageHeader title="Activity" />
        <EmptyState
          icon="activity"
          title="This page is for team members."
          detail="Activity lists requests in a member’s own namespaces. You are signed in as an administrator, so nothing is missing here: requests and decisions for the whole platform are in Administration → Requests."
          testId="activity-admin-hidden"
          action={
            <ButtonLink variant="primary" icon="activity" href="#/admin/requests">
              Open Requests
            </ButtonLink>
          }
        />
      </>
    );
  }

  const labelFor = (days: number) =>
    WINDOW_OPTIONS.find((option) => option.value === String(days))?.label ?? `Last ${days} days`;
  const windowLabel = labelFor(windowDays);
  const updating = usageQuery.isPlaceholderData;

  const header = (
    <PageHeader
      title="Activity"
      description="Requests that agents made to the MCP servers in your own and your teams’ namespaces, and whether the gateway allowed or denied each one."
      actions={
        <Button
          variant="secondary"
          icon="refresh"
          busy={usageQuery.isFetching && !usageQuery.isPending}
          onClick={() => void usageQuery.refetch()}
          data-testid="activity-refresh"
        >
          {usageQuery.isFetching && !usageQuery.isPending ? "Refreshing…" : "Refresh"}
        </Button>
      }
    />
  );

  const membershipSection = (<>
    {teamsQuery.isPending ? (
        <LoadingState label="Loading your teams…" testId="teams-loading" />
      ) : teamsQuery.error instanceof UnauthorizedError ? (
        <ErrorState title="Your session expired." detail="Sign in again to see team memberships." onRetry={onSignIn} retryLabel="Sign in" testId="teams-unauthorized" />
      ) : teamsQuery.error ? (
        <ErrorState
          title="Your team membership could not be loaded."
          detail={readableError(teamsQuery.error, "Could not load your teams. Try again.")}
          onRetry={() => void teamsQuery.refetch()}
          testId="teams-error"
        />
      ) : (
        <TeamMembershipPanel teams={teamsQuery.data ?? []} />
      )}
  </>);

  const filters = (
    <>
      <FilterBar label="Filter activity">
        <SelectField
          label="Server"
          value={server}
          options={serverOptions}
          data-testid="activity-server-filter"
          onChange={(event) => setServer(event.target.value)}
        />
        <SelectField
          label="Time range"
          value={String(windowDays)}
          options={WINDOW_OPTIONS}
          data-testid="activity-window-filter"
          onChange={(event) => setWindowDays(Number(event.target.value))}
        />
      </FilterBar>
      <p className="activity-context" role="status" data-testid="activity-context">
        <span>
          Showing: <strong>{windowLabel}</strong> · <strong>{server || "All servers"}</strong>
          {server ? "" : " in your namespaces"}
        </span>
        <span>
          {usageQuery.isPending || updating
            ? "Updating…"
            : usageQuery.error
              ? "Not loaded"
              : `Updated ${new Date(usageQuery.dataUpdatedAt).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" })}`}
        </span>
      </p>
    </>
  );

  if (usageQuery.isPending) {
    return (
      <>
        {header}
        {filters}
        <LoadingState label="Loading your activity…" testId="activity-loading" />
        {membershipSection}
      </>
    );
  }

  if (usageQuery.error instanceof UnauthorizedError) {
    return (
      <>
        {header}
        <ErrorState
          title="Your session expired."
          detail="Sign in again to see your activity."
          onRetry={onSignIn}
          retryLabel="Sign in"
          testId="activity-unauthorized"
        />
        {membershipSection}
      </>
    );
  }

  if (usageQuery.error) {
    return (
      <>
        {header}
        {filters}
        <ErrorState
          title="Activity is unavailable."
          detail={readableError(usageQuery.error, "Could not load activity. This does not mean there was none. Try again.")}
          onRetry={() => void usageQuery.refetch()}
          testId="activity-error"
        />
        {membershipSection}
      </>
    );
  }

  const usage = usageQuery.data;
  const servers = usage?.servers ?? [];
  const tools = usage?.tools ?? [];
  const recent = usage?.recent ?? [];
  // While a new filter loads, the figures on screen still belong to the
  // previous time range, so they are labelled with the range they cover.
  const shownWindow = labelFor(usage?.window_days ?? windowDays).toLowerCase();
  const scope = server && !updating ? `${server}, ${shownWindow}` : `your namespaces, ${shownWindow}`;
  const nothingYet =
    !!usage && !usage.totals.events && servers.length === 0 && tools.length === 0 && recent.length === 0;

  return (
    <>
      {header}
      {filters}

      <div className={updating ? "activity-results is-updating" : "activity-results"} aria-busy={updating}>
        {usage ? <UsageMetrics totals={usage.totals} scope={scope} /> : null}

        {nothingYet ? (
          <EmptyState
            icon="activity"
            title={`No activity in the ${shownWindow}${server ? ` for ${server}` : ""}`}
            detail={
              <>
                This is expected until an agent is in use: requests appear here after an agent calls a tool on one
                of your servers through the gateway.
                {windowDays < 90 ? " Try a longer time range above, or connect an agent to a server." : " Connect an agent to a server to see its calls."}
              </>
            }
            testId="activity-empty"
            action={
              <ButtonLink variant="secondary" icon="server" href="#/servers">
                Open server catalog
              </ButtonLink>
            }
          />
        ) : (
          <>
            {servers.length > 0 ? (
              <section className="section" aria-labelledby="activity-ranking-title">
                <div className="section-head">
                  <h2 className="section-title" id="activity-ranking-title">
                    Requests by server
                  </h2>
                  <p className="section-note">Totals for the {shownWindow}, not a trend over time.</p>
                </div>
                <ServerUsageRanking rows={servers} />
              </section>
            ) : null}

            <section className="section" aria-labelledby="activity-servers-title">
              <div className="section-head">
                <h2 className="section-title" id="activity-servers-title">
                  Servers
                </h2>
                <p className="section-note">Request counts per server in the {shownWindow}.</p>
              </div>
              <ServerUsageTable rows={servers} />
            </section>

            <section className="section" aria-labelledby="activity-tools-title">
              <div className="section-head">
                <h2 className="section-title" id="activity-tools-title">
                  Tools
                </h2>
                <p className="section-note">Request counts per tool in the {shownWindow}.</p>
              </div>
              <ToolUsageTable rows={tools} />
            </section>

            <section className="section" aria-labelledby="activity-recent-title">
              <div className="section-head">
                <h2 className="section-title" id="activity-recent-title">Recent activity</h2>
                <p className="section-note">
                  The most recent requests. Allowed is a gateway policy decision, not proof the tool succeeded.
                </p>
              </div>
              <RecentActivityTable rows={recent} />
            </section>
          </>
        )}
      </div>

      {membershipSection}
    </>
  );
}
