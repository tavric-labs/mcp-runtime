# API Reference

**Audience:** developers and operators who write `MCPServer` and `MCPAccessGrant` resources, call the platform HTTP APIs directly, or integrate a client. **Prerequisites:** a running MCP Runtime platform (see [Start here](start-here.md)) and a platform login or API key for any call that needs authentication. **Reading order:** [Core resources](#core-resources), [MCPServer surface](#mcpserver-surface), then [Grants and sessions](#grants-and-sessions); the HTTP sections from [Authentication API](#authentication-api) onward are lookup material. The CLI and console call these same APIs, so prefer them for day-to-day work.

The MCP Runtime API has three layers:

1. **CRDs** under `mcpruntime.org/v1alpha1`: `MCPServer`, `MCPAccessGrant`.
2. **Gateway headers** carried on live MCP requests when `gateway.enabled`.
3. **Platform HTTP APIs** exposed by **platform-api**, **runtime-api**, and **analytics-api** (routed at `/api/v1/*` via Traefik): platform identity, runtime governance, governance actions, and analytics.

> **Path prefix:** Public HTTP routes use `/api/v1/*` only. Legacy `/api/*` paths return `404`. Traefik routes each prefix to **platform-api**, **runtime-api**, or **analytics-api**; see [route ownership](#route-ownership) below and [`docs/platform-services.md`](platform-services.md).

### Route ownership

Traefik ingress (`internal/cli/setup/ingressmanifest/paths.go`, `k8s/10-gateway.yaml`) maps prefixes to Deployments. A direct port-forward to one service works for debugging but does not match public routing.

| Service | Deployment | Owns (prefix examples) |
|---|---|---|
| **platform-api** | `mcp-platform-api` | `/api/v1/auth/*`, `/api/v1/users`, `/api/v1/registry/authz`, `/api/v1/user/api-keys`, `/api/v1/user/registry-credentials`, `/api/v1/user/activity/*`, `/api/v1/admin/namespaces`, `/api/v1/admin/audit` |
| **runtime-api** | `mcp-runtime-api` | `/api/v1/runtime/*`, `/api/v1/deployments`, `/api/v1/dashboard/*`, `/api/v1/admin/deployments`, `/api/v1/admin/operations` |
| **analytics-api** | `mcp-analytics-api` | `/api/v1/events`, `/api/v1/stats`, `/api/v1/sources`, `/api/v1/event-types`, `/api/v1/analytics/*`, `/api/v1/user/analytics/*` |

Platform login (`POST /api/v1/auth/login`) issues JWTs whose `aud` claim is `platform-api` only. Clients keep sending that one token: on runtime and analytics routes Traefik calls a platform exchange handler that swaps it for a short-lived single-audience token, so a direct call to runtime-api or analytics-api with the login token is rejected (`pkg/passport`; see [Platform services](platform-services.md)).

Each API service also serves unauthenticated `GET /health` and `GET /ready` outside `/api/v1`. `/ready` reports dependency health and returns `503` when the dependency is unavailable: Postgres for platform-api, the Kubernetes client for runtime-api, and ClickHouse for analytics-api. The `mcp-gateway` sidecar has its own `/health`, `/ready`, `/config/status`, and `/metrics` endpoints; see [`docs/runtime-operations.md`](runtime-operations.md#gateway-policy-snapshots).

### Conventions

- **Request IDs.** Every response from every service carries `X-Request-Id`. A caller's well-formed id (letters, digits, `.`, `_`, `-`, up to 128 characters) is kept so a trace can span services; anything else is replaced. Audit rows store the same id in `request_id`, and the service access log records it as `request_id`. Quote it when reporting a problem.
- **JSON field names.** API request and response bodies use snake_case (`created_at`, `image_tag`, `server_ref`, `max_trust`, `consented_trust`). Two things keep other styles on purpose. Kubernetes-style manifests that you apply with `-f` (`MCPServer`, `MCPAccessGrant`, session YAML) and the `spec` sent when creating a server use Kubernetes camelCase (`serverRef`, `maxTrust`, `policyVersion`); the CLI translates a manifest into the API body for you. Embedded third-party formats are passed through unchanged: MCP protocol objects inside `live_inventory` (`inputSchema`, `mimeType`), the client config snippet in `access_json` (`mcpServers`) and OpenTelemetry span `attributes`. Grant and session apply bodies reject unknown fields with `400` and name the field, so a manifest-style name such as `expiresAt` cannot be dropped silently.
- **Errors.** Every API returns `{"error": "<code>", "message": "<text>"}`. Branch on `error`, not on `message`.
- **Specs.** Each service serves its OpenAPI document at `/api/v1/openapi.yaml`. platform-api's tests fail when a public route is added without a spec entry; the routes still missing are listed in `route_spec_coverage_test.go`.

```mermaid
flowchart LR
    Resources[MCPServer, MCPAccessGrant] --> Operator
    Operator --> Policy[Policy ConfigMap]
    Policy --> Gateway[mcp-gateway]
    Client[MCP client or adapter] --> Gateway
    Gateway --> Server[MCP application]
    Gateway -->|audit event| Ingest
    Ingest --> Kafka --> Processor --> CH[(ClickHouse)]
    Ana[analytics-api] -->|query| CH
    Run[runtime-api] -->|create or update| Resources
    Run -->|resolve principal and manage sessions| Plat[platform-api]
    Plat --> Sessions[(Postgres sessions)]
    Sessions --> Sync[Server-scoped session sync]
    Sync --> Gateway
```

## Core resources

| Kind | Purpose |
|---|---|
| **MCPServer** | Runtime deployment spec plus gateway, auth, policy, session, tool inventory, rollout, and analytics settings. |
| **MCPAccessGrant** | Who can use which server, for which side-effect classes and tools, with what admin-side maximum trust. |
| **Platform session** | Postgres record for consented trust, expiry, revocation, and upstream token references. `MCPAgentSession` YAML is an admin apply input, not a CRD. |

## MCPServer surface

| Group | Fields |
|---|---|
| **Workload + routing** | `image`, `imageTag`, `registryOverride`, `replicas`, `port`, `servicePort`, `publicPathPrefix`, `ingressPath`, `ingressHost`, `ingressClass`, `ingressAnnotations` |
| **Resources + env** | CPU/memory `requests`/`limits`, literal `envVars`, secret-backed `secretEnvVars`, `imagePullSecrets` |
| **Identity + policy** | `tools[]`, `auth`, `policy`, `session`, `gateway` |
| **Delivery** | `analytics`, `rollout`, `useProvisionedRegistry` |
| **Advanced knobs** | `gateway.stripPrefix`, `session.upstreamTokenHeader`, `analytics.apiKeySecretRef`, `rollout.maxUnavailable`, `rollout.maxSurge` |

### Enums and semantics

| Enum | Values | Notes |
|---|---|---|
| **policy.mode** | `allow-list`, `observe` | `allow-list` enforces deny-by-default. `observe` skips identity, grant, session, side-effect, and trust enforcement. Calls are forwarded, and audit events still record the tool and risk level. |
| **trust** | `low`, `medium`, `high` | Used on tools, grants, sessions. Effective trust = min(grant `maxTrust`, session `consentedTrust`); required trust = max(tool `requiredTrust`, matching tool rule `requiredTrust`). |
| **tool sideEffect** | `read`, `write`, `destructive` | Required on each listed tool. Grants must include the tool's side effect in `allowedSideEffects` before a tool call can pass. |
| **tool riskLevel** | `low`, `medium`, `high` | Optional informational catalog/audit badge. If omitted, the platform computes a default from trust and side effect. It does not gate calls. |
| **rollout.strategy** | `RollingUpdate`, `Recreate`, `Canary` | Available on `spec.rollout`. |

### Validation rules in code

- Analytics emission requires the gateway. To opt out per server, set `analytics.disabled: true`; omitting the block may inherit operator defaults.
- `gateway.port` must differ from `spec.port`.
- Every listed `tools[]` entry must declare `sideEffect`. A tool called at runtime that the server never declared has no side effect to check, so the gateway fails closed with `403 tool_side_effect_unknown`.
- Canary rollouts require positive `canaryReplicas` strictly less than total replicas.
- An unset `auth.audience` is derived from the canonical public MCP URL. An explicit audience must be an absolute URI without a fragment. `auth.issuerURL` is defaulted from the configured bundled issuer when available; otherwise it is required with the gateway enabled.
- **Public paths (`auth.publicPaths`)** are off by default. A server lists up to eight path prefixes, as the MCP server sees them (after the gateway strips its public prefix), for features such as single-use signed upload URLs where the server authenticates by a secret in the path. Only `POST` under a declared prefix skips gateway authentication and authorization, and the path must have a segment after the prefix. Each prefix sets `maxBodyBytes` (at most 4 GiB) and `maxDurationSeconds` (at most 3600): the gateway enforces a required `Content-Length` within the cap, a per-request deadline that replaces the 15s read and 30s upstream limits, and no retries. It strips `Authorization`, the configured token header, `Cookie` and the verified-identity header before forwarding, and audits every such request with the path secret replaced by `{redacted}`. The `/mcp` endpoint, tool calls and every other path keep the full bearer and policy pipeline. Rendered policies that use it require schema version `v7`, so an older gateway rejects the document instead of ignoring the field. It does not apply to `auth.mode: header`. The gateway does not know what a prefix is for; the server must verify the secret itself, bind it to one caller, and expire it. Ingress body-size and timeout limits are separate: raise them for the route with `spec.ingressAnnotations`. Those annotations apply only to a server's own Ingress. A server routed through the [central MCP gateway](platform-services.md#central-mcp-gateway) (the sidecar plus a Traefik ingress class) has no Ingress of its own, so its `spec.ingressAnnotations` have no effect.

### Status

`MCPServer.status` exposes `phase`, `message`, `conditions[]`, and per-resource readiness booleans `deploymentReady`, `serviceReady`, `ingressReady`, `gatewayReady`, `policyReady`, plus `canaryReady` for canary rollouts. Authorized runtime server list/get responses include the status message and conditions; an operator `Error` takes precedence over an older Deployment's ready replicas. A list entry with status `Invalid` is an `MCPServer` whose stored object could not be decoded: it carries object metadata only (`name`, `namespace`, `uid`, `labels`, `created_at`, `generation`) with a `message`, has no endpoint, connect snippet or live inventory, is never reported as ready, and counts toward its owner's active-server limit. `MCPAccessGrant` exposes `phase`, `message`, and `conditions[]`. Session management responses retain their existing status representation; sessions have no Kubernetes status subresource.

### MCPServer example

```yaml
apiVersion: mcpruntime.org/v1alpha1
kind: MCPServer
metadata:
  name: payments
  namespace: mcp-servers-org
spec:
  teamID: 7d0a0b8f-7c25-4761-a632-3cf0108e31d6
  description: Payments MCP server for invoice lookup and refund workflows.
  image: registry.example.com/payments-mcp
  port: 8088
  publicPathPrefix: payments
  gateway:
    enabled: true
  auth:
    issuerURL: https://auth.example.com
    audience: https://mcp.example.com/payments/mcp
  policy:
    mode: allow-list
    defaultDecision: deny
    enforceOn: call_tool
    policyVersion: v1
  session:
    required: true
    store: platform
    maxLifetime: 24h
    idleTimeout: 1h
  tools:
    - name: list_invoices
      description: List invoices for a customer account.
      requiredTrust: low
      sideEffect: read
      riskLevel: low
    - name: refund_invoice
      description: Issue a refund for an invoice.
      requiredTrust: high
      sideEffect: destructive
      riskLevel: high
  replicas: 2
  rollout:
    strategy: Canary
    canaryReplicas: 1
```

## Grants and sessions

`MCPAccessGrant.spec.expiresAt` can bound a delegation. At or after that time
the gateway ignores the grant and the Runtime API will not issue or refresh a
session from it. Session expiry is capped by the grant expiry. Set
`MCPAccessGrant.spec.disabled` to revoke earlier; it and
`MCPAgentSession.spec.revoked` are hard kill switches that keep object history.

`MCPServer.spec.teamID` records the owning platform team. `SubjectRef` has
`humanID`, `agentID`, and `teamID`; the gateway matches every non-empty subject
field exactly. An all-empty `subject` is a wildcard grant (the validating
webhook emits a warning): the gateway matches any authenticated principal for
the server, while adapter session creation still requires subject alignment
with the caller. A grant with only `subject.teamID` applies to any authenticated
principal from that team when trusted header or OAuth team identity is present.
See [Multi-team isolation](teams-and-access.md).

The platform API enforces the namespace boundary for access writes. Grants and
sessions must live in the same namespace as their `serverRef`; non-admin
callers can only operate in namespaces authorized on their principal.
Team namespace server writes default and validate `spec.teamID` against the
authenticated principal namespace. Grant/session writes default missing
`subject.teamID` from the referenced server team, while preserving an explicit
foreign `subject.teamID` for delegated cross-team access. The gateway still
matches every non-empty subject field exactly.

### MCPAccessGrant

`spec.mode` accepts `enforce` or `monitor` and defaults to enforcement when
omitted. A monitor grant lets calls through when that matched grant would deny
for a tool rule, trust ceiling, or side-effect restriction, and records
`would_deny` plus the original reason in gateway audit events and the
`mcp_gateway_policy_would_deny_total` metric. Identity and required-session
checks, disabled/expired grants, and denials from matching enforce-mode grants
remain enforced. Monitor-mode policy documents require gateway policy schema
v5, so older gateways reject them instead of silently enforcing or ignoring
the mode.

Pass `--mode monitor` to `mcp-runtime access grant init`, then use
`mcp-runtime access grant apply --file grant.yaml`, or choose **Monitor**
in the dashboard grant form. The grant table switches existing grants between
Monitor and Enforce without replacing their restrictions. The runtime API
accepts `mode` on grant apply and `PATCH /api/v1/runtime/grants/{namespace}/{name}`;
omitting mode on apply preserves an existing grant's mode. A new grant defaults
to enforcement. Patch mode and disabled state separately.

For platform API and adapter flows, `agentID` must be an active ID from the
platform agent directory. The sample ID below shows the format; use an ID from
`mcp-runtime agent list <team-slug> --status active` in your own resources.

`allowedSideEffects` and `toolRules` are independent. Tool rules select names;
side-effect allowances select risk kind. A call must pass both. The
Runtime Governance API and UI require at least one `allowedSideEffects` entry
when creating or updating a grant; direct CRD objects that omit it still
evaluate fail-closed.

```yaml
apiVersion: mcpruntime.org/v1alpha1
kind: MCPAccessGrant
metadata:
  name: payments-ops-agent
  namespace: mcp-servers-org
spec:
  mode: enforce
  serverRef:
    name: payments
  subject:
    humanID: user-123
    agentID: agt_01arz3ndektsv4rrffq69g5fav
    teamID: 7d0a0b8f-7c25-4761-a632-3cf0108e31d6
  maxTrust: high
  expiresAt: "2030-12-31T23:59:00Z"
  allowedSideEffects:
    - read
    - destructive
  policyVersion: v1
  toolRules:
    - name: list_invoices
      decision: allow
      requiredTrust: low
    - name: refund_invoice
      decision: allow
      requiredTrust: high
```

### MCPAgentSession

This YAML is accepted by `mcp-runtime access session apply --file`; it is not
a Kubernetes manifest and cannot be applied with `kubectl`. Platform-api stores
the session in Postgres and gateway sync distributes updates and revocations.
See [the session sync contract](contributor/gateway-session-sync.md).

```yaml
apiVersion: mcpruntime.org/v1alpha1
kind: MCPAgentSession
metadata:
  name: sess-8f1b9d
  namespace: mcp-servers-org
spec:
  serverRef:
    name: payments
  subject:
    humanID: user-123
    agentID: agt_01arz3ndektsv4rrffq69g5fav
    teamID: 7d0a0b8f-7c25-4761-a632-3cf0108e31d6
  consentedTrust: medium
  expiresAt: "2030-03-26T12:00:00Z"
  upstreamTokenSecretRef:
    name: payments-upstream-token
    key: access-token
```

## Security and auth

### Implemented today

- **Optional bearer-token validation** against JWKS / issuer / audience on the split platform API services (`platform-api`, `runtime-api`, `analytics-api`) and on ingest.
- When an MCP server includes `spec.auth`, it is an OAuth protected resource. The gateway publishes Protected Resource Metadata and validates issuer and audience/resource binding against `auth.audience`. It forwards the validated bearer to the same logical upstream MCP application, which validates the same issuer and audience. Adapter requests always require a verified session certificate and add the bearer only for OAuth-enabled targets.
- OAuth authentication failures return `401` with an authorization challenge. Authenticated OAuth policy denials return `403` without an `insufficient_scope` challenge because Runtime policy decisions are not OAuth scope negotiation. See the [MCP Authorization specification](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization).

### Optional bundled authorization server

The optional bundled `mcp-auth-server` image is an OAuth authorization server for MCP
clients. Enable it explicitly with `mcp-runtime setup --with-mcp-auth-server`
in test or production mode, or deploy an equivalent authorization server
separately. Production mode requires an HTTPS issuer and resource, a selected
OIDC connector, a TLS Secret, and a persistent signing-key Secret.

When its public issuer is `https://auth.example.com/mcp-auth`, it exposes:

- `GET https://auth.example.com/.well-known/oauth-authorization-server/mcp-auth`. RFC 8414 inserts the well-known segment before the issuer path, so the discovery document is outside the issuer URL. OIDC discovery compatibility paths are also served.
- `GET /oauth/jwks.json`
- `GET, POST /oauth/authorize` with mandatory S256 PKCE
- `POST /oauth/token` for authorization-code and rotating refresh-token grants
- `POST /oauth/register` for deprecated Dynamic Client Registration compatibility

Use OAuth Client ID Metadata Documents (CIMD) where possible. The server
fetches and validates an HTTPS `client_id` URL when the client is not
pre-registered. Clients that cannot use CIMD fall back to DCR at
`/oauth/register`. Redirect URIs are exact-match, except that native loopback
clients may select an ephemeral port. All other URI components must match, and
non-loopback redirects must use HTTPS. Access tokens are RS256 JWTs
with the MCP `resource` as their audience. The gateway and upstream MCP
application validate that same audience. The application must not forward the
token to another API.

### MCP SDK boundary

Use the official MCP SDK in an application service for Streamable HTTP,
JSON-RPC, tool/resource dispatch, and client-side OAuth flows. The SDK's
server authorization middleware verifies tokens; it does not issue them. MCP
Runtime validates OAuth at the gateway, which applies resource audience checks,
grants, agent sessions, and scopes before forwarding the bearer to the
SDK-backed MCP application for its own validation. Both components form one
logical protected resource and must use the same issuer and audience. The
application must not pass that token to downstream APIs.

Configure the MCP server's external `auth.issuerURL` and `auth.audience` to
match the authorization server and canonical MCP resource. The operator can
default both from its configured bundled issuer and public MCP route.
`auth.audience` is the single resource identifier for the server. It must be an
absolute URI without a fragment. The gateway publishes it as `resource` in
Protected Resource Metadata and validates the token's audience against it, so a
client that follows the metadata requests a token the gateway accepts.
Do not enable insecure HTTP or ephemeral signing keys outside local
development.

For local Cursor testing, set `OAUTH_ALLOWED_REDIRECT_URI_SCHEMES=cursor`.
This allow-lists Cursor's native `cursor://anysphere.cursor-mcp/oauth/callback`
redirect. Other custom URI schemes are rejected. Leave the setting empty in
production.

Gateway pods may use `OAUTH_INTERNAL_ISSUER_URL` for authorization-server
discovery and JWKS retrieval when the public issuer is reachable only through a
workstation port-forward (typical Kind `--test-mode` installs). The public
issuer remains unchanged for JWT issuer validation. Setup auto-injects that
in-cluster backchannel **only** under `--test-mode` when the bundled
`mcp-auth-server` Service exists, or when `OAUTH_INTERNAL_ISSUER_URL` is set
explicitly. Production/public TLS setups leave it unset so gateways fetch JWKS
over the public HTTPS issuer.

### Practical model

- Use the **gateway** to resolve OAuth claims and certificate-bound agent sessions.
- Use **MCPAccessGrant + MCPAgentSession** for side-effect permissions, trust, and revocation.
- Use **OIDC-issued bearer tokens** only where platform-api, runtime-api, analytics-api, or ingest validates them.

## Authentication API

These routes are served by the split API services (`platform-api`, `runtime-api`, `analytics-api`) at `/api/v1/*`. Platform identity routes require the
Postgres-backed platform store (`POSTGRES_DSN` or `DATABASE_URL`) and the
ES256 signing key (`JWT_SIGNING_KEY`). runtime-api and analytics-api need only
the public verification key (`JWT_VERIFY_KEY`).

```text
POST /api/v1/auth/signup
POST /api/v1/auth/login
POST /api/v1/auth/oidc
GET  /api/v1/auth/me
```

| Route | Body / response |
|---|---|
| `POST /api/v1/auth/signup` | Body: `email`, `password`, optional `role`. Returns `201` with `access_token`, `token_type`, `expires_in`, and `user`. Admin signup requires an admin principal. |
| `POST /api/v1/auth/login` | Body: `email`, `password`. Returns `200` with `access_token`, `token_type`, `expires_in`, and `user`. |
| `POST /api/v1/auth/oidc` | Body: `id_token`. Requires configured issuer and audience; JWKS is read from issuer discovery when `OIDC_JWKS_URL` is unset. Returns `200` with `access_token`, `token_type`, `expires_in`, and `user`. |
| `GET /api/v1/auth/me` | Requires auth. Returns `authenticated=true` and the current principal. |

`setup` writes OIDC settings through the shared ConfigMap `mcp-shared-config` in `mcp-platform` and `mcp-observability`. For Google sign-in,
set `GOOGLE_CLIENT_ID` before setup; when the issuer, audience, and JWKS URL are
empty, setup derives the standard Google OIDC values from that client ID. For
other OIDC providers, set `OIDC_ISSUER` and `OIDC_AUDIENCE`; the services
discover the JWKS URL from the issuer when `OIDC_JWKS_URL` is unset. Set
`OIDC_JWKS_URL` explicitly for providers without OIDC discovery. Non-test
public TLS setup fails fast unless one of those browser login configurations
is present.

## Gateway flow and headers

```mermaid
sequenceDiagram
    participant Client
    participant Ingress as Traefik
    participant Gateway as mcp-gateway
    participant Server as MCP server
    participant Ingest
    Client->>Ingress: POST /payments/mcp tools/call
    Ingress->>Gateway: Request with verified adapter identity when enabled
    Note right of Gateway: Validate bearer only for OAuth-enabled targets
    Gateway->>Gateway: Resolve identity, grant, and required session
    Gateway->>Gateway: Check tool rule, side effect, and effective trust
    alt allowed
        Gateway->>Server: Forward MCP request and validated bearer when configured
        Server-->>Gateway: MCP response
        Gateway-->>Ingress: MCP response
        Ingress-->>Client: MCP response
    else denied
        Gateway-->>Ingress: 401 identity/session failure or 403 policy denial
        Ingress-->>Client: Error response with denial reason
    end
    Gateway->>Ingest: Audit event when analytics is enabled
```

- **Enforcement point:** authorization is evaluated at `call_tool` / `tools/call`, not at discovery time.
- **Allow-list first:** missing grants deny by default unless the policy explicitly overrides the default decision. Empty `toolRules` means name-unrestricted access, still constrained by `allowedSideEffects` and trust.
- **Side-effect guard:** `allowedSideEffects` is fail-closed. If it is omitted or empty, no tool side-effect class is allowed by that grant. A tool that the server did not declare in `tools[]` is denied for the same reason: there is no declared side effect to authorize.
- **Observe mode:** `policy.mode: observe` returns an allow before identity, session, grant, side-effect, and trust checks run. Traffic is still proxied and audited. Use it for visibility only; it enforces nothing.
- **Audit on allow and deny:** the gateway emits decision, reason, trust levels, required side effect, human, agent, session, server, cluster, and namespace fields.

When `MCP_ADAPTER_CERTIFICATES=true`, adapters present a session-bound client
certificate. Traefik verifies it before forwarding, and the gateway resolves
the certificate's SPIFFE identity to the rendered agent session. On
OAuth-enabled targets it also binds the session human to the OAuth subject.
Direct clients use OAuth without a certificate only when the server configures
`spec.auth`; omit `spec.auth` for cert-only governed routes. Enrollment itself
uses `MCP_MTLS_CLUSTER_ISSUER` and `MCP_TRUST_DOMAIN` and does not require the
ingress switch. Without `MCP_ADAPTER_CERTIFICATES=true`, Traefik does not ask
for the certificate and an allow-list `tools/call` is `401` `missing_identity`.

## Dashboard API

Overview statistics and usage analytics for the admin and user dashboards.

```text
GET /api/v1/dashboard/summary                                    # admin only
GET /api/v1/analytics/usage?limit=10                             # admin only
GET /api/v1/user/analytics/usage?window_days=7&server=payments   # any authenticated user
```

The admin dashboard endpoints require admin authentication. For direct
curl/API clients, send an
`x-api-key` value that is present in both `API_KEYS` and `ADMIN_API_KEYS`.
`setup` keeps `UI_API_KEY` in both lists for browser/API-key admin login.
`INGEST_API_KEYS` is only for event ingestion and is not accepted here.

`/api/v1/dashboard/summary` returns: `total_events`, `active_servers`,
`active_grants`, `active_sessions`, `latest_source`, `last_event_type`,
`last_event_time`.

`/api/v1/analytics/usage` reads gateway events from ClickHouse and returns
admin usage rollups, caller activity, a request-rate time series, bounded
facets, and top request groups. Each request group includes its server,
namespace/team, MCP JSON-RPC method, tool, policy decision/version, HTTP
failures, p95 latency, last-seen time, and latest trace ID when available.
Query: `limit` (1-50, default 10), `window_days` (1-365, default 30), or
`window_hours` (1-8760, which overrides days), `scope` (`org` or
`tenant`), `namespace`, `team_id`, `server`, `rpc_method` (for example
`tools/call` or `tools/list`), `tool_name`, `decision`, `policy_version`, and
`http_status` (`2xx`, `4xx`, or `5xx`). Scope, namespace and team filters are
combined so each selected filter narrows the same result set. Public and org
scope use the configured catalog namespaces; tenant scope includes team-owned
namespaces and excludes those catalogs. The request table returns the top
groups up to `limit`; totals and chart include every matching request. HTTP
failures describe HTTP status codes and do not indicate an MCP tool result's
`isError` value. The chart reports requests per second, with missing time
buckets filled as zero. Only recorded gateway events are included.

`/api/v1/user/analytics/usage` is available to normal platform users. It returns
the same analytics shape, but the API enforces scope before querying
ClickHouse: non-admin callers can see only events from team namespaces they
belong to. Query: `window_days`, `limit`, `namespace`, `server`, `decision`,
and `tool_name`. Passing `namespace` narrows the result only when the caller
owns that namespace or belongs to that team.

## Runtime Governance API

Manage access grants, sessions, and view runtime state. All `/api/v1/runtime/*`
routes require an authenticated platform bearer token or `x-api-key`; requests
without authentication receive `401` in every platform mode. `POST` requests create the Kubernetes CRs
that the operator renders into the gateway policy ConfigMap. Server redeploys
must opt in with `update: true`; grants and sessions remain create-or-update.

For `POST /api/v1/runtime/grants` and admin-only direct `POST /api/v1/runtime/sessions`, the API resolves `server_ref` to an `MCPServer` in the cluster. If that server does not exist, the call returns `400` with an `unknown server_ref` message. The server lookup is **not** in the same transaction as the grant/session write, so a concurrent delete can leave a stale reference (same as `kubectl apply`). Kubernetes apply errors are surfaced with the status the API server would use, when available. Non-admin grant mutations and session item mutations require the caller to be the server owner or a team owner for the server namespace; normal adapter flows use `POST /api/v1/runtime/adapter/sessions`.

```text
GET  /api/v1/runtime/servers              # List MCP catalog entries
GET  /api/v1/runtime/tools                # Tool inventory rows across visible servers
GET  /api/v1/runtime/servers/{namespace}/{name} # Get one MCPServer catalog entry
POST /api/v1/runtime/servers              # Create MCPServer; set update=true to redeploy an existing one
DELETE /api/v1/runtime/servers/{namespace}/{name} # Retire one MCPServer
GET  /api/v1/runtime/server-events?namespace=&server= # Recent analytics events for one administered server
GET  /api/v1/runtime/grants               # List MCPAccessGrant resources
GET  /api/v1/runtime/grants/{namespace}/{name}   # Get one MCPAccessGrant
POST /api/v1/runtime/grants               # Authorized server/team owner or admin create/update
DELETE /api/v1/runtime/grants/{namespace}/{name} # Delete one MCPAccessGrant
POST /api/v1/runtime/grants/{namespace}/{name}/revoke-sessions # Revoke every session linked to one grant
GET  /api/v1/runtime/sessions             # List platform-stored sessions
GET  /api/v1/runtime/sessions/{namespace}/{name} # Get one MCPAgentSession
POST /api/v1/runtime/sessions             # Admin/internal direct platform session apply
DELETE /api/v1/runtime/sessions/{namespace}/{name} # Delete one MCPAgentSession
POST /api/v1/runtime/adapter/sessions     # Issue/reuse an adapter MCPAgentSession for a human/user principal
POST /api/v1/runtime/adapter/preflight    # Read-only adapter PKI and selected-route readiness check
DELETE /api/v1/runtime/adapter/sessions/{namespace}/{name} # Delete only caller-owned pending enrollment sessions
POST /api/v1/runtime/adapter/certificates # Sign an adapter CSR for an owned session (mTLS enrollment)
GET  /api/v1/runtime/observability/links  # Scoped Prometheus/Grafana links for one server
GET  /api/v1/runtime/observability/prometheus/query   # Allowlisted PromQL query IDs for one server
GET  /api/v1/runtime/observability/metrics # Fixed one-hour, owner-scoped server metrics summary
GET  /api/v1/runtime/observability/logs/query         # Recent server logs; fixed Loki selector and tenant scope
GET  /api/v1/runtime/observability/traces            # Recent traces for one server, or one trace with `trace_id`; spans filtered to the server UID
GET  /api/v1/runtime/teams                # Admin: all teams; user: caller memberships
POST /api/v1/runtime/teams                # Admin-only team + namespace provisioning
GET  /api/v1/runtime/teams/{team}         # Team metadata (admin/member)
DELETE /api/v1/runtime/teams/{team}       # Admin-only; 204 on success, 404 if missing, 403 for non-admins. Removes the team, memberships and namespace record; the Kubernetes namespace and workloads are not removed
GET  /api/v1/runtime/teams/{team}/members # List team memberships (admin/member)
PUT  /api/v1/runtime/teams/{team}/members/{userID} # Admin/team-owner membership upsert
DELETE /api/v1/runtime/teams/{team}/members/{userID}
GET  /api/v1/runtime/teams/{team}/agents # Admin/owner full view, member visibility scoped by grants/sessions
POST /api/v1/runtime/teams/{team}/agents # Create agent (admin/team owner)
GET  /api/v1/runtime/agents/{id} # Read agent subject to team and grant/session visibility
PATCH /api/v1/runtime/agents/{id} # Rename agent (admin/team owner)
POST /api/v1/runtime/agents/{id}/deactivate # Deactivate agent (admin/team owner)
POST /api/v1/runtime/agents/{id}/reactivate # Reactivate agent (admin/team owner)
POST /api/v1/runtime/registry/push        # Multipart docker-save upload; in-cluster skopeo push to platform registry
GET  /api/v1/runtime/namespaces           # Allowed namespaces + org catalog metadata
GET  /api/v1/runtime/namespaces/{namespace}
GET  /api/v1/runtime/components           # Admin-only platform component health status
GET  /api/v1/runtime/policy?namespace=&server=   # Get rendered policy for an administered server
```

A tool row carries `hints` when the live server advertised MCP tool annotations:
the annotations as supplied, `suggested_side_effect`, `idempotent`, `open_world`
and `review` (`none`, `match`, `suggest`, `raise`, `downgrade_blocked`). Filter
with `hint_review=`. `hints` is advisory and never changes `side_effect`. The
`live_inventory.tools[*].annotations` field of a server entry holds the same
annotations.


Agent list accepts `status=active|inactive`, a name substring in `q`, an opaque
`cursor`, and `limit` from 1 to 200 (default 50). New records receive immutable
IDs in the `agt_<26-character lowercase ULID>` format. Names are trimmed,
internal whitespace is collapsed, and names are unique case-insensitively per
team, including inactive records. This directory records governance identity;
it does not authenticate an agent runtime. Runtime API grant and session writes,
adapter session issuance, and adapter certificate enrollment reject unknown,
inactive, malformed, or wrong-team agent IDs. Deactivation marks the agent
inactive and revokes its active sessions across namespaces; each revoked
session produces an audit event. If revocation is incomplete, the API returns
an error and a retry completes the remaining revocations.

Direct Kubernetes grant writes do not pass through the runtime directory
checks. Sessions have no Kubernetes CRD: creation and mutation use the platform
CLI/UI and APIs, including their directory and ownership checks. A missing
platform session backend fails rather than falling back to Kubernetes.

For non-admin users, runtime scope depends on `PLATFORM_MODE` / setup
`--platform-mode` (`org` or `public`). In both modes,
signed-in users can use the org catalog namespace and their team namespaces.
Admin callers can inspect any
namespace. Passing `namespace=<name>` narrows the list to an authorized
namespace for the active mode. `POST /api/v1/runtime/servers` also accepts
`scope: "tenant" | "org"` in the JSON body; any other value, including the
removed `"public"`, is rejected with an error listing `tenant` and `org`.
`scope: "org"` works in both modes and resolves the active org catalog namespace;
`scope: "tenant"` uses the caller's team namespace unless the request passes an
authorized team `namespace`. If an `MCPServer` with the same name already
exists in the target namespace, the API returns `409` unless the request body
sets `update: true`.

Each server entry in the list has this summary shape: `name`, `namespace`, `uid`, `image`,
`image_tag`, `description`, `ready`, `status`, `message`, `created_at` (RFC 3339 UTC creation
time; the CLI and console render it as a relative age), `conditions`,
`labels`, `endpoint`, `auth_mode`, `auth_headers` (names only), `credential_presence`, `gateway_enabled`,
`service_port`, `generation`, declared `tools`, `prompts`, `resources` and
`tasks`, `runtime_status`, `live_inventory`, and `access_json` (a ready-to-paste
client connect snippet). Authenticated callers see the namespaces they own or belong to
plus the shared catalog namespaces for the active mode, and admins see all
namespaces. The response also carries `publish_policy`.

`POST /api/v1/runtime/servers` is governed by the platform publish policy. Admins
configure `PLATFORM_MCP_ACTIVE_SERVER_LIMIT` (default `5`, set `0` to disable)
and `PLATFORM_MCP_PUSH_COOLDOWN` (Go duration such as `30m`, default `0s` to
disable). A quota or cooldown denial returns `429` with an error; cooldown
responses include `next_allowed_at` and `Retry-After`. `GET /api/v1/runtime/servers`
includes `publish_policy` so UI clients can show the active limit and count.
Server list/get responses keep CRD `tools`, `prompts`, `mcpResources`, and
`tasks` as governance metadata (tool entries use `required_trust`, `side_effect` and `risk_level`) and add `live_inventory` from the running MCP
server when runtime-api's short-TTL gateway probe has completed. On a cold
cache miss or probe failure, `live_inventory` is `null` and
`live_inventory_error` contains a short reason for people and
`live_inventory_reason` one of `pending`, `unauthorized`, `unreachable`,
`timeout`, `protocol_error`, `invalid_server` or `unavailable` for clients. The
probe sends no credentials, so `unauthorized` (a 401 or 403 answer) is the
expected result for an OAuth or adapter-certificate server that is otherwise
healthy; `unreachable` means no HTTP response was received. `runtime_status.last_error` is the
last error the operator observed and is kept after recovery; once the server is
ready again it carries `resolved: true` and, when the recovery time is recorded,
`resolved_at`. When the server advertises protocol
extensions in `capabilities.extensions`, `live_inventory.extensions` maps each
identifier (for example `io.modelcontextprotocol/skills`) to its settings
unchanged; the field is omitted when none are advertised. The Servers workspace combines
declared and probed prompts and
resources by name, then shows their descriptions, prompt arguments, resource
URIs, media types, and labels in expandable server details. Tasks use declared
metadata only. `DELETE /api/v1/runtime/servers/{namespace}/{name}` retires a server and frees one
active-server slot for the owning publisher. The active-server limit is
enforced by runtime-api before Kubernetes apply; strict serialization of
concurrent publishes would require a shared reservation or admission-control
layer.

Adapter session minting requires an authenticated principal with a subject or
email, such as a platform login bearer token or user API key. Service-only
setup keys authenticate but cannot mint adapter sessions because they do not
identify the human principal that should own the `MCPAgentSession`.

### Grant apply body

API bodies are snake_case. The manifest you apply with `access grant apply -f` keeps its Kubernetes field names; the CLI converts it. Grant and session responses use the same snake_case names, plus `created_at`, and for sessions `server_uid`, `grant_name`, `grant_namespace`, `revoked_at` and `revocation_cause`.

```json
{
  "name": "payments-ops-agent",
  "namespace": "mcp-servers-org",
  "server_ref": {"name": "payments", "namespace": "mcp-servers-org"},
  "subject": {"human_id": "user-123", "agent_id": "agt_01arz3ndektsv4rrffq69g5fav"},
  "max_trust": "high",
  "allowed_side_effects": ["read", "destructive"],
  "policy_version": "v1",
  "tool_rules": [
    {"name": "list_invoices", "decision": "allow"},
    {"name": "refund_invoice", "decision": "allow", "required_trust": "high"}
  ]
}
```

### Session apply body

```json
{
  "name": "sess-8f1b9d",
  "namespace": "mcp-servers-org",
  "server_ref": {"name": "payments", "namespace": "mcp-servers-org"},
  "subject": {"human_id": "user-123", "agent_id": "agt_01arz3ndektsv4rrffq69g5fav"},
  "consented_trust": "medium",
  "policy_version": "v1",
  "expires_at": "2030-12-31T23:59:00Z"
}
```

## Governance Actions API

Safe operational actions for grants, sessions, and components.

```text
PATCH /api/v1/runtime/grants/{namespace}/{name}
PATCH /api/v1/runtime/sessions/{namespace}/{name}
POST /api/v1/runtime/actions/restart     # Body: {component: "platform-api"} or {all: true}
```

| Action | Effect |
|---|---|
| **Grant Toggle** | Enable / disable an `MCPAccessGrant` without deleting it. Disabled grants deny access at the gateway. |
| **Session Revoke** | Revoke / unrevoke an `MCPAgentSession`. Revoked sessions cannot be used for tool calls. |
| **Component Restart** | Rolling restart of platform components (`platform-api`, `runtime-api`, `analytics-api`, `ingest`, `processor`, `gateway`, `ui`) or all. |

## Platform admin and user API

Additional authenticated routes on the split API services (see [route ownership](#route-ownership)):

```text
POST /api/v1/users                        # platform-api: admin-only password user create
GET  /api/v1/deployments                  # User-scoped deployment list
POST /api/v1/deployments                  # Apply a platform-managed Deployment + Service
DELETE /api/v1/deployments/{namespace}/{name}
GET  /api/v1/admin/namespaces             # Admin-only namespace inventory
GET  /api/v1/admin/deployments            # Admin-only deployment inventory
GET  /api/v1/admin/audit                  # Admin-only audit timeline; supports user/since/until/limit
GET  /api/v1/admin/operations             # Admin-only user, image, deployment, and timeline view
GET  /api/v1/user/api-keys                # platform-api: list caller-owned API keys
POST /api/v1/user/api-keys                # platform-api: create caller-owned API key
DELETE /api/v1/user/api-keys/{id}         # platform-api: revoke caller-owned API key
GET  /api/v1/user/analytics/usage         # User/team-scoped MCP server analytics
GET  /api/v1/user/registry-credentials    # List caller-owned registry credentials
POST /api/v1/user/registry-credentials    # Create a registry credential
DELETE /api/v1/user/registry-credentials/{id}
*    /api/v1/registry/authz               # Traefik forward-auth for registry ingress
POST /api/v1/user/activity/image-publish  # Record a successful user image publish event
```

User API-key creation returns the cleartext key once as both `api_key` and
`one_time_key`. Store it immediately.

The bundled `registry.<domain>` ingress calls `/api/v1/registry/authz` before
proxying Docker Registry API traffic. Platform admin credentials (`x-api-key` or
Bearer token) keep global registry access. Normal user API keys and platform
Bearer tokens are accepted only for repository paths scoped to the caller's
team slug or team namespace, such as `/v2/acme/demo/...` or
`/v2/mcp-team-acme/demo/...`.
In both modes, signed-in users may write `/v2/org/...` (or the configured org
catalog namespace). Anonymous requests and the removed `/v2/public/...` alias
are rejected.

Deployment apply body:

```json
{
  "name": "payments",
  "image": "registry.example.com/payments-mcp",
  "version": "v1.0.0",
  "port": 8088,
  "replicas": 1,
  "namespace": "team-a"
}
```

For non-admin users, deployment operations are scoped to the caller's namespace.
Admins may pass `namespace`; if omitted, admin list calls can span namespaces.
Successful and failed platform deployment, API key, registry credential, login,
and image publish actions are written to platform audit logs where platform
identity storage is enabled. `GET /api/v1/admin/operations` returns a filtered
operations snapshot with `users`, `audit_logs`, `images`, and `deployments`.
Filters: `user` (email, user ID, namespace, resource, or image match), `since`,
`until` (RFC3339 or `YYYY-MM-DD`), and `limit` (1-200). Image activity includes
CLI-reported `server push` events and currently deployed image references
from platform-managed Kubernetes deployments; the bundled Docker registry does
not emit a full raw push ledger.

## Analytics API

Read API over the ClickHouse-backed event stream.

The raw event, stats, source, event-type, and admin usage routes are
**admin-only**: they return unscoped cluster-wide data and require the `admin`
role. `GET /api/v1/user/analytics/usage` is the non-admin path, scoped to the
caller's team namespaces.

```text
GET /api/v1/events?limit=100          # admin only
GET /api/v1/stats                     # admin only
GET /api/v1/sources                   # admin only
GET /api/v1/event-types               # admin only
GET /api/v1/analytics/usage?limit=10  # admin only
GET /api/v1/user/analytics/usage      # any authenticated user, team-scoped
GET /api/v1/events?trace_id=<trace>&server=payments&decision=deny&agent_id=agt_01arz3ndektsv4rrffq69g5fav&limit=50
```

| Group | Fields |
|---|---|
| **Filter fields** | `trace_id`, `source`, `event_type`, `server`, `namespace`, `cluster`, `human_id`, `agent_id`, `session_id`, `decision`, `tool_name` |
| **Audit payload fields** | `decision`, `reason`, `policy_version`, `required_trust`, `required_side_effect`, `admin_trust`, `consented_trust`, `effective_trust` |
| **Transport fields** | `method`, `path`, `status`, `latency_ms`, `bytes_in`, `bytes_out`, `rpc_method` |

## Setup integration

`mcp-runtime setup` builds the runtime operator image, the gateway proxy image, the analytics service images, and deploys the bundled analytics stack by default. Use `--without-platform-stack` to skip the request-path stack and keep only the runtime / operator footprint.

## Next

- [Platform services](platform-services.md): what each HTTP surface above maps to.
- [Architecture](architecture.md): how requests flow through the gateway.
- [internals/api-types.md](internals/api-types.md): contributor guide to the CRD Go types and generated API contract.
