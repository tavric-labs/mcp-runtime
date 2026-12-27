import { useEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";

import { getServerObservabilityMetrics } from "../../api/catalog";
import type { ServerSummary } from "../../api/types";

export function ServerCardMetrics({ server }: { server: ServerSummary }) {
  const elementRef = useRef<HTMLDivElement>(null);
  const [nearViewport, setNearViewport] = useState(false);

  useEffect(() => {
    const element = elementRef.current;
    if (!element) return;
    if (typeof IntersectionObserver === "undefined") {
      setNearViewport(true);
      return;
    }

    const observer = new IntersectionObserver(([entry]) => {
      if (entry?.isIntersecting) {
        setNearViewport(true);
        observer.disconnect();
      }
    }, { rootMargin: "200px" });
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  const metricsQuery = useQuery({
    queryKey: ["server-metrics", server.namespace, server.name, server.uid || ""],
    queryFn: () => getServerObservabilityMetrics(server.namespace, server.name),
    enabled: nearViewport,
    staleTime: 30_000,
  });

  const data = metricsQuery.data;
  const failed = !data && Boolean(metricsQuery.error);
  // The read is deferred until the card is near the viewport, so "not asked
  // yet" and "asked, waiting" look the same to the reader: both are loading.
  const loading = !data && !failed;
  const empty =
    !!data &&
    data.tools_call_rate_per_second == null &&
    data.tools_call_p95_seconds == null &&
    data.upstream_5xx_rate_per_second == null &&
    data.policy_deny_count == null &&
    !data.slowest_tool;

  return (
    <div
      ref={elementRef}
      className={data && !empty ? "server-card-metrics" : "server-card-metrics is-note"}
      data-testid="server-card-metric-summary"
      role="group"
      aria-label={`One-hour metrics for ${server.name}`}
    >
      {loading ? (
        <span className="server-card-metrics-note" data-testid="server-card-metrics-loading">
          Loading…
        </span>
      ) : null}
      {failed ? (
        <span className="server-card-metrics-note" data-testid="server-card-metrics-unavailable">
          Unavailable right now.{" "}
          <button
            type="button"
            className="link-button"
            aria-label={`Retry loading metrics for ${server.name}`}
            onClick={() => void metricsQuery.refetch()}
          >
            {metricsQuery.isFetching ? "Retrying…" : "Retry"}
          </button>
        </span>
      ) : null}
      {empty ? <span className="server-card-metrics-note">No calls recorded in the last hour</span> : null}
      {data && !empty ? (
        <>
          <span title="Tool calls per second">Calls <b>{data.tools_call_rate_per_second == null ? "—" : `${data.tools_call_rate_per_second.toFixed(2)}/s`}</b></span>
          <span title="95th percentile tool call latency">p95 latency <b>{data.tools_call_p95_seconds == null ? "—" : `${(data.tools_call_p95_seconds * 1000).toFixed(0)} ms`}</b></span>
          <span title="Server errors (HTTP 5xx) per second">Errors (5xx) <b>{data.upstream_5xx_rate_per_second == null ? "—" : `${data.upstream_5xx_rate_per_second.toFixed(3)}/s`}</b></span>
          <span title="Calls denied by policy">Denied <b>{data.policy_deny_count == null ? "—" : Math.round(data.policy_deny_count)}</b></span>
          {data.slowest_tool ? <span title="Tool with the highest p95 latency">Slowest tool <b>{data.slowest_tool}</b></span> : null}
        </>
      ) : null}
    </div>
  );
}
