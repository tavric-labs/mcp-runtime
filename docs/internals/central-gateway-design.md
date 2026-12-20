# Design: central MCP gateway (proposal)

Status: proposed, design only. Tracks [#1006](https://github.com/tavric-labs/mcp-runtime/issues/1006).
Nothing described here is implemented, piloted or measured. Related:
[#942](https://github.com/tavric-labs/mcp-runtime/issues/942) (per-identity
rate limits), [#943](https://github.com/tavric-labs/mcp-runtime/issues/943)
(policy and session propagation) and
[#945](https://github.com/tavric-labs/mcp-runtime/issues/945) (shared idempotency).

## Context

Traefik routes `https://mcp.<domain>/<server>/mcp` straight to that server's
`mcp-gateway` sidecar ([request path](../architecture.md#typical-request-path)).
The sidecar owns OAuth discovery, caller identity, server-scoped policy and
sessions, upstream limits and audit. One sidecar can protect its own upstream.
It cannot enforce a quota across a tenant's servers or steer traffic across
replicas, because each sidecar sees only its own Pod.

## Proposal

Add an optional central gateway Deployment between Traefik and the sidecars.
It is opt-in per server. Servers that do not opt in keep the direct
Traefik-to-sidecar route unchanged. The central gateway forwards to the existing
sidecar; it never talks to the application container.

```mermaid
flowchart LR
  C[Client] --> T[Traefik]
  T -->|direct, default| S1[Sidecar A]
  T -->|opt-in route| G[Central gateway]
  G --> S2[Sidecar B replica 1]
  G --> S3[Sidecar B replica 2]
  G --> S4[Sidecar C]
```

## Ownership

| Concern | Owner | Notes |
| --- | --- | --- |
| Public route and TLS | Traefik | Unchanged. Opt-in servers get a route to the central gateway. |
| Route table | Central gateway | Built from operator-managed `MCPServer` objects. Each destination is bound to its namespace and immutable server UID. A recreated server with the same name is a new destination. |
| Tenant admission limits | Central gateway | Shared across a tenant's servers (#942). Coarse protection only. |
| Replica health and target choice | Central gateway | Per-target state; one unhealthy target never affects another's traffic. |
| Stream affinity | Central gateway | `Mcp-Session-Id` affinity where a server declares it needs it. |
| Protected-resource metadata | Evaluate | May be served centrally using each server's existing issuer, audience and resource URL. Must not change any server's published values. |
| Caller identity | Sidecar (verifies); central gateway (carries) | The verified adapter identity is preserved across the hop. The sidecar still verifies; it does not trust a forwarded header from an unauthenticated peer. |
| Tool authorization, session revocation, pod-local backpressure | Sidecar | Not moved. The central gateway holds no grants and no session cache. |
| Credential injection | Sidecar | Delivery stays same-Pod; see the [delivery boundary](../credential-broker.md#delivery-and-trust-boundary). The central gateway never sees credential values. |
| Duplicate-call tracking | Sidecar, with a shared store (#945) | Authorization runs before replay. Uses the existing `idempotencyStore` interface so servers on either route share it. |
| Audit | Both | Each tier records its own decision. They share one trace context so an edge outcome and the sidecar's tool decision can be joined. |

## Trust and identity across the hop

- The sidecar must accept the central gateway as a peer only through an
  authenticated channel (mutual TLS or a Pod-bound token with a dedicated
  audience), never by network position. Which mechanism to use is an open
  question; the [session sync contract](../contributor/gateway-session-sync.md)
  shows the existing audience-scoped Pod-token pattern.
- A sidecar on an opted-in server rejects direct callers that claim central-gateway
  identity headers. Identity headers are stripped at the edge and re-set only by
  the central gateway.
- The central gateway holds no tenant credentials and no database credentials.
  Compromise of it exposes routing and admission state, and the ability to
  forward requests the sidecar still authorizes; it must not widen what any
  sidecar allows. Pilot tests must show this (a forged forwarded identity is denied).
- Route resolution must use the server UID, so a deleted and recreated server
  cannot inherit a stale route or its sessions
  ([UID fencing](../contributor/gateway-session-sync.md#consistency-and-failure-behavior)).

## Failure behavior

| Failure | Behavior |
| --- | --- |
| Central gateway fully down | Opted-in servers are unavailable on the central route. Rollback is restoring the direct route (see below). Direct-route servers are unaffected. |
| One replica or sidecar unhealthy | That target is ejected for new requests. Other targets and servers keep serving. Report readiness failure separately from policy denial. |
| Shared admission state unavailable | Decision needed. Proposal: fail open to the sidecar's local limits for read-only methods only if the sidecar enforces its own cap; otherwise fail closed with `503` and `Retry-After`. Open question. |
| Tenant limit exceeded | Stable HTTP/JSON-RPC denial with `Retry-After`; recorded in audit and metrics. |
| Backend failure mid-stream | Stream ends with an error. No automatic retry of `tools/call` or any write, whether or not response headers were sent. Retry only before headers are committed, and only for protocol-safe methods ([safe retry policy](gateway-platform-inspirations.md#5-safe-retry-policy)). |
| Rollout | Draining replicas stop receiving new sessions but finish existing streams. Affinity pins existing sessions; a vanished target ends its sessions explicitly rather than rehoming them silently. |
| Stale route table | Unknown or UID-mismatched destination returns an error. It never falls back to a name-based lookup. |

## Central gateway or Traefik controls

Traefik middleware can cover part of this without a new service.

| Capability | Traefik | Central gateway |
| --- | --- | --- |
| Per-source rate limit | Yes, but counters are per Traefik instance; confirm against the pinned version whether a shared store is available. | Shared across replicas. |
| In-flight cap, circuit breaker, retry | Available as middleware; keyed by route or source, not by MCP identity or tenant. | Can key by tenant and server UID. |
| Stream affinity | Cookie or header stickiness, which is not `Mcp-Session-Id` aware. | Can follow `Mcp-Session-Id`. |
| Tenant-wide quota across servers | Needs the tenant identity, which Traefik does not hold. | Natural fit, but only if identity is verified first. |
| Trace and audit correlation | Access logs only. | Same trace context as the sidecar. |
| New moving part and failure domain | None | Adds a Deployment, a state store and a hop. |

Recommendation: do the Traefik-only comparison first in the pilot. Adopt the
central gateway only if Traefik cannot enforce a shared tenant limit or
identity-aware routing. The comparison above is unverified; the pilot must
confirm each Traefik row on the pinned version.

## Reuse

Reuse the sidecar's existing transport (Streamable HTTP and SSE handling) and
telemetry code where it fits by moving it into a shared package. Do not fork it.
Anything that depends on a Pod-local session cache or grant ConfigMap stays in
the sidecar.

## Follow-up: workspace endpoint

A [virtual MCP endpoint](gateway-platform-inspirations.md#8-virtual-mcp-endpoint)
that aggregates permitted tools is out of scope until shared routing and identity
are proven. It must preserve per-server grants, sessions and audit identity and
must not widen access beyond any source server.

## Pilot plan (not run)

Run only on a disposable Kind cluster with an explicit Kind kubeconfig
(see [AGENTS.md](https://github.com/tavric-labs/mcp-runtime/blob/main/AGENTS.md)
prod guardrails). Pass criteria come from #1006:

1. Two servers and multiple central-gateway replicas. A tenant limit is shared
   across both servers; an unhealthy target affects only its own traffic.
2. OAuth discovery, allowed and denied tool calls, session revocation, server
   UID isolation and same-Pod credential delivery behave as on the direct route.
   A forged forwarded identity is denied. An edge event and a sidecar event
   share one trace ID.
3. Streamable HTTP and SSE work during a rollout and a backend failure.
   Affinity holds where required. An interrupted write is not replayed.
4. Latency and sustainable stream concurrency are measured against the direct
   route on the same cluster. Record the environment and sample counts; do not
   extrapolate to staging or production.
5. Pilot servers return to direct Traefik-to-sidecar routing without losing
   sessions that were issued on either route.

## Open questions

- Authentication mechanism between the central gateway and sidecars.
- Fail-open versus fail-closed when shared admission state is unavailable.
- Backing store for tenant counters and replica health (in-memory with a
  leader, the platform API, or a database), and its failure semantics.
- Whether central protected-resource metadata is worth the added trust surface.
