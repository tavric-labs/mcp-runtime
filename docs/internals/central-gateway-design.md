# Design: central MCP gateway

Status: accepted design, delivered in phases. Tracks
[#1006](https://github.com/tavric-labs/mcp-runtime/issues/1006).

| Phase | Scope | State |
| --- | --- | --- |
| 1 | The gateway service: routing, tenant admission, target isolation, identity relay, tracing. | Implemented in `services/mcp-central-gateway`; unit-tested. |
| 2 | Operator: route table, route objects, sidecar peer pin and NetworkPolicy for every server. | Implemented in `internal/operator/central_*.go` behind the `MCP_CENTRAL_GATEWAY` setting; unit-tested. See [operator](operator.md#central-gateway). |
| 3 | `setup`, release wiring, images and the Kind pilot from #1006. | `setup`, release wiring, the image, the `update` guard and the `cluster doctor` check are implemented and unit-tested. The Kind pilot is not run. |
| 4 | Latency and stream-concurrency measurement against the direct route; rollback drill. | Implemented in the `central-gateway` Kind scenario, which runs the rollback drill and records both on Kind in CI. This is not a capacity result; nothing is measured on staging or production. |

Nothing here has been piloted, and no capacity has been measured. The code
paths are covered by unit and manifest tests; the Kind scenario is the only
place the central route carries traffic, and no result of it is recorded in
this document. Operating instructions are in
[Central MCP gateway](../platform-services.md#central-mcp-gateway). Related:
[#942](https://github.com/tavric-labs/mcp-runtime/issues/942) (per-identity
rate limits), [#943](https://github.com/tavric-labs/mcp-runtime/issues/943)
(policy and session propagation) and
[#945](https://github.com/tavric-labs/mcp-runtime/issues/945) (shared idempotency).

## Context

Before this work, Traefik routed `https://mcp.<domain>/<server>/mcp` straight
to that server's `mcp-gateway` sidecar (the
[request path](../architecture.md#typical-request-path) now shows the central
hop). The sidecar owns OAuth discovery, caller identity, server-scoped policy and
sessions, upstream limits and audit. One sidecar can protect its own upstream.
It cannot enforce a limit across a tenant's servers, because each sidecar sees
only its own Pod.

This component is not the platform gateway (`mcp-platform-gateway`, the Traefik
instance for the console and APIs) and not the credential gateway
(`mcp-gateway-credential`, `mcp-runtime gateway apply`). Neither of those is
changed. The new service is named `mcp-central-gateway` everywhere.

## Design

A central gateway Deployment sits between Traefik and the sidecars and carries
every server's MCP traffic. There is one request path, not two: the platform has
no external users yet ([release policy](https://github.com/tavric-labs/mcp-runtime/blob/main/AGENTS.md#release-policy-before-the-first-external-customer)),
so the design keeps neither a per-server switch nor a parallel direct route for
compatibility with earlier installs. The central gateway forwards only to the
existing sidecar; it never talks to the application container.

One install-wide operator setting turns the central route off and restores
Traefik-to-sidecar routing for all servers. It exists for the pilot comparison
and as the rollback, not as a supported second mode.

```mermaid
flowchart LR
  C[Client] --> T[Traefik]
  T --> G[Central gateway]
  G --> S1[Sidecar A]
  G --> S2[Sidecar B]
  G --> S3[Sidecar C]
```

## Ownership

| Concern | Owner | Notes |
| --- | --- | --- |
| Public route and TLS | Traefik | Hosts, paths and TLS are unchanged. Each server's route points at the central gateway. |
| Route table | Operator writes, central gateway reads | One entry per `MCPServer`: namespace, name, immutable UID, tenant, host, path prefix and the sidecar Service URL. The central gateway has no Kubernetes API access. |
| Tenant admission limits | Central gateway | In-flight cap and request rate per tenant, shared across that tenant's servers. Coarse protection only. |
| Target health | Central gateway | One circuit breaker per server UID. An unhealthy target never affects another server's traffic, including another server of the same tenant. |
| Protected-resource metadata | Sidecar | Passed through untouched. The central gateway does not serve or rewrite it. |
| Caller identity | Sidecar verifies; central gateway relays | See the next section. |
| Tool authorization, session revocation, pod-local backpressure | Sidecar | Not moved. The central gateway holds no grants and no session cache. |
| Credential injection | Sidecar | Delivery stays same-Pod; see the [delivery boundary](../credential-broker.md#delivery-and-trust-boundary). The central gateway never sees credential values. |
| Duplicate-call tracking | Sidecar | Unchanged. A shared store remains #945. The central gateway never replays a request, so it adds no duplicate source. |
| Audit | Sidecar | Tool decisions are audited where they are made. The central gateway logs and counts its own denials and shares the trace context, so an edge outcome and the sidecar's decision can be joined by trace ID. |

## Decisions

These were open questions in the proposal.

### Authentication between the central gateway and sidecars

Workload mutual TLS, using the pin the sidecar already has.

With adapter certificates enabled, a sidecar already requires a client
certificate and accepts exactly one peer, identified by
`TRUSTED_PROXY_SPIFFE_ID` (today: Traefik). The operator sets that pin to the
central gateway's SPIFFE identity instead. The central
gateway in turn requires a client certificate and pins Traefik. The chain is
Traefik → central gateway → sidecar, each hop pinned to one identity, and the
sidecar needs no new code path.

- The verified caller identity header is relayed unchanged, and only when the
  request arrived from the pinned Traefik peer. The central gateway never sets
  or rewrites that header.
- Without adapter certificates there is no verified identity header to relay.
  The central gateway deletes any inbound copy so a caller cannot forge one,
  and passes `Authorization` through for the sidecar to validate. The server's
  NetworkPolicy admits the central gateway instead of Traefik.
- A sidecar no longer accepts Traefik as a peer. Turning the central route off
  restores the Traefik pin and NetworkPolicy peer.

The central gateway holds no tenant credentials, no database credentials and
no Kubernetes API access. Compromise of it exposes routing and admission state
and the ability to forward requests that the sidecar still authorizes. With
adapter certificates it could also relay a false verified identity, exactly as
a compromised Traefik can today; it does not widen what any sidecar allows
beyond that existing trust in the pinned proxy.

### Tenant key

`spec.teamID` of the server, falling back to the server's namespace when no
team is set. The limit applies to traffic *to* a tenant's servers, so the
central gateway does not need to verify the caller to apply it.

### Shared admission state

There is no shared store. The default install has no Redis, and Postgres is
reachable only through platform-api. Each replica enforces
`ceil(limit / replicas)`. This makes the tenant limit approximate when the load
balancer distributes unevenly, and removes the "shared state unavailable"
failure entirely: there is nothing to fail open or closed on. How far the
effective limit drifts from the configured one is not measured yet; the phase 4
scenario records latency and a held stream count only. An exact shared
counter stays out of scope until that drift is shown to matter.

### Stream affinity

Not added in phase 1. The central gateway forwards to the sidecar Service, the
same target Traefik uses today, so replica selection for a multi-replica
server is unchanged from the direct route. `Mcp-Session-Id` affinity needs
per-replica endpoint discovery and is a follow-up, tracked in #1006.

### Retries

None, for any method. Each client request reaches the target at most once. A
failure before response headers returns `502 target_unreachable`; after headers
the stream ends.

## Failure behavior

| Failure | Behavior |
| --- | --- |
| Central gateway fully down | All MCP server traffic is unavailable; the console and platform APIs are not affected. It runs with more than one replica and a PodDisruptionBudget. Rollback is the install-wide operator setting, which restores Traefik-to-sidecar routing. |
| A target fails repeatedly | After 5 consecutive failures (connection errors, header timeouts, or 502/503/504) that server's route opens for 5 seconds and returns `503 target_unavailable` with `Retry-After` without contacting it, then admits one probe. A sidecar denial (any other status) is never a failure. |
| Tenant limit exceeded | `429 tenant_limit_exceeded` with `Retry-After`, stating which limit (`in_flight` or `rate`). Never forwarded. |
| Unknown host or path | `404 route_not_found`. No name-based fallback. |
| Server deleted and recreated | The new UID is a new route. Breaker and limiter state of the old UID is dropped, never inherited ([UID fencing](../contributor/gateway-session-sync.md#consistency-and-failure-behavior)). |
| Invalid route table | The whole table is rejected and the last valid table stays active. A first load that fails stops the process, so it never becomes ready. |
| Request from a peer other than the pinned proxy (mTLS) | `403 untrusted_proxy`. |
| Backend failure mid-stream | The stream ends. Nothing is replayed. |

Responses generated by the central gateway carry `X-MCP-Central-Gateway: 1`;
responses relayed from a sidecar do not, so an edge denial can be told from a
policy denial.

## Central gateway or Traefik controls

Traefik middleware can cover part of this without a new service. This table is
from documentation and has not been tested on the pinned Traefik version; the
phase 3 pilot must confirm each Traefik row.

| Capability | Traefik | Central gateway |
| --- | --- | --- |
| Per-source rate limit | Yes; counters are per Traefik instance. | Per tenant, divided across replicas. |
| In-flight cap, circuit breaker | Available as middleware; keyed by route or source, not by tenant. | Keyed by tenant and by server UID. |
| Tenant-wide limit across servers | Each route gets its own middleware instance, so two servers of one tenant do not share a counter. | One counter per tenant. |
| Trace correlation | Access logs and Traefik's own spans. | Same trace context as the sidecar. |
| New moving part and failure domain | None | Adds a Deployment and a hop. |

The deciding row is the tenant-wide limit: Traefik has no counter that two
servers of one tenant share.

## Reuse

Phase 1 uses the shared `pkg/` transport, TLS, SPIFFE and telemetry packages
the sidecar already uses. Sidecar-private code is not moved or forked. Where a
small helper was private to the sidecar it is re-implemented in the new
service; moving such helpers into a shared package is a separate, pure-move
change.

## Phase 2: operator

- No `MCPServer` API change. For every Traefik-routed server with the sidecar
  the operator writes its route entry, points the server's route at the central gateway, sets the sidecar
  pin and admits the central gateway in the server's NetworkPolicy.
- One install-wide operator setting turns this off and reverses all four.
- The operator must not point a server's public route at the central gateway
  until the central gateway is serving that route, so a new server or a
  switch does not open a window of `404`s.

## Phase 3: pilot (not run)

Run only on a disposable Kind cluster with an explicit Kind kubeconfig
(see [AGENTS.md](https://github.com/tavric-labs/mcp-runtime/blob/main/AGENTS.md)
prod guardrails). Pass criteria come from #1006:

1. Two servers and multiple central-gateway replicas. A tenant limit is shared
   across both servers; an unhealthy target affects only its own traffic.
2. OAuth discovery, allowed and denied tool calls, session revocation, server
   UID isolation and same-Pod credential delivery behave as on the direct route.
   A forged forwarded identity is denied. An edge event and a sidecar event
   share one trace ID.
3. Streamable HTTP and SSE work during a rollout and a backend failure. An
   interrupted write is not replayed.
4. With the install-wide setting turned off, servers return to direct
   Traefik-to-sidecar routing without losing sessions issued on either route.

## Phase 4: measurement (recorded on Kind in CI)

The `central-gateway` Kind scenario
([testing](testing.md#qa-e2e)) measures sequential
`initialize` latency through the central route and, inside its rollback window,
through the direct route of the same server on the same cluster, and holds a
fixed number of concurrent event streams through the central route. It writes
the environment, sample counts, percentiles of both routes, their difference
and the streams held to `central-gateway/measurement.json` in the run's
artifacts.

What this does not establish:

- Capacity. The stream count is a modest fixed number that was carried, not the
  number the gateway can sustain, and the latency is of one caller at a time.
- Production or staging latency. Requests go through `kubectl port-forward` on
  a shared runner, and the two routes are measured minutes apart.
- Tenant-limit drift across replicas, which is not measured.

The scenario fails on a failed request or stream, on too few samples, and when
the central p50 exceeds the direct p50 by more than a generous ceiling
(100 ms by default). It has no p95 or p99 gate. Do not extrapolate these
numbers to staging or production.

## Follow-ups

- `Mcp-Session-Id` affinity with per-replica endpoint discovery.
- A [virtual MCP endpoint](gateway-platform-inspirations.md#8-virtual-mcp-endpoint)
  that aggregates permitted tools. Out of scope until shared routing and
  identity are proven. It must preserve per-server grants, sessions and audit
  identity and must not widen access beyond any source server.
- Per-identity limits (#942). These need a verified caller and belong at the
  sidecar or behind the pinned identity relay, not in the tenant limiter.
