import { grafanaPath } from "../../api/config";
import { useState } from "react";

import { AsyncSection } from "./AsyncSection";
import { StatusBadge } from "../../ui/Badge";
import { Button, ButtonLink } from "../../ui/Button";
import { ConfirmDialog, type ConfirmRequest } from "../../ui/ConfirmDialog";
import { Icon } from "../../ui/Icon";
import { MetricGrid } from "../../ui/MetricCard";
import { EmptyState } from "../../ui/States";
import { useAdminReload, useComponents } from "../../hooks/useAdminData";
import { restartComponent } from "../../api/admin";
import type { ComponentStatus } from "../../api/types";
import { readableError } from "../../lib/format";

type PlatformHealthPanelProps = {
  onSignIn: () => void;
};

export function componentReady(component: ComponentStatus): boolean {
  return (component.status || "").toLowerCase() === "ready";
}

export function PlatformHealthPanel({ onSignIn }: PlatformHealthPanelProps) {
  const reload = useAdminReload();
  const componentsQuery = useComponents(true);
  const components = componentsQuery.data ?? [];
  const loaded = !componentsQuery.isPending && !componentsQuery.error;
  // A tile without a value says why, so a dash is never read as zero.
  const unknownHint = loaded ? undefined : componentsQuery.error ? "Unavailable" : "Loading…";
  const readyCount = components.filter(componentReady).length;
  const attentionCount = components.length - readyCount;
  // Display order only: components that need attention come first.
  const sortedComponents = [...components].sort((a, b) => Number(componentReady(a)) - Number(componentReady(b)));
  let summary = "Readiness of platform services and observability components.";
  if (loaded && components.length > 0) {
    if (attentionCount > 0) {
      summary = `${attentionCount} of ${components.length} ${components.length === 1 ? "component" : "components"} ${attentionCount === 1 ? "needs" : "need"} attention.`;
    } else {
      summary = components.length === 1 ? "1 component is ready." : `All ${components.length} components are ready.`;
    }
  }
  const [busyKey, setBusyKey] = useState("");
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [confirm, setConfirm] = useState<ConfirmRequest | null>(null);

  async function restart(key: string, label: string, component?: string) {
    setBusyKey(key);
    setError("");
    setNotice("");
    try {
      await restartComponent(component);
      setNotice(`Restart requested for ${label}.`);
      reload();
    } catch (cause) {
      setError(readableError(cause, "The restart could not be started. Try again."));
    } finally {
      setBusyKey("");
      setConfirm(null);
    }
  }

  return (
    <>
      <div className="overview-section-head">
        <div><h2 id="overview-health-title">Platform health</h2><p className="section-note" data-testid="platform-health-summary">{summary}</p></div>
        <ButtonLink variant="secondary" href={grafanaPath()} target="_blank" rel="noreferrer" trailingIcon="external" data-testid="grafana-link">Grafana</ButtonLink>
      </div>

      <MetricGrid
        label="Platform summary"
        testId="platform-stats"
        metrics={[
          { label: "Components", value: loaded ? components.length : undefined, icon: "server", hint: unknownHint },
          { label: "Ready", value: loaded ? readyCount : undefined, icon: "check", tone: loaded && readyCount > 0 ? "success" : "default", hint: unknownHint },
          {
            label: "Needs attention",
            value: loaded ? attentionCount : undefined,
            icon: "alert",
            hint: unknownHint,
            tone: loaded && attentionCount > 0 ? "danger" : "default",
          },
        ]}
      />


      {notice ? (
        <p className="notice notice-success" role="status" data-testid="platform-action-notice">
          <Icon name="check" />
          <span className="notice-body">{notice}</span>
        </p>
      ) : null}
      {error ? (
        <p className="notice notice-danger" role="alert" data-testid="platform-action-error">
          <Icon name="alert" />
          <span className="notice-body">{error}</span>
        </p>
      ) : null}

      <AsyncSection
        query={componentsQuery}
        loadingLabel="Loading platform components…"
        errorTitle="Platform components could not be loaded."
        onRetry={reload}
        onSignIn={onSignIn}
        testId="platform"
        loadingVariant="cards"
      >
        {components.length === 0 ? (
          <EmptyState
            icon="server"
            title="No platform components were reported. You can also run mcp-runtime ops status."
            testId="platform-empty"
          />
        ) : (
          <ul className="component-grid" data-testid="platform-components">
            {sortedComponents.map((component) => {
              const ready = componentReady(component);
              const name = component.display || component.key;
              return (
                <li key={component.key}>
                  <article className={`component-card ${ready ? "component-ready" : "component-attention"}`} data-testid="platform-component">
                    <div className="component-card-head">
                      <div>
                        <p className="component-name">{name}</p>
                        <p className="component-resource">
                          {component.namespace} / {component.resource}
                        </p>
                      </div>
                      <StatusBadge tone={ready ? "ready" : "attention"}>
                        {component.status || "Unknown"}
                      </StatusBadge>
                    </div>

                    {component.message ? (
                      <p className="component-message">{component.message}</p>
                    ) : null}

                    <div className="component-card-foot">
                      <span>
                        {component.kind} · {component.ready ? <>ready <span className="num">{component.ready}</span></> : "ready count not reported"}
                      </span>
                      <Button
                        variant="ghost"
                        size="sm"
                        icon="power"
                        busy={busyKey === component.key}
                        disabled={busyKey !== "" && busyKey !== component.key}
                        data-testid={`restart-${component.key}`}
                        aria-label={`Restart ${name}`}
                        onClick={() =>
                          setConfirm({
                            title: `Restart ${name}?`,
                            body: `This restarts ${component.namespace}/${component.resource}. Traffic through this component may be interrupted while the new pods become ready.`,
                            confirmLabel: `Restart ${name}`,
                            destructive: true,
                            onConfirm: () => restart(component.key, name, component.key),
                          })
                        }
                      >
                        Restart
                      </Button>
                    </div>
                  </article>
                </li>
              );
            })}
          </ul>
        )}
      </AsyncSection>

      <details className="danger-zone">
        <summary>Platform maintenance</summary>
        <h2 id="platform-danger-title">
          <Icon name="alert" /> Disruptive actions
        </h2>
        <p>
          This restarts every platform component at once. Expect the console, gateway, and
          analytics to be briefly unavailable. Refreshing this page is a safe read and does not restart
          anything. CLI equivalent: <code>mcp-runtime ops restart --all</code>
        </p>
        <Button
          variant="danger"
          icon="power"
          busy={busyKey === "all"}
          disabled={!loaded || components.length === 0 || (busyKey !== "" && busyKey !== "all")}
          data-testid="restart-all"
          onClick={() =>
            setConfirm({
              title: "Restart every platform component?",
              body: `This restarts all ${components.length} components at the same time: ${components.map((item) => item.display || item.key).join(", ")}. In-flight MCP calls may fail until the rollout completes.`,
              confirmLabel: "Restart all components",
              destructive: true,
              onConfirm: () => restart("all", "All components"),
            })
          }
        >
          Restart all
        </Button>
      </details>

      {confirm ? (
        <ConfirmDialog
          {...confirm}
          busy={busyKey !== ""}
          onCancel={() => setConfirm(null)}
          testId="platform-confirm"
          confirmTestId="platform-confirm-yes"
          cancelTestId="platform-confirm-cancel"
        />
      ) : null}
    </>
  );
}
