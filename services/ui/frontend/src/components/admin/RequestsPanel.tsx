import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { grafanaPath } from "../../api/config";
import { RefreshStatus } from "./AsyncSection";
import { GatewayAuditPanel } from "./GatewayAuditPanel";
import { TracesPanel } from "./TracesPanel";
import { UsageAnalyticsPanel } from "./UsageAnalyticsPanel";
import { Button, ButtonLink } from "../../ui/Button";
import { PageHeader } from "../../ui/PageHeader";
import { ADMIN_QUERY_KEY } from "../../hooks/useAdminData";

type RequestsPanelProps = {
  onSignIn: () => void;
};

// One page for what passed through the platform: the live request feed first,
// then usage totals and the policy decisions behind them. Sections collapse so an admin
// can focus on one without losing the others' filters.
export function RequestsPanel({ onSignIn }: RequestsPanelProps) {
  const queryClient = useQueryClient();
  const [refresh, setRefresh] = useState<{ busy: boolean; at?: number; incomplete?: boolean }>({ busy: false });

  // The same invalidation as every admin refresh; awaited so the page can
  // confirm when the sections finished reloading and whether any failed.
  async function reload() {
    setRefresh((current) => ({ ...current, busy: true }));
    await queryClient.invalidateQueries({ queryKey: [ADMIN_QUERY_KEY] });
    const incomplete = queryClient.getQueryCache().findAll({ queryKey: [ADMIN_QUERY_KEY], type: "active" }).some((query) => query.state.status === "error");
    setRefresh({ busy: false, at: Date.now(), incomplete });
  }
  return (
    <div className="analytics-page requests-page">
      <PageHeader
        title="Requests"
        breadcrumb={[{ label: "Administration" }, { label: "Requests" }]}
        description="See each tool call and platform action, usage totals, and why calls were allowed or denied."
        actions={
          <>
            <ButtonLink variant="secondary" href={`${grafanaPath()}/explore`} target="_blank" rel="noreferrer" trailingIcon="external" data-testid="analytics-detailed-activity">
              Explore in Grafana
            </ButtonLink>
            <RefreshStatus refreshing={refresh.busy} updatedAt={refresh.at} incomplete={refresh.incomplete} testId="requests-refresh-status" />
            <Button variant="secondary" icon="refresh" onClick={() => void reload()} busy={refresh.busy} data-testid="requests-refresh">
              Refresh
            </Button>
          </>
        }
      />
      <details className="analytics-callers-panel requests-section" open data-testid="requests-section-recent">
        <summary>
          Recent requests <span>Tool calls and platform actions, each with its trace</span>
        </summary>
        <p className="section-note">For why a call was denied, open Gateway decisions below.</p>
        <TracesPanel onSignIn={onSignIn} />
      </details>
      <details className="analytics-callers-panel requests-section" open data-testid="requests-section-summary">
        <summary>
          Summary <span>Totals, denials, errors and speed for tool calls</span>
        </summary>
        <UsageAnalyticsPanel onSignIn={onSignIn} embedded />
      </details>
      <details className="analytics-callers-panel requests-section" data-testid="requests-section-decisions">
        <summary>
          Gateway decisions <span>Which grant and session allowed or denied each call</span>
        </summary>
        <GatewayAuditPanel />
      </details>
    </div>
  );
}
