import { useQuery } from "@tanstack/react-query";
import { readOverviewDirectory, readOverviewServers } from "../../api/workspace";
import { readOperations } from "../../api/admin";
import { useAdminReload, useComponents } from "../../hooks/useAdminData";
import type { AuditLogEntry } from "../../api/types";
import { formatAbsolute, formatTimestamp } from "../../lib/format";
import { AsyncSection, RefreshStatus } from "./AsyncSection";
import { PlatformHealthPanel, componentReady } from "./PlatformHealthPanel";
import { StatusBadge, outcomeTone } from "../../ui/Badge";
import { Button, ButtonLink } from "../../ui/Button";
import { MetricGrid } from "../../ui/MetricCard";
import { PageHeader } from "../../ui/PageHeader";
import { Icon, type IconName } from "../../ui/Icon";

// The audit identity carries its sign-in method as a prefix; the full value
// stays available on hover.
function actorName(entry: AuditLogEntry): string {
  return entry.auth_identity?.replace(/^(password|platform_jwt):/, "") || entry.user_id || "";
}

// A tile without a number says why. The value itself stays a dash so it is
// never read as zero.
function countHint(query: { isPending: boolean; isError: boolean }): string | undefined {
  if (query.isError) return "Count unavailable";
  return query.isPending ? "Loading…" : undefined;
}

function list(parts: string[]): string {
  return parts.length > 1 ? `${parts.slice(0, -1).join(", ")} and ${parts[parts.length - 1]}` : parts[0] ?? "";
}

// In-page jump that leaves the hash route alone.
function jumpTo(id: string) {
  const target = document.getElementById(id);
  if (!target) return;
  target.setAttribute("tabindex", "-1");
  target.scrollIntoView?.({ block: "start" });
  target.focus({ preventScroll: true });
}

type Verdict = { tone: "info" | "success" | "warning"; icon: IconName; text: string; jumps: { id: string; label: string }[] };

export function PlatformOverview({ onSignIn }: { onSignIn: () => void }) {
  const directory = useQuery({ queryKey: ["admin", "overview", "directory"], queryFn: readOverviewDirectory });
  const servers = useQuery({ queryKey: ["admin", "overview", "servers"], queryFn: readOverviewServers });
  const operations = useQuery({ queryKey: ["admin", "overview", "audit"], queryFn: () => readOperations({ limit: "8" }) });
  // Same cached read the health panel below uses; here it feeds the verdict.
  const components = useComponents(true);
  const reload = useAdminReload();
  const totals = directory.isError ? undefined : directory.data;
  const fleet = servers.isError ? undefined : servers.data;
  const directoryHint = countHint(directory);

  const reads = [directory, servers, operations, components];
  const loadedAt = reads.map((read) => read.dataUpdatedAt).filter((at) => at > 0);
  // The oldest successful read, so the time never overstates freshness.
  const updatedAt = loadedAt.length ? Math.min(...loadedAt) : undefined;

  const failures = fleet?.failures ?? [];
  const serverTotal = fleet?.servers ?? 0;
  const componentList = components.isError ? undefined : components.data;
  const notReady = componentList ? componentList.filter((component) => !componentReady(component)).length : 0;

  // One line that answers "is anything wrong?" before the detail sections.
  const problems: string[] = [];
  const jumps: Verdict["jumps"] = [];
  if (failures.length > 0) {
    problems.push(`${failures.length} ${failures.length === 1 ? "server is" : "servers are"} reporting a deployment issue`);
    jumps.push({ id: "overview-deployments-title", label: "Go to deployment issues" });
  }
  if (notReady > 0) {
    problems.push(`${notReady} platform ${notReady === 1 ? "component needs" : "components need"} attention`);
    jumps.push({ id: "overview-health-title", label: "Go to platform health" });
  }
  const unchecked = [servers.isError ? "server health" : "", components.isError ? "platform health" : ""].filter(Boolean);
  const couldNotCheck = unchecked.length ? `Could not check ${list(unchecked)}.` : "";
  let verdict: Verdict;
  if (problems.length > 0) {
    verdict = { tone: "warning", icon: "alert", text: `Needs attention: ${list(problems)}.${couldNotCheck ? ` ${couldNotCheck}` : ""}`, jumps };
  } else if (couldNotCheck) {
    verdict = { tone: "warning", icon: "alert", text: `${couldNotCheck} The sections below say why.`, jumps };
  } else if (servers.isPending || components.isPending) {
    verdict = { tone: "info", icon: "clock", text: "Checking deployments and platform health…", jumps };
  } else if (!componentList?.length) {
    verdict = { tone: "info", icon: "check", text: "No deployment issues. No platform components were reported.", jumps };
  } else {
    verdict = {
      tone: "success",
      icon: "check",
      text: componentList.length === 1 ? "No deployment issues, and the 1 platform component is ready." : `No deployment issues, and all ${componentList.length} platform components are ready.`,
      jumps,
    };
  }

  return <div className="platform-overview">
    <PageHeader title="Platform overview" breadcrumb={[{ label: "Administration" }, { label: "Platform overview" }]}
      description="Resources, deployment issues, and service health across the platform."
      actions={<>
        <RefreshStatus refreshing={reads.some((read) => read.isFetching)} updatedAt={updatedAt} incomplete={reads.some((read) => read.isError)} testId="platform-refresh-status" />
        <Button variant="secondary" icon="refresh" onClick={reload} busy={reads.some((read) => read.isFetching)} data-testid="platform-refresh">Refresh</Button>
      </>} />
    <div className={`notice notice-${verdict.tone} overview-status`} role="status" data-testid="overview-status">
      <Icon name={verdict.icon} />
      <span className="notice-body">{verdict.text}</span>
      {verdict.jumps.length ? <span className="overview-status-jumps">{verdict.jumps.map((jump) =>
        <button key={jump.id} type="button" className="link-button" onClick={() => jumpTo(jump.id)}>{jump.label}</button>)}</span> : null}
    </div>
    <section className="section" aria-labelledby="overview-resources-title">
      <div className="overview-section-head"><div><h2 id="overview-resources-title">Platform resources</h2><p className="section-note">Platform-wide totals. Your memberships are in <a href="#/workspace">My workspace</a>.</p></div></div>
      <MetricGrid label="Platform-wide totals" metrics={[
        { label: "Teams", value: totals?.teams, icon: "users", hint: directoryHint },
        { label: "Users", value: totals?.users, icon: "user", hint: directoryHint },
        { label: "Agent identities", value: totals?.agents, icon: "shield", hint: directoryHint },
        { label: "Active sessions", value: totals?.active_sessions, icon: "key", hint: directoryHint },
        { label: "Servers", value: fleet?.servers, icon: "server", hint: countHint(servers) },
      ]} />
      <AsyncSection query={directory} loadingLabel="Loading directory totals…" errorTitle="Directory totals are unavailable." onRetry={() => void directory.refetch()} onSignIn={onSignIn} testId="overview-directory" loadingVariant="inline">
        <div className="inline-actions">
          <ButtonLink size="sm" href="#/admin/teams">Manage teams</ButtonLink>
          <ButtonLink size="sm" href="#/agents">Manage agents</ButtonLink>
          <ButtonLink size="sm" href="#/access">Manage access</ButtonLink>
          <ButtonLink size="sm" href="#/servers">Open servers</ButtonLink>
        </div>
      </AsyncSection>
      <details className="overview-count-details"><summary>What these totals include</summary><p>Non-deleted teams and users, and all agents of current teams. Active sessions exclude revoked, expired, retired-server and inactive-agent sessions.</p></details>
    </section>
    <section className="section" aria-labelledby="overview-deployments-title">
      <h2 id="overview-deployments-title">Deployment issues</h2>
      <p className="section-note">Servers reported as Error, Failed or Degraded. Select one to see its events and logs.</p>
      <AsyncSection query={servers} loadingLabel="Checking server health…" errorTitle="Server totals and deployment issues are unavailable." onRetry={() => void servers.refetch()} onSignIn={onSignIn} testId="overview-servers" loadingVariant="inline">
        {failures.length ? <>
          <p className="overview-issue-count" data-testid="overview-servers-count"><strong>{failures.length} of {serverTotal} {serverTotal === 1 ? "server" : "servers"} {failures.length === 1 ? "needs" : "need"} attention</strong></p>
          <ul className="overview-issue-list">{failures.map(item => <li key={`${item.namespace}/${item.name}`}>
            <div><Icon name="alert" /><a href={`#/servers?namespace=${encodeURIComponent(item.namespace)}&server=${encodeURIComponent(`${item.namespace}/${item.name}`)}`}>{item.namespace}/{item.name}</a></div>
            <StatusBadge tone="attention">{item.status || "Unknown"}</StatusBadge>
          </li>)}</ul>
        </> : <p className="overview-clear" data-testid="overview-servers-clear"><Icon name="check" /><span><strong>No deployment issues.</strong>{" "}
          {serverTotal === 0 ? "No servers are deployed yet." : serverTotal === 1 ? "The 1 server is not reporting Error, Failed or Degraded." : `None of the ${serverTotal.toLocaleString()} servers is reporting Error, Failed or Degraded.`}</span></p>}
      </AsyncSection>
    </section>
    <section className="section" aria-labelledby="overview-health-title"><PlatformHealthPanel onSignIn={onSignIn} /></section>
    <section className="section" aria-labelledby="overview-audit-title">
      <div className="overview-section-head"><div><h2 id="overview-audit-title">Recent activity</h2><p className="section-note">The latest eight audit entries across the platform, with who did each one.</p></div><ButtonLink size="sm" href="#/admin/operations">View audit trail</ButtonLink></div>
      <AsyncSection query={operations} loadingLabel="Loading recent activity…" errorTitle="Could not load recent activity. This does not mean there was none." onRetry={() => void operations.refetch()} onSignIn={onSignIn} testId="overview-audit">
        {operations.data?.audit_logs.length ? <ul className="overview-audit-list">{operations.data.audit_logs.slice(0, 8).map((item, index) => <li key={`${item.created_at}:${index}`}>
          <div><strong>{item.action}</strong><span>{item.resource}</span><span title={item.auth_identity || item.user_id || undefined}>{actorName(item) ? `by ${actorName(item)}` : "actor not recorded"}</span></div>
          <time dateTime={item.created_at} title={formatAbsolute(item.created_at)}>{formatTimestamp(item.created_at)}</time>
          <StatusBadge tone={outcomeTone(item.status)}>{item.status || "Unknown"}</StatusBadge>
        </li>)}</ul> : <p className="section-note">No activity yet. Changes made on the platform are listed here.</p>}
      </AsyncSection>
    </section>
  </div>;
}
