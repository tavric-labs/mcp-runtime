import { useId, useMemo, useState, type KeyboardEvent } from "react";
import { useQuery } from "@tanstack/react-query";

import { StatusBadge, riskTone } from "../../ui/Badge";
import { Button, ButtonLink } from "../../ui/Button";
import { CopyButton } from "../../ui/CopyButton";
import { DetailSheet } from "../../ui/DetailSheet";
import { formatAbsolute, formatAge } from "../../lib/format";
import { serverInstallLinks } from "../../lib/client-install";
import {
  clientConnectSnippet,
  serverAuthInfo,
  isServerReady,
  serverPromptDetails,
  serverResourceDetails,
  serverTaskDetails,
  toolKey,
  type InventoryDetail,
  type ServerSummary,
  type ToolRow,
} from "../../api/types";
import { getRuntimeServer, getServerObservabilityMetrics, listServerEvents, listServerLogs } from "../../api/catalog";

type ServerDetailProps = {
  server: ServerSummary;
  tools: ToolRow[];
  onClose: () => void;
  onShowTools: () => void;
  onSelectTool: (key: string) => void;
  selectedInventory?: string;
};

function parseLogTimestamp(value: string): Date | undefined {
  const milliseconds = Number(value) / 1_000_000;
  if (!Number.isFinite(milliseconds)) return undefined;
  const date = new Date(milliseconds);
  return Number.isNaN(date.getTime()) ? undefined : date;
}

function InventoryGroup({ title, items, selectedInventory }: { title: string; items: InventoryDetail[]; selectedInventory?: string }) {
  if (items.length === 0) return null;

  return (
    <section className="protocol-group" aria-label={title}>
      <h3 className="protocol-group-title">{title} <span>{items.length}</span></h3>
      <div className="protocol-items">
        {items.map((item) => (
          <details key={item.name} className="protocol-item" data-testid="server-detail-inventory-item" open={selectedInventory === `${title}:${item.name}` || undefined}>
            <summary>
              <span className="protocol-item-heading">
                <span className="protocol-item-name">{item.name}</span>
                <span className="protocol-item-description">{item.description || "No description published"}</span>
              </span>
              <span className="protocol-item-cue">Details</span>
            </summary>
            <div className="protocol-item-body">
              <p><strong>Source:</strong> {item.source === "both" ? "Server metadata and latest probe" : item.source === "live" ? "Latest probe" : "Server metadata"}</p>
              {item.uri ? <p><strong>URI:</strong> <code>{item.uri}</code></p> : null}
              {item.mimeType ? <p><strong>Media type:</strong> {item.mimeType}</p> : null}
              {item.arguments?.length ? (
                <div>
                  <strong>Arguments</strong>
                  <ul className="protocol-item-arguments">
                    {item.arguments.map((argument) => (
                      <li key={argument.name}>
                        <code>{argument.name}</code>{argument.required ? " (required)" : ""}
                        {argument.description ? <span> — {argument.description}</span> : null}
                      </li>
                    ))}
                  </ul>
                </div>
              ) : null}
              {item.labels && Object.keys(item.labels).length ? (
                <div>
                  <strong>Labels</strong>
                  <div className="protocol-item-labels">
                    {Object.entries(item.labels).map(([key, value]) => (
                      <span key={key}>{key}: {value}</span>
                    ))}
                  </div>
                </div>
              ) : null}
            </div>
          </details>
        ))}
      </div>
    </section>
  );
}

function plural(count: number, noun: string): string {
  return `${count} ${noun}${count === 1 ? "" : "s"}`;
}

function decisionLabel(decision: string | undefined): string {
  if (decision === "allow") return "Allowed";
  if (decision === "deny") return "Denied";
  return decision || "Not reported";
}

// A timestamp a person can place: the local time plus how long ago it was.
function whenLabel(value: string | undefined): string {
  if (!value) return "time not recorded";
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime())) return value;
  const age = formatAge(value);
  return age ? `${parsed.toLocaleString()} (${age} ago)` : parsed.toLocaleString();
}

// The runtime reports machine values; the inspector shows words.
const CONNECTION_LABELS: Record<string, string> = { ready: "Ready", not_ready: "Not ready" };
const AUTH_SOURCE_LABELS: Record<string, string> = { oauth: "OAuth", header: "Header credentials", none: "None declared" };

// A failed read says nothing about the data, and offers the retry in place.
function LoadFailure({ message, onRetry }: { message: string; onRetry: () => void }) {
  return (
    <p className="section-note">
      {message} This does not mean there is no data.{" "}
      <Button variant="ghost" size="sm" onClick={onRetry}>Try again</Button>
    </p>
  );
}

export function ServerDetail({ server, tools, onClose, onShowTools, onSelectTool, selectedInventory }: ServerDetailProps) {
  const [configTab, setConfigTab] = useState<"claude" | "cursor" | "vscode" | "raw">("claude");
  const ready = isServerReady(server);
  const auth = serverAuthInfo(server);
  const prompts = serverPromptDetails(server);
  const resources = serverResourceDetails(server);
  const tasks = serverTaskDetails(server);
  const extensionIds = Object.keys(server.live_inventory?.extensions ?? {}).sort();
  const installLinks = useMemo(() => serverInstallLinks(server), [server]);

  // The runtime hands back a complete MCP client config for this server. It is
  // shown in full and selectable, so it is usable even if the clipboard is
  // blocked.
  const connectConfig = useMemo(
    () =>
      server.access_json && Object.keys(server.access_json).length
        ? JSON.stringify(server.access_json, null, 2)
        : "",
    [server.access_json]
  );

  // Prefer the catalog rows (they carry drift and the resolved risk); fall back
  // to the declared tools on the server record when the catalog read is scoped
  // elsewhere.
  const toolRows = useMemo(() => {
    if (tools.length > 0) {
      return tools.map((tool) => ({
        key: toolKey(tool),
        name: tool.tool_name,
        description: tool.description,
        trust: tool.required_trust,
        sideEffect: tool.side_effect,
        risk: tool.risk_level,
        selectable: true,
      }));
    }
    return (server.tools || []).map((tool) => ({
      key: `${server.namespace}/${server.name}/${tool.name || ""}`,
      name: tool.name || "—",
      description: tool.description,
      trust: tool.required_trust,
      sideEffect: tool.side_effect,
      risk: tool.risk_level,
      selectable: false,
    }));
  }, [tools, server]);

  const hasCatalogRows = tools.length > 0;

  const eventsQuery = useQuery({
    queryKey: ["server-events", server.namespace, server.name],
    queryFn: () => listServerEvents(server.namespace, server.name),
    staleTime: 30_000,
  });

  const runtimeStatusQuery = useQuery({
    queryKey: ["runtime-server-detail", server.namespace, server.name],
    queryFn: () => getRuntimeServer(server.namespace, server.name),
    staleTime: 30_000,
  });
  const runtime_status = runtimeStatusQuery.data?.runtime_status ?? server.runtime_status;
  // Until the first read settles there is nothing to report yet, which is not
  // the same as the platform reporting nothing.
  const runtimeUnknown = runtimeStatusQuery.isPending && !runtime_status ? "Checking…" : "Not reported";
  const lastError = runtime_status?.last_error;
  // The platform keeps the last error after the server recovers. It is only a
  // current problem while the server is not ready.
  const lastErrorIsPast = runtime_status?.connection_state
    ? runtime_status.connection_state === "ready"
    : ready;
  const tabsId = useId();
  const configTabKeys = ["claude", "cursor", "vscode", "raw"] as const;

  function onTabKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    const current = configTabKeys.indexOf(configTab);
    let next = current;
    if (event.key === "ArrowRight") next = (current + 1) % configTabKeys.length;
    else if (event.key === "ArrowLeft") next = (current - 1 + configTabKeys.length) % configTabKeys.length;
    else if (event.key === "Home") next = 0;
    else if (event.key === "End") next = configTabKeys.length - 1;
    else return;
    event.preventDefault();
    setConfigTab(configTabKeys[next]);
    document.getElementById(`${tabsId}-tab-${configTabKeys[next]}`)?.focus();
  }

  // Observability is included by the API only for principals authorized to
  // inspect this gateway-backed server. The logs endpoint repeats that check.
  const logsQuery = useQuery({
    queryKey: ["server-logs", server.namespace, server.name],
    queryFn: () => listServerLogs(server.namespace, server.name),
    enabled: !!server.observability,
    staleTime: 15_000,
  });
  const metricsQuery = useQuery({
    queryKey: ["server-metrics", server.namespace, server.name, server.uid || ""],
    queryFn: () => getServerObservabilityMetrics(server.namespace, server.name),
    enabled: !!server.observability,
    staleTime: 30_000,
  });

  const configTabs = useMemo(() => {
    return {
      claude: { label: "Claude Desktop", hint: "~/Library/Application Support/Claude/claude_desktop_config.json", value: JSON.stringify(clientConnectSnippet(server, "mcpServers"), null, 2) },
      cursor: { label: "Cursor", hint: "~/.cursor/mcp.json or .cursor/mcp.json", value: JSON.stringify(clientConnectSnippet(server, "mcpServers"), null, 2) },
      vscode: { label: "VS Code", hint: ".vscode/mcp.json", value: JSON.stringify(clientConnectSnippet(server, "servers"), null, 2) },
      raw: { label: "Raw JSON", hint: "", value: JSON.stringify(server.access_json || {}, null, 2) },
    };
  }, [server]);

  return (
    <DetailSheet
      title={server.name}
      eyebrow={server.namespace}
      onClose={onClose}
      testId="server-detail"
      closeLabel="Close server details"
      closeTestId="server-detail-close"
    >
      <div className="inline-actions">
        <StatusBadge tone={ready ? "ready" : "attention"}>
          {ready ? "Ready" : server.status || "Not ready"}
        </StatusBadge>
        {auth.label ? <StatusBadge tone={auth.tone}>{auth.label}</StatusBadge> : null}
        {server.gateway_enabled === true ? (
          <StatusBadge tone="info" label="Runtime gateway enabled" testId="server-gateway-badge">Gateway</StatusBadge>
        ) : null}
      </div>

      {server.description ? <p className="muted">{server.description}</p> : null}

      <div>
        <p className="detail-label">Authentication</p>
        <p className="section-note" data-testid="server-detail-auth">
          {auth.detail}
        </p>
      </div>

      <div>
        <div className="section-head">
          <p className="detail-label">Tools ({toolRows.length})</p>
          <Button
            variant="ghost"
            size="sm"
            onClick={onShowTools}
            data-testid="server-detail-show-tools"
          >
            Show in the Tools table
          </Button>
        </div>
        {toolRows.length === 0 ? (
          <p className="section-note">No tools are listed for this server.</p>
        ) : (
          <>
          {!hasCatalogRows ? (
            <p className="section-note" data-testid="server-detail-tools-fallback-note">
              The tool catalog has no rows for this server; these are the tools declared on the server record.
            </p>
          ) : null}
          <div className="tool-scroll-list" data-testid="server-detail-tools" tabIndex={0}>
            {toolRows.map((tool) => {
              const body = (
                <>
                  <span className="tool-scroll-name">
                    {tool.name}
                    {tool.risk ? (
                      <StatusBadge tone={riskTone(tool.risk)} dot={false}>
                        {`risk: ${tool.risk}`}
                      </StatusBadge>
                    ) : null}
                    {tool.trust ? (
                      <StatusBadge tone="neutral" dot={false}>
                        {`trust: ${tool.trust}`}
                      </StatusBadge>
                    ) : null}
                    {tool.sideEffect ? (
                      <StatusBadge tone="neutral" dot={false}>
                        {tool.sideEffect}
                      </StatusBadge>
                    ) : null}
                  </span>
                  {tool.description ? <span className="tool-scroll-desc">{tool.description}</span> : null}
                </>
              );
              return tool.selectable ? (
                <button
                  key={tool.key}
                  type="button"
                  className="tool-scroll-item"
                  data-testid="server-detail-tool"
                  onClick={() => onSelectTool(tool.key)}
                >
                  {body}
                </button>
              ) : (
                <div key={tool.key} className="tool-scroll-item" data-testid="server-detail-tool">
                  {body}
                </div>
              );
            })}
          </div>
          </>
        )}
      </div>

      {connectConfig && server.gateway_enabled ? (
        <p className="section-note" data-testid="server-detail-session-note">
          <strong>Before you connect:</strong> This server is behind the runtime gateway. The config below is
          denied unless your client connects through an agent session:{" "}
          <a className="link-button" href="#/agents">open Agents</a>, select an agent, then Connect.
        </p>
      ) : null}

      {connectConfig && installLinks.length > 0 ? (
        <section aria-label="Install in an MCP client" data-testid="server-detail-install">
          <p className="detail-label">Option 1: one-click install</p>
          <div className="inline-actions client-install-actions">
            {installLinks.map((link) => (
              <ButtonLink
                key={link.id}
                href={link.href}
                size="sm"
                data-testid={`server-install-${link.id}`}
                target={link.href.startsWith("https:") ? "_blank" : undefined}
                rel={link.href.startsWith("https:") ? "noopener noreferrer" : undefined}
              >
                {link.label}
              </ButtonLink>
            ))}
          </div>
          <p className="section-note">Review the setup in your client. Claude Code and Codex open a setup prompt; send it when you are ready. You can also add the config by hand.</p>
        </section>
      ) : null}

      {connectConfig ? (
        <div>
          <div className="section-head">
            <p className="detail-label">
              {installLinks.length > 0 ? "Option 2: add the config by hand" : "Add the config by hand"}
            </p>
            <span className="inline-actions">
              <span className="section-note" aria-hidden="true">
                {configTab === "raw" ? "Copy raw JSON" : `Copy ${configTabs[configTab].label} config`}
              </span>
              <CopyButton
                value={configTabs[configTab].value}
                label={
                  configTab === "raw"
                    ? `Copy raw JSON for ${server.name}`
                    : `Copy ${configTabs[configTab].label} config for ${server.name}`
                }
                testId="server-detail-copy-config"
              />
            </span>
          </div>
          <div className="detail-tabs" role="tablist" aria-label="MCP client configuration" onKeyDown={onTabKeyDown}>
            {configTabKeys.map((key) => (
              <button
                key={key}
                type="button"
                role="tab"
                id={`${tabsId}-tab-${key}`}
                aria-selected={configTab === key}
                aria-controls={`${tabsId}-panel`}
                className={configTab === key ? "detail-tab is-active" : "detail-tab"}
                onClick={() => setConfigTab(key)}
              >
                {configTabs[key].label}
              </button>
            ))}
          </div>
          <div role="tabpanel" id={`${tabsId}-panel`} aria-labelledby={`${tabsId}-tab-${configTab}`}>
            <p className="section-note" style={{ marginBottom: "var(--space-2)" }}>
              {configTab === "raw"
                ? "The configuration exactly as the platform publishes it."
                : `Paste this into ${configTabs[configTab].hint}.`}
            </p>
            <code className="code-block" data-testid="server-detail-config">
              {configTabs[configTab].value}
            </code>
          </div>
          <p className="section-note">The Copy button copies the text shown above; you can also select it.</p>
          <p className="section-note">
            Same from the CLI:{" "}
            <code>
              mcp-runtime server connect-config {server.name} --namespace {server.namespace} --client{" "}
              {configTab === "raw" ? "json" : configTab}
            </code>
            . Sign in with <code>mcp-runtime auth login</code> first.
          </p>
        </div>
      ) : (
        <p className="section-note" data-testid="server-detail-no-config">
          The runtime did not resolve a public connect endpoint for this server, so there is no client
          config to copy. Run{" "}
          <code>mcp-runtime server status {server.name} --namespace {server.namespace}</code>.
        </p>
      )}

      {prompts.length || resources.length || tasks.length ? (
        <section className="protocol-inventory" data-testid="server-detail-inventory">
          <div className="section-head">
            <p className="detail-label">Protocol inventory</p>
            <span className="section-note">Select an item to see its details</span>
          </div>
          <InventoryGroup title="Prompts" items={prompts} selectedInventory={selectedInventory} />
          <InventoryGroup title="Resources" items={resources} selectedInventory={selectedInventory} />
          <InventoryGroup title="Tasks" items={tasks} selectedInventory={selectedInventory} />
        </section>
      ) : null}

      {extensionIds.length ? (
        <section className="protocol-inventory" data-testid="server-detail-extensions">
          <div className="section-head">
            <p className="detail-label">Protocol extensions</p>
            <span className="section-note">Advertised by the server in the latest probe</span>
          </div>
          <ul className="protocol-item-arguments">
            {extensionIds.map((id) => (
              <li key={id}><code>{id}</code></li>
            ))}
          </ul>
        </section>
      ) : null}

      <section className="protocol-inventory" data-testid="server-detail-runtime-status">
        <div className="section-head">
          <p className="detail-label">Runtime status</p>
          <span className="section-note">What the platform last saw</span>
        </div>
        {runtimeStatusQuery.error ? <LoadFailure message="Could not load some runtime details." onRetry={() => void runtimeStatusQuery.refetch()} /> : null}
        <dl className="detail-rows">
          <div><dt>Transport</dt><dd>{runtime_status?.transport || runtimeUnknown}</dd></div>
          <div>
            <dt>Connection</dt>
            <dd>
              {runtime_status?.connection_state
                ? CONNECTION_LABELS[runtime_status.connection_state] || runtime_status.connection_state
                : server.status || runtimeUnknown}
            </dd>
          </div>
          <div>
            <dt>Authentication source</dt>
            <dd>
              {runtime_status?.auth_source
                ? AUTH_SOURCE_LABELS[runtime_status.auth_source] || runtime_status.auth_source
                : auth.label || runtimeUnknown}
            </dd>
          </div>
          {runtime_status?.last_probe_time ? <div><dt>Last inventory probe</dt><dd>{whenLabel(runtime_status.last_probe_time)}</dd></div> : null}
          {lastError ? (
            <div
              className={lastErrorIsPast ? "server-last-error is-past" : "server-last-error is-current"}
              data-testid="server-detail-last-error"
              data-state={lastErrorIsPast ? "past" : "current"}
            >
              <dt>{lastErrorIsPast ? "Earlier error" : "Latest error"}</dt>
              <dd>
                <span className="server-last-error-head">
                  {lastErrorIsPast ? (
                    <StatusBadge tone="neutral" dot={false}>Recovered</StatusBadge>
                  ) : (
                    <StatusBadge tone="attention">Unresolved</StatusBadge>
                  )}
                  <span>{lastError.message || lastError.reason}</span>
                </span>
                <span className="cell-detail">
                  {lastError.reason && lastError.message ? <><code>{lastError.reason}</code> · </> : null}
                  {whenLabel(lastError.observed_at)}.{" "}
                  {lastErrorIsPast
                    ? "The server is ready now, so this is history rather than a current failure."
                    : "The server is not ready, so this may be why."}
                </span>
              </dd>
            </div>
          ) : null}
          {runtime_status?.last_session ? (
            <div>
              <dt>Last session</dt>
              <dd>
                <span className="wrap-anywhere">{runtime_status.last_session.id}</span>
                <span className="cell-detail">
                  {runtime_status.last_session.tool_name ? <>Called <code>{runtime_status.last_session.tool_name}</code> · </> : null}
                  {whenLabel(runtime_status.last_session.used_at)}
                  {runtime_status.last_session.namespace ? ` · ${runtime_status.last_session.namespace}` : ""}
                </span>
              </dd>
            </div>
          ) : null}
          {!runtime_status?.last_session && runtime_status?.last_session_state === "none" ? <div><dt>Last session</dt><dd>No session-backed call was recorded.</dd></div> : null}
          {!runtime_status?.last_session && runtime_status?.last_session_state === "unavailable" ? <div><dt>Last session</dt><dd>Could not read session activity, or you do not have access to it.</dd></div> : null}
        </dl>
      </section>

      <div>
        <p className="detail-label">Technical details</p>
        <dl className="detail-rows">
          <div>
            <dt>Replicas ready</dt>
            <dd className="num">{server.ready || "—"}</dd>
          </div>
          <div>
            <dt>Status</dt>
            <dd>{server.status || "Not reported"}</dd>
          </div>
          {formatAge(server.created_at) ? (
            <div>
              <dt>Age</dt>
              <dd title={formatAbsolute(server.created_at)}>{formatAge(server.created_at)}</dd>
            </div>
          ) : null}
          {server.image ? (
            <div>
              <dt>Image</dt>
              <dd>
                <span className="copy-row">
                  <span className="copy-value" title={server.image}>
                    {server.image}
                  </span>
                  <CopyButton value={server.image} label={`Copy the image reference for ${server.name}`} />
                </span>
              </dd>
            </div>
          ) : null}
          {server.endpoint ? (
            <div>
              <dt>Endpoint</dt>
              <dd>
                <span className="copy-row">
                  <span className="copy-value" title={server.endpoint}>
                    {server.endpoint}
                  </span>
                  <CopyButton
                    value={server.endpoint}
                    label={`Copy the endpoint for ${server.name}`}
                    testId="server-detail-copy-endpoint"
                  />
                </span>
              </dd>
            </div>
          ) : null}
          {prompts.length || resources.length || tasks.length ? (
            <div>
              <dt>Also serves</dt>
              <dd>
                {[
                  prompts.length ? plural(prompts.length, "prompt") : "",
                  resources.length ? plural(resources.length, "resource") : "",
                  tasks.length ? plural(tasks.length, "task") : "",
                ]
                  .filter(Boolean)
                  .join(" · ")}
              </dd>
            </div>
          ) : null}
          {server.uid ? (
            <div>
              <dt>UID</dt>
              <dd className="cell-code">{server.uid}</dd>
            </div>
          ) : null}
        </dl>
      </div>

      {server.observability ? (
        <section className="protocol-inventory" data-testid="server-detail-observability">
          <div className="section-head">
            <p className="detail-label">Metrics and logs</p>
            <span className="section-note">Scoped to {server.namespace}/{server.name}</span>
          </div>
          <div className="inline-actions" aria-label="Server metrics">
            {server.observability.prometheus.queries.map((query) => (
              <ButtonLink key={query.id} size="sm" href={query.url} target="_blank" rel="noreferrer">
                {query.name}
              </ButtonLink>
            ))}
            {server.observability.grafana.available ? (
              <ButtonLink size="sm" href={server.observability.grafana.url} target="_blank" rel="noreferrer">Grafana dashboard</ButtonLink>
            ) : null}
          </div>
          <div data-testid="server-detail-metric-summary" aria-label="Server metrics summary">
            {metricsQuery.isPending ? <p className="section-note">Loading metrics for the last hour…</p> : null}
            {metricsQuery.error ? <LoadFailure message="Could not load server metrics." onRetry={() => void metricsQuery.refetch()} /> : null}
            {metricsQuery.data ? (
              <>
                <dl className="detail-rows">
                  <div><dt>Tool call rate</dt><dd>{metricsQuery.data.tools_call_rate_per_second == null ? "No data" : `${metricsQuery.data.tools_call_rate_per_second.toFixed(2)} / sec`}</dd></div>
                  <div><dt title="95th percentile latency">Tool call latency (p95)</dt><dd>{metricsQuery.data.tools_call_p95_seconds == null ? "No data" : `${(metricsQuery.data.tools_call_p95_seconds * 1000).toFixed(0)} ms`}</dd></div>
                  <div><dt title="Server errors per second">Server error rate (5xx)</dt><dd>{metricsQuery.data.upstream_5xx_rate_per_second == null ? "No data" : `${metricsQuery.data.upstream_5xx_rate_per_second.toFixed(3)} / sec`}</dd></div>
                  <div><dt>Calls denied by policy</dt><dd>{metricsQuery.data.policy_deny_count == null ? "No data" : Math.round(metricsQuery.data.policy_deny_count)}</dd></div>
                  <div><dt>Slowest tool p95</dt><dd>{metricsQuery.data.slowest_tool || "Not enough calls"}</dd></div>
                </dl>
                <p className="section-note">Window: last {metricsQuery.data.window}. The slowest tool is shown after at least five calls.</p>
              </>
            ) : null}
          </div>
          <div>
            <div className="section-head">
              <p className="detail-label">Recent server logs</p>
              <span className="section-note">Last hour · up to 100 lines</span>
            </div>
            {logsQuery.isPending ? <p className="section-note">Loading server logs…</p> : null}
            {logsQuery.error ? <LoadFailure message="Could not load server logs." onRetry={() => void logsQuery.refetch()} /> : null}
            {!logsQuery.isPending && !logsQuery.error && (logsQuery.data || []).length === 0 ? <p className="section-note">No recent server logs.</p> : null}
            {(logsQuery.data || []).length > 0 ? (
              <div className="event-list" data-testid="server-detail-logs" role="log" aria-label={`Recent logs for ${server.name}`}>
                {(logsQuery.data || []).map((entry, index) => (
                  <div className="event-row" key={`${entry.timestamp}-${index}`}>
                    <time dateTime={parseLogTimestamp(entry.timestamp)?.toISOString()}>{parseLogTimestamp(entry.timestamp)?.toLocaleString() ?? "Unknown time"}</time>
                    <span className="wrap-anywhere" title={entry.container ? `${entry.container}${entry.pod ? ` · ${entry.pod}` : ""}` : undefined}>{entry.line}</span>
                  </div>
                ))}
              </div>
            ) : null}
          </div>
        </section>
      ) : null}

      <div>
        <div className="section-head">
          <p className="detail-label">Recent activity</p>
          <span className="section-note">Last 20 events</span>
        </div>
        {eventsQuery.isPending ? <p className="section-note">Loading activity…</p> : null}
        {eventsQuery.error ? <LoadFailure message="Could not load activity for this server." onRetry={() => void eventsQuery.refetch()} /> : null}
        {!eventsQuery.isPending && !eventsQuery.error && (eventsQuery.data || []).length === 0 ? <p className="section-note">No recent activity recorded.</p> : null}
        {(eventsQuery.data || []).length > 0 ? (
          <div className="event-list" data-testid="server-detail-events">
            {(eventsQuery.data || []).map((event, index) => (
              <div className="event-row" key={`${event.timestamp || "event"}-${index}`}>
                <span>{event.tool_name || event.event_type || "Gateway event"}</span>
                <StatusBadge tone={event.decision === "deny" ? "warning" : "ready"}>{decisionLabel(event.decision)}</StatusBadge>
                <time dateTime={event.timestamp}>{event.timestamp ? new Date(event.timestamp).toLocaleString() : "—"}</time>
              </div>
            ))}
          </div>
        ) : null}
      </div>
    </DetailSheet>
  );
}
