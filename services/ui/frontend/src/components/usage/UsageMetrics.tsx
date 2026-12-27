import { MetricGrid } from "../../ui/MetricCard";
import { percent } from "../../lib/format";
import type { UsageTotals } from "../../api/types";

type UsageMetricsProps = {
  totals: UsageTotals;
  /** Plain-language description of what these totals cover, including the time range. */
  scope: string;
  testId?: string;
};

// Every figure says what it counts and over which time range. A share of zero
// requests is unknown, so it renders as a dash with a reason, never as "0%".
export function UsageMetrics({ totals, scope, testId = "usage-summary" }: UsageMetricsProps) {
  const hasRequests = totals.events > 0;
  const share = (part: number) => (hasRequests ? `${percent(part, totals.events)} of requests` : undefined);

  return (
    <MetricGrid
      label={`Usage summary for ${scope}`}
      testId={testId}
      metrics={[
        { label: "Requests", value: totals.events, icon: "activity", hint: `Tool calls, ${scope}` },
        { label: "Allowed", value: totals.allowed, icon: "check", tone: "success", hint: share(totals.allowed) },
        {
          label: "Denied",
          value: totals.denied,
          icon: "shield",
          tone: totals.denied > 0 ? "warning" : "default",
          hint: hasRequests ? `${percent(totals.denied, totals.events)} of requests, blocked by policy` : undefined,
        },
        {
          label: "Servers",
          value: totals.unique_servers,
          icon: "server",
          hint: hasRequests ? "With at least one request" : undefined,
        },
        {
          label: "Deny rate",
          value: hasRequests ? percent(totals.denied, totals.events) : undefined,
          icon: "gauge",
          hint: hasRequests ? "Denied ÷ requests" : "No requests in this time range",
        },
      ]}
    />
  );
}
