# Services and Observability

<span id="platform-services"></span>

These are the bundled services for gateway enforcement, audit, query, the governance UI, and observability. They govern **live MCP requests** only. They ship in `services/` and install by default with `mcp-runtime setup` (skip with `--without-platform-stack`).

**Audience:** platform operators, security reviewers and contributors who need
to know what each bundled service does, what it can reach, and how to observe
it. It is a reference, not a first-run tutorial; to install, start with the
[Getting Started](README.md) pages and [Namespaces](namespaces.md).

**Prerequisites:** a cluster installed with `mcp-runtime setup`. Commands below
assume `mcp-runtime` is on your PATH; with a source build use `./bin/mcp-runtime`.

**Reading order:** [Services](#services) and
[Kubernetes awareness and hardening](#kubernetes-awareness-and-hardening) for
the component map, then [Event path](#event-path) and
[Storage and observability](#storage-and-observability) for audit and telemetry
flow, then [Service HTTP reference](#service-http-reference) and
[Grafana access](#grafana-access) for routes and tenant observability.

Install placement, Service DNS, and credential Secret names are in
[Namespaces](namespaces.md).

## Services

| Service | Role |
|---|---|
| **mcp-gateway** | Transparent sidecar. Extracts identity, evaluates tool-level policy, emits allow/deny audit events, forwards traffic upstream. |
| **mcp-central-gateway** | Shared Deployment between Traefik and the sidecars. Selects the server for each MCP request, applies a limit per tenant across that tenant's servers and a circuit breaker per server. It does not authenticate callers or evaluate policy. See [Central MCP gateway](#central-mcp-gateway). |
| **mcp-auth-server (opt-in)** | Bundled OAuth authorization server. Setup deploys it only with `--with-mcp-auth-server`. It issues tokens; governance stays in `mcp-gateway`. |
| **ingest** | Receives `POST /events`, validates ingest-scoped API keys or optional JWTs, writes to Kafka. |
| **processor** | Consumes Kafka, batches, writes into ClickHouse with indexed audit fields. |
| **api** | Three HTTP services behind Traefik path routing: **platform-api** (Postgres identity/auth/registry), **runtime-api** (Kubernetes runtime governance + registry push), **analytics-api** (ClickHouse events/stats/usage). OpenAPI at `GET /api/v1/openapi.yaml` per service. |
| **ui** | Control-plane dashboard: user MCP server dashboard, MCP server catalog and connect config, user API keys, analytics dashboard, governance, MCP operations, and platform management. |
| **gateway** | The Traefik ingress Deployment in front of the API, ingest, and UI. It is cluster ingress and makes no policy decisions. Per-server enforcement happens in `mcp-gateway`. |
| **Go OAuth sample** | Sample MCP server in `examples/oauth-example-go-2025-11-25`; gateway-enabled resource name is `oauth-example-go-2025-11-25-gateway`. |

## Kubernetes awareness and hardening

These services run as Kubernetes workloads, but only some call the
Kubernetes API. For hardening, separate **Kubernetes-aware** services that hold
a service account token and RBAC from **Kubernetes-agnostic** services that only
use HTTP, Kafka, ClickHouse, Postgres, or local files.

| Component | Kubernetes awareness | Runtime access | Hardening notes |
|---|---|---|---|
| **platform-api** | Postgres-backed. Its Kubernetes access is narrow: TokenReview and read-only `get` on Pods, ReplicaSets, Deployments, MCPServers and MCPAccessGrants to authenticate gateway workloads, and reads of credential-source resources for the credential connector. It creates and changes no cluster resources. | Identity, auth, registry forwardAuth, admin namespaces/audit, `/internal/*` for runtime-api and analytics-api. | User API keys are hashed in Postgres; `k8s/08-platform-api-rbac.yaml` grants no Secret creation and no user-key Secret access. |
| **runtime-api** | Kubernetes-aware via `pkg/k8sclient`. | MCPServer reconciliation helpers, grants/sessions, deployments, registry push (pod-local emptyDir + `POD_IP`). Broad ClusterRole in `k8s/08-runtime-api-rbac.yaml`. | Main privileged API for cluster mutations. NetworkPolicy egress to platform-api:8080 in `k8s/22-split-api-networkpolicy.yaml`. |
| **analytics-api** | ClickHouse-only; `automountServiceAccountToken: false`. | Events, stats, usage queries; resolves display names via platform-api `/internal/*`. | No Kubernetes RBAC. NetworkPolicy egress to platform-api:8080. |
| **gateway** | Kubernetes-aware Traefik ingress controller. | Watches Ingress, Service, Endpoint, Secret, and IngressClass resources for the namespaces it serves. The shared ingress overlays watch `registry`, `mcp-platform`, `mcp-observability`, `mcp-log-collector`, `mcp-servers-org` and the org catalog. | Keep watched namespaces explicit, avoid cluster-wide ingress watches unless required, route Grafana through the platform session and runtime query boundary, do not expose Prometheus directly on public hosts, and keep redaction middleware limited to routes that need it. |
| **mcp-gateway** | Kubernetes-integrated but Kubernetes API-agnostic. It is injected into MCP server pods and reads operator-rendered policy from mounted files and env vars. | Does not need a Kubernetes client or API access. It forwards MCP traffic to the local server container and emits audit events to ingest, authenticating with a short-lived projected ServiceAccount token (audience `mcp-ingest`) that ingest validates via TokenReview. | Keep `automountServiceAccountToken: false`, read-only policy mounts, `readOnlyRootFilesystem`, dropped capabilities, and non-root execution. The projected token is only valid for ingest; ingest accepts it only from a Pod-bound `mcp-workload` token and derives the audit server, namespace and MCPServer UID from the Pod's UID-checked ReplicaSet, Deployment and MCPServer controller chain. Events whose `server`, `namespace` or `server_uid` disagree are rejected with `403 attribution_mismatch`; absent fields are filled from the verified identity. An optional `ANALYTICS_API_KEY` is ingest-scoped, not an admin API key. |
| **mcp-central-gateway** | Kubernetes API-agnostic; `automountServiceAccountToken: false`. It reads its routes from a mounted ConfigMap that the operator writes. | Forwards MCP requests from Traefik to the server's sidecar Service. Holds no tenant, database or registry credentials; with adapter certificates it holds only its own workload certificate. | Keep the default-deny NetworkPolicies: ingress from Traefik on 8092 and from Prometheus and the operator on 9104; egress to DNS, the OTel collector and, through one operator-managed policy per server, that server's pods. Do not expose port 9104 through ingress. |
| **ui** | Kubernetes API-agnostic. | Serves the browser UI and proxies allowlisted read-only `GET /api/ui/v1/*` dashboard paths to runtime-api (`RUNTIME_UPSTREAM`) or analytics-api (`ANALYTICS_UPSTREAM`) using the server-held UI session credential. Login still uses `API_UPSTREAM` against platform-api. All other `/api/v1/*` traffic stays on Traefik split-API ingress. | Keep it behind TLS for public hosts, retain the security headers in `services/ui`, set `UI_REQUIRE_HTTPS=false` for deliberate local HTTP or a secured external TLS terminator, set `UI_FORCE_SECURE_COOKIE=true` when a TLS-terminating proxy does not send `X-Forwarded-Proto: https`, and do not grant it Kubernetes RBAC. The shipped Deployment runs two replicas with `UI_SESSION_STORE=postgres`. Session rows live in the shared `ui_sessions` table, encrypted with `UI_SESSION_ENCRYPTION_KEY` from `mcp-ui-credentials`. Rotating that key forces re-login. The gateway does not hold the cookie, so it can scale with the UI. |
| **ingest** | Uses the Kubernetes TokenReview API and read-only `get` on Pods, ReplicaSets, Deployments and MCPServers when projected-token authentication is configured. | Authenticates `/events`, validates request size and event shape, and writes to Kafka. | Require `INGEST_API_KEYS`, complete OIDC authentication, or `INGEST_SA_TOKEN_AUDIENCE`; startup refuses an unconfigured authentication boundary. Use ingest-only keys, restrict network access to proxy/gateway callers, and keep the public `/ingest` route off production hosts unless intentionally exposed. |
| **processor** | Kubernetes API-agnostic. | Consumes Kafka and writes ClickHouse. It only exposes health and metrics. | Do not expose it through ingress. Restrict network access to Kafka, ClickHouse, metrics scraping, and tracing endpoints. |
| **storage and observability** | Mixed. ClickHouse, Kafka, Postgres, Grafana, Prometheus, Tempo, Loki, and the OTel collector are Kubernetes API-agnostic in the bundled manifests; Promtail is Kubernetes-aware so it can discover pod logs. | Data stores and dashboards back audit, identity, metrics, traces, and logs. Promtail has pod read/watch RBAC. | Review persistence, retention, backups, and dashboard auth before production use. The generated Grafana route targets the UI session proxy; runtime-api enforces server ownership on each tenant datasource query. Preserve that route and the scoped observability NetworkPolicies when replacing Traefik, and review Promtail's cluster log visibility before enabling it on multi-tenant clusters. |

In production, give Kubernetes API access only to **runtime-api**, ingress
controllers, the runtime operator, and log collectors that need it. For services
that do not call Kubernetes, disable service account token automounting and
isolate them with NetworkPolicies where the cluster supports them.

### MCP workload ingress isolation

The operator installs an ingress policy before creating each MCPServer's
serving workload. Gateway-fronted pods expose only their named gateway listener
to the configured ingress controller; their raw upstream listener has no
cross-pod ingress allowance. Non-adapter gateways also allow the exact runtime
API peer to use that public listener for read-only live inventory, with normal
authentication still enforced. Adapter mTLS gateways retain the authenticated
ingress path. The gateway's named metrics listener accepts only Prometheus in
`mcp-observability`. Standalone MCPServers retain their named HTTP listener for
the configured ingress controller, same-namespace callers and runtime inventory.

The runtime API reads live inventory through each server's public MCP URL
(`status.url`), the same authenticated route a client uses, and falls back to
the server's Service only when that URL is a loopback address, as on a local
Kind install. Going through the public route keeps one path for plain gateway
servers and adapter-certificate servers, whose gateway admits only the pinned
proxy. The probe sends no credentials: an OAuth or adapter-certificate server
answers `401`, reported as `live_inventory_reason: unauthorized`, and its
declared inventory is shown instead.

That route needs egress from runtime-api to the ingress controller. Where the
MCP host resolves in-cluster to the ingress controller Service (for example a
CoreDNS rewrite, or a hairpin through the node address), a CNI that applies
policy after Service DNAT sees the Traefik pod and its TLS listener, not a
public address on 443, and the `0.0.0.0/0` rule in
`mcp-runtime-api-platform-egress` does not match.
`NetworkPolicy/mcp-runtime-api-ingress-egress` allows runtime-api to reach
Traefik pods in the `traefik` and `kube-system` namespaces (`app=traefik` or
`app.kubernetes.io/name=traefik`) on TCP 8443 only; `mcp-runtime update`
delivers it. For a Traefik that runs elsewhere, carries other labels or serves
TLS on another `websecure` port, `mcp-runtime setup` reads the namespace, pod
labels and port from the live Traefik Deployment and maintains
`mcp-runtime-api-ingress-controller-egress` for exactly that identity.
`mcp-runtime cluster doctor` reports `runtime API ingress controller egress`
when neither policy is present; a blocked probe shows as
`live_inventory_reason: unreachable` and in
`mcp_runtime_api_live_inventory_probe_failures_total{reason="unreachable"}`.

Namespace isolation is additive with those policies. `platform-default-deny`
keeps all-pod ingress denied and retains the existing explicit egress rules.
`platform-generic-workload-ingress` preserves the generic Deployment API's
existing ingress contract only for its explicit platform-managed marker and
absence of an MCPServer UID. An unmarked or predecessor-UID MCP pod does not
inherit that exception. The per-server selector includes the live server UID,
and named listeners follow each retained/candidate pod's actual port during
rollouts. Arbitrary additional administrator policies can broaden this union
and must be reviewed separately.

Existing installations need matching runtime API and operator rollouts through
the supported update/setup workflow. Runtime API startup reconciles the
canonical base and generic policies in all platform-managed workload namespaces;
the API replica remains unhealthy if that bounded startup reconciliation fails.
Operator reconciliation installs per-server rules before new serving pods.
Do not consider the boundary active until the old broad base policy has been
replaced and current UID-labelled pods/policies are reconciled. Installations
whose old namespaces lack the platform-managed marker need a supported setup
refresh preserving their existing host, TLS, registry, storage and authentication
options. These controls require an enforcing CNI; source/unit coverage does not
establish a live datapath result. A non-enforcing provider such as Kindnet does
not isolate raw listener traffic. External custom upstream endpoints must also
enforce their own network/authentication boundary.

When public TLS terminates on a reverse proxy and cluster Traefik stays HTTP,
pass `UI_REQUIRE_HTTPS=false` and `UI_FORCE_SECURE_COOKIE=true` through
`setup --env-file`; setup propagates and preserves these UI settings.
`auto` treats the inner hop's `X-Forwarded-Proto: http` as a reason to
redirect to HTTPS, which loops back through the same proxy. `UI_FORCE_SECURE_COOKIE=true`
keeps the session cookie `Secure` on that production path.

## Event path

```mermaid
flowchart LR
    Req[MCP request] --> Gateway[mcp-gateway<br/>policy + identity + trust + side effects]
    Gateway -->|forward| MCP[MCP server]
    Gateway -->|audit POST /events| Ingest
    Ingest -->|mcp.events topic| Kafka[(Kafka)]
    Kafka --> Processor
    Processor -->|batch insert| CH[(ClickHouse)]
    API[analytics-api] -->|query| CH
    UI[Platform UI] -->|read via session BFF| API
    Graf[Grafana] --> Telemetry[Prometheus, Tempo, Loki]
```

1. **Gateway evaluates the request.** Authenticates optional OAuth or a verified adapter certificate, loads policy from the operator-rendered ConfigMap, and calls the shared `pkg/policy` evaluator for allow / deny at `tools/call` time. The evaluator checks both trust and the tool's declared side-effect class.
2. **The gateway publishes one `mcp.request` event per audited attempt** on its process-local `pkg/events` bus. Audit delivery is a subscriber (`pkg/eventsink`): it queues the event and returns, and workers post it, so a slow or unavailable ingest never delays the MCP response. A full queue drops the event and counts it in `mcp_gateway_analytics_drop_total`.
3. **Ingest receives the event** on `/events`, validates the shared `pkg/events` envelope, and writes into Kafka topic `mcp.events`.
4. **Processor batches to ClickHouse.** Reads Kafka envelopes and uses `pkg/clickhouse` storage helpers to write to the event table.
5. **API exposes query surfaces.** Recent events, stats, sources, types, and filtered audit views use `pkg/clickhouse` query helpers.
6. **Trace context follows the event path.** Gateway request spans propagate to
   ingest over HTTP, continue through Kafka headers, and resume in the
   processor. Processor traces include Kafka consume spans and per-event
   ClickHouse persistence spans so a request can be followed across the
   gateway, ingest, processor, and storage handoff in Tempo. Ingest also stores
   the active `trace_id` with each event so ClickHouse rows can be linked back
   to Tempo traces.
6. **UI + dashboards consume the data.** UI renders the stream; Grafana backed by Prometheus, plus Tempo, Loki, and Promtail, cover the broader observability path.

## Storage and observability

### Resource history for sizing

The **Scrape Coverage** admin dashboard also shows node/container CPU, working
memory, filesystem consumption, network throughput, requested resources and
volume bytes. Selected-window peak panels retain startup/load observations
after collection starts. Missing data displays as **Unavailable**, never zero.
Infrastructure queries stay admin-only; tenant dashboards and bounded Explore
do not accept them.

Collection activates only after scoped-observability setup verifies a supported
enforcing network provider (Cilium, or k3s's embedded network policy controller)
and installs the shared telemetry ingress boundary
(`GRAFANA_SCOPED_USER_ACCESS=true`). Standard Kind kindnet and unknown CNI keep
collection off: authenticating a scrape does not protect data later copied into
an anonymously reachable shared Prometheus. Those installs retain the local
sampler. Clean Kind history acceptance therefore needs the enforcing-CNI setup;
an ordinary kindnet run must report missing historical series honestly.

Every 30 seconds Prometheus calls runtime-api's dedicated
`/internal/observability/resources/metrics` handler with a projected token for
the exact `mcp-observability/prometheus` ServiceAccount and
`mcp-resource-history` audience. Platform sessions, user/admin API keys, other
ServiceAccounts and caller identity headers cannot authorize it. The token is
short lived and never appears in datasource metadata or the frontend. Resource
history does not use the unauthenticated process-metrics listener.

Runtime-api reads `/stats/summary` directly from current nodes over verified
HTTPS with read-only `nodes/stats` permission. Collection grants no
`nodes/proxy`, host mount or execution access. Before sending a credential it
checks the live node UID/InternalIP, setup-provisioned certificate trust and
hostname; redirects are refused. Only numeric resource fields and Kubernetes
identity are exported, without pod configuration, environment, logs or tool
payloads. Pod requests and PVC reservations come from separate API fields.

Install or refresh with supported `mcp-runtime setup`, retaining existing host,
TLS, storage, registry and auth options:

- Named Docker Kind `setup --test-mode` pins public kubelet serving certificates.
  It also verifies the selected Kubernetes public CA against the Docker node,
  plus Kind provider ID, cluster label and node IP, to reject same-name clusters
  in another Docker context.
- Other clusters supply a trusted **public** serving CA bundle through
  `MCP_KUBELET_METRICS_CA_FILE=/path/to/kubelet-serving-ca.pem` in setup's
  environment. Serving certificates must cover each node's InternalIP and
  kubelets must enable webhook bearer authentication/authorization. Setup grants TCP 10250 egress to
  exact currently trusted node UID/InternalIP pairs, including on enforcing Cilium.
  Rerun setup after replacing nodes or changing their addresses/trust. Mixed or
  private PEM bundles are rejected; the API CA is not assumed to sign kubelets.

Setup saves public trust in `mcp-platform/mcp-kubelet-resource-trust`. Refresh
setup when nodes are added/recreated or serving trust changes; unmatched nodes
fail closed and their samples remain absent. Ordinary update preserves this
trust and delivers the fixed projected Prometheus token mount, scrape config,
RBAC and kubelet egress policy, correcting drift without changing unrelated
volumes or mounts. Setup and update share read-only discovery of at most 64
current nodes: only trusted UID/InternalIP pairs receive host CIDRs on TCP 10250.
Update rechecks trust when applying, removes stale or unrelated destinations,
and permits no kubelet destinations when trust is missing. Invalid or unreadable
trust stops planning/apply; dry-run never changes trust or policy.
It cannot invent serving trust: installations without it
need the supported setup refresh before resource samples appear. There is no
insecure TLS fallback.

Collection is bounded to eight seconds, four concurrent node requests, three
seconds and 4 MiB per kubelet response, 64 nodes and 5,000 pods/PVCs.
`mcp_resource_collection_success` and per-node success distinguish failure from
measured zero; `mcp_resource_collection_duration_seconds` records wall time.
Compare that duration and runtime-api process CPU/RSS when sizing overhead;
the latter include concurrent API work and are not wholly collection costs.

PVC reservations and provisioned capacity are **not consumed bytes**. Actual
volume history requires driver-supplied kubelet statistics. HostPath/local-path
and some CSI drivers can omit them; reports preserve that gap and retain the
read-only local `du` sampler separately. Node filesystem totals overlap image,
container and volume consumption; do not add overlapping categories.

The collector follows the [Kubernetes Summary API](https://kubernetes.io/docs/reference/instrumentation/node-metrics/)
and [kubelet stats authorization](https://kubernetes.io/docs/reference/access-authn-authz/kubelet-authn-authz/).
Serving-certificate behavior and provider IDs were checked against
[Kubernetes v1.35.0](https://github.com/kubernetes/kubernetes/blob/v1.35.0/cmd/kubelet/app/server.go)
and [Kind v0.31.0](https://github.com/kubernetes-sigs/kind/blob/v0.31.0/pkg/cluster/internal/kubeadm/config.go)
on 2026-10-17. No new collector image or host exporter is installed.

| Component | Role |
|---|---|
| **ClickHouse** | Stores the event stream with trace IDs plus materialized fields: server, namespace, team ID, cluster, human, agent, session, decision, tool name. |
| **Kafka KRaft cluster** | Three combined broker/controller nodes buffer ingest events for the processor. `mcp.events` has three partitions, replication factor three, `min.insync.replicas=2`, and ingest publishes with `acks=all`. |
| **Prometheus + Grafana** | Service metrics, scrape config, dashboards. Prometheus scrapes the platform APIs, ingest, processor, ClickHouse, gateway sidecars, and the telemetry collectors (OTel collector, Loki, Tempo, Promtail). Rules flag required targets that are absent or down and list workloads without metrics (`mcp:scrape_uninstrumented_workload:info`); gateways expose bounded `mcp_gateway_oauth_outcomes_total{outcome}`. The "Scrape Coverage" dashboard separates absent targets from healthy targets with zero traffic. |
| **OTel Collector + Tempo** | Distributed tracing pipeline. |
| **Loki + Promtail** | Log shipping and storage. |

The bundled tracing path uses W3C trace context and baggage propagation. For
batch writes, the processor emits `clickhouse.insert_event` spans under each
event trace and a `clickhouse.insert_batch` span for the batch operation. Batch
spans include Kafka topic, partition, first/last offset, and per-partition
offset ranges.

### Analytics transport security

Non-test setup encrypts the bundled analytics path even when public ingress TLS
is terminated elsewhere. Kafka broker, controller, inter-broker, ingest,
processor and topic-initialization connections require mutual TLS. Native
ClickHouse clients verify its TLS server on port 9440; its HTTPS health endpoint
uses 8443 and plaintext 9000/8123 listeners are disabled. Gateway audit delivery
uses HTTPS to ingest with verified internal trust. Traefik uses an explicit
CA-verifying ServersTransport for the ingest backend. NetworkPolicies remain
required to restrict which workloads can reach these services. Explicit
`setup --test-mode` retains the local plaintext development path.

Setup preserves the infrastructure signing CA in `cert-manager/mcp-runtime-ca`
and publishes only public CA certificates in `mcp-analytics-ca` ConfigMaps.
This infrastructure signer is separate from the dedicated production workload
identity issuer. Six cert-manager leaf Certificates cover Kafka, ClickHouse,
ingest HTTPS and the three Kafka client identities; `mcp-analytics-keystore`
holds the PKCS12 password. Certificate approval policies must continue allowing
these infrastructure requests as well as the dedicated workload issuer.
Private keys stay in Secrets and never enter the public ConfigMaps.

Keep encrypted off-cluster backups of the CA Secret, service certificate
Secrets, keystore password and persistent data before changes. A missing CA
behind an existing issuer, an unhealthy CA, or an existing plaintext Kafka
quorum stops setup. There is no automatic in-place quorum conversion: back up,
prepare a fresh TLS installation with the supported setup workflow, restore
the data and verify recovery before retiring the previous installation.
Release manifests require this transport wiring before ordinary image updates;
the updater reads the installed configuration and refuses legacy plaintext
wiring before making changes. Explicit test-mode installations are exempt.

Leaves last 90 days and renew 15 days before expiry. Go clients and ingest HTTPS
reload mounted leaf key pairs for new TLS connections. Restart Kafka and
ClickHouse in a controlled rollout after leaf renewal so their Java/OpenSSL
listeners use renewed material before expiry. Root rotation requires a planned
overlap of public trust, leaf reissuance and client/server restarts; it is not
automated. Preserve the previous encrypted trust material for rollback until
old identities are retired. These settings encrypt the analytics path; other
control-plane HTTP services still rely on their documented authentication and
network boundaries.

### Gateway upstream bounds

Each gateway has a dedicated upstream connection pool (128 idle connections,
90-second idle expiry and a five-second TLS handshake timeout). Admission is
immediate: at most 128 active RPCs and 32 GET session streams/HTTP upgrades.
Excess requests receive HTTP 429 with `upstream_backpressure` before dispatch;
the gateway never rejects an already-executed tool merely because its response
uses SSE. A streaming POST remains an active RPC within that budget. Long-lived
GET streams cannot consume the RPC budget or force RPCs to wait for a connection
slot. These are per-gateway bounds, not a cluster-wide rate limiter.

Upstream headers have a 30-second bound. Unary responses also have a 30-second
total deadline through their body. Since MCP clients advertise both JSON and SSE
in Accept, the actual response Content-Type selects the body behavior: SSE and
upgrades have no body deadline and remain tied to client cancellation. If a
timeout happens after headers were sent, the gateway aborts the partial HTTP
response; it cannot rewrite its status to 504. Audit retains `upstream_timeout`
and the actual response status, and finalizes even on that abort.

Five consecutive connection/timeout or 502/503/504 failures open the upstream
circuit for five seconds. Requests then fail before dispatch with HTTP 503 and
`upstream_unavailable`. After the cooldown exactly one probe is allowed; success
restores traffic and failure reopens the circuit. Old in-flight completions
cannot close a newer open circuit. Client cancellations do not count as failures.
Both capacity and circuit rejections are audited with distinct reasons. Policy
decision counters still describe authorization, so these operational failures
do not become grant-denial counts.

Headless regression coverage uses real local HTTP servers: stalled unary bodies,
SSE lifetimes, eight held-open GET streams alongside 100 RPCs, capacity rejection,
half-open recovery, stale completion and abort/audit handling. This is bounded
functional concurrency coverage, not a staging load test or production sizing.

### Follow one MCP request

The synchronous path is **Traefik → central gateway → MCP gateway → MCP server →
external API**. A server on another ingress class or without the sidecar has no
central gateway hop.
The console path is separate: Traefik → UI / Platform API / Runtime API. Do not
add control-plane services to a tool-call trace when that request never calls them.

| Hop | Instrumentation | Evidence |
|---|---|---|
| Bundled Traefik 3 | OTLP HTTP exporter and JSON access logs | Routing duration and status; headers are dropped from access logs |
| Central gateway | W3C `traceparent` passed on to the sidecar; one structured log line with `trace_id` for each request it rejects | Whether the request was rejected before the sidecar, and why. Its denials are not audit events |
| Gateway | Incoming HTTP span; `gateway.inspect`, `gateway.policy`, `gateway.auth`, `gateway.authz`, `gateway.upstream` | Time spent at each executed stage; denials stop before upstream |
| Outgoing HTTP | W3C `traceparent`; DNS/connect/TLS/first-byte events | Connection reuse and cold-connection delays without recording credentials |
| Instrumented MCP server | Incoming HTTP plus MCP method/tool spans | Execution inside the server rather than only the gateway's localhost wait |
| Analytics | `gateway.analytics.dispatch` with `mcp.async=true`, then ingest/Kafka/processor | Audit delivery after the client response; not client latency |

Use the gateway incoming HTTP span for gateway-observed client latency. A whole
trace can continue through asynchronous analytics after that span ends. The
client's own latency also includes the network and any edge hop before the gateway.

The operator supplies standard OTEL endpoint/service defaults to MCP workloads
when a gateway collector is configured, preserving explicit workload values.
This does **not** instrument arbitrary images: an SDK must accept trace context
and export spans. The shipped Go OAuth example demonstrates HTTP, method/tool
and failure spans, with trace/span IDs in completion logs. Third-party servers
need equivalent SDK instrumentation, including their outbound API clients.
Separate OAuth authorization providers require their own instrumentation and
release; a token refresh does not pass through the MCP server's tool handler.

Setup adds OTLP flags to explicitly versioned Traefik 3 deployments and preserves
existing flag values. `MCP_TRAEFIK_OTLP_ENDPOINT` selects a reviewed external
collector; otherwise it uses the managed collector. Externally managed Traefik 2
controllers need an operator-managed upgrade before OTLP configuration; setup
never silently upgrades a distribution's controller. The repository-managed
controller is pinned to Traefik 3.7.14 (upstream release reviewed 2026-10-13).

An external Nginx is optional. Forward `traceparent` and `tracestate` to Traefik
and enable the Nginx OpenTelemetry module if that edge should appear as a span.
Without instrumentation it remains an unmeasured hop; forwarding a header alone
does not create an Nginx span. Log correlation must omit authorization/cookies
and query strings. Trace IDs identify diagnostic context, never authorization.

In Grafana, open the request's trace ID in Tempo and use the same ID to locate
related Loki logs and audit records. Verify collector/scrape coverage before
interpreting missing data as zero activity. Normal traces/logs contain method,
status, reason and duration, **not** MCP arguments, results or bearer tokens.
Raw payload snapshots are a separate explicit debugging feature, not something
that can be reconstructed from a trace ID alone.

## Service HTTP reference

In local test mode, Traefik usually exposes these HTTP services through
`http://localhost:18080/`. Inside the cluster, call the service DNS names
directly.

For the local build, push, and rollout loop while editing `services/`, see
[Iterate on one platform service](contributor/service-iteration.md).

`api` accepts `API_KEYS`, with admin elevation only for keys also listed in
`ADMIN_API_KEYS`. `ingest` accepts ingest-scoped `INGEST_API_KEYS`, with legacy
fallback to `API_KEYS`, and optional OIDC JWT validation when configured.
For local `setup --test-mode` clusters, setup seeds two email/password logins:
`test@mcpruntime.org` / `test@123` with role `user`, and
`admin@mcpruntime.org` / `admin@123` with role `admin`.

| Surface | Public path in dev | In-cluster service | Notes |
|---|---|---|---|
| **UI** | `/` | `mcp-ui:8082` | Browser app and server-side auth/OIDC upstream to platform-api. Traefik routes `/api/v1/*` directly to the API services. |
| **platform-api** | `/api/v1/auth/*`, `/api/v1/users`, `/api/v1/user/api-keys`, `/api/v1/registry/authz`, `/api/v1/admin/namespaces`, `/api/v1/admin/audit` | `mcp-platform-api:8080` | Login, identity, user API keys (Postgres), registry forwardAuth, admin namespaces/audit. Other `/api/v1/admin/*` prefixes route to runtime-api. |
| **mcp-auth-server (opt-in)** | `/mcp-auth/*` | `mcp-auth-server:8080` | Optional bundled OAuth authorization-server fixture; setup deploys it only when explicitly enabled. |
| **runtime-api** | `/api/v1/runtime/*` (servers, tools, grants, sessions, adapter sessions/certificates, observability), `/api/v1/deployments/*`, `/api/v1/dashboard/*` | `mcp-runtime-api:8084` | Runtime governance, registry push, dashboard summary. |
| **analytics-api** | `/api/v1/stats`, `/api/v1/events`, `/api/v1/sources`, `/api/v1/event-types`, `/api/v1/analytics/*`, `/api/v1/user/analytics/*` | `mcp-analytics-api:8085` | ClickHouse query surfaces. All except `/api/v1/user/analytics/*` are admin-only. |
| **Ingest** | `/ingest/events` | `mcp-ingest:8081/events` | Event intake used by `mcp-gateway`. Local path-based ingress strips `/ingest`. A public-host install does not publish this route; gateways call the in-cluster Service. |
| **Grafana** | `/grafana` | `mcp-ui:8082` → `mcp-runtime-api:8084` → `grafana:3000` | Platform-session SSO. Tenant requests use the fixed, live-server-authorized query boundary (metrics and container logs); admins retain unfiltered datasource access. Direct Grafana ingress is blocked by NetworkPolicy. |
| **Prometheus** | Not exposed | `prometheus:9090` | Internal metrics backend and Grafana datasource. Use a temporary `kubectl port-forward` only for backend debugging. |
| **MCP gateway sidecar** | per-server route, for example `/oauth-example-go-2025-11-25-gateway/mcp` | pod-local sidecar port | Enforces policy and forwards to the MCP server container. |

### Grafana access

After a complete setup on a supported enforcing network provider (Cilium, or
k3s with its embedded network policy controller), the platform session signs the
user into Grafana: an administrator or a tenant who may see a server needs no
separate Grafana credential. Other providers retain admin-only Grafana with its
existing login and admin forward-auth gate; its auth proxy stays disabled.
Signed-out Grafana page navigations redirect to platform sign-in with a
validated same-origin return path. After platform administrator sign-in, the
browser returns to Grafana, where the separate Grafana login still applies.
Denied API calls keep their JSON 401 response.
Administration → Requests opens `/grafana/explore`; admins retain access
to Prometheus, Loki, and Tempo without tenant filters. Server cards link eligible
viewers to the provisioned **MCP Server** dashboard. Panels 2–5 show one-hour
tools/call rate, policy deny count, tools/call p95, and allowed upstream 5xx rate.
Every generated URL includes the immutable server UID.

Setup provisions the dashboard and datasources before Grafana and enables its
auth proxy. UI forwards only the platform session's stored credential to
runtime-api, which reauthenticates every request and supplies the Grafana
identity. Client-provided identity, organization, authorization, and Grafana
session-cookie headers are discarded. Grafana never issues a browser login
cookie through this path, so platform logout also removes Grafana access.
Writes require the configured exact public Origin; `UI_PUBLIC_ORIGIN` defaults
to `http://localhost:18080` locally and setup derives it from the public host and
TLS options. Custom frontends must set their actual origin, including port.
Grafana HTML uses its native response-specific nonce Content Security Policy;
the console keeps its separate policy. A missing Grafana policy fails closed.

Tenant dashboard and Explore requests support only the four fixed Prometheus
queries and one fixed Loki log query, all supplied by runtime-api for currently
observable servers. The log query is exactly
`{namespace="<ns>",app="<server>",server_uid="<uid>"}` as a bounded range query
(at most 500 lines, caller options discarded); any added matcher, regex, line
filter, pipeline, metric function or second selector is rejected, and the
**MCP Server** dashboard has a **Container logs** panel that sends it. Loki's
label and index feeds answer empty locally, so tenant Explore cannot browse
other servers' labels. Unknown or
edited PromQL or LogQL, expression datasources, arbitrary datasource proxy/resource
requests, Grafana Live, snapshots, rendering, query history, and every Tempo
query are rejected. This is deliberately bounded Explore access:
opening Explore does not grant unrestricted PromQL/LogQL authoring. Tenant
container logs are also available in the server detail through its fixed Loki
endpoint. Traces are not available through Grafana: Tempo is single-tenant and
Grafana returns whole traces, which can include spans from other servers when one
caller talks to several of them. Tenants read traces through the platform
instead (see "Tenant traces" below); unrestricted observability remains
admin-only. The exact
native alert-rules, correlations, metric metadata, metric-name and label feeds
return empty platform-owned responses. Exemplars likewise return no samples;
their expressions require the same authorization, except Grafana's literal
`test` capability probe, which never queries a backend. No tenant auxiliary
feed reads a global store. Native query-history and Live calls remain denied,
so Explore does not save query history or open a Live connection.
Bundled Grafana itself runs with Grafana Live disabled
(`GF_LIVE_MAX_CONNECTIONS=0`), so dashboard pages do not attempt the
`/grafana/api/live/ws` websocket for any role; `mcp-runtime update` applies the
setting to an existing installation and restarts Grafana.

Grafana basic authentication remains enabled only for pod-local diagnostics and
credential recovery (`mcp-runtime ops grafana check` and
`mcp-runtime ops grafana reset-admin-password --yes`). Browser Basic credentials
are discarded by the session proxy. Keep Grafana credentials private.

### Tenant traces

`GET /api/v1/runtime/observability/traces?namespace=<namespace>&server=<server>`
lists recent traces for one server, and adding `&trace_id=<id>` returns that
trace's spans. Tempo is single-tenant, so the API enforces isolation itself:

- The search expression is built from the authorized server's namespace and UID
  (`{resource.service.namespace="<ns>" && resource.mcp.server.uid="<uid>"}`);
  caller text never reaches Tempo, and `trace_id` must be 16 or 32 hex digits.
- The operator stamps `mcp.server.uid` (with `service.namespace`) on every
  exporting container's `OTEL_RESOURCE_ATTRIBUTES`. The UID is immutable and
  unique per instance, so a reused name never shows an earlier server's spans.
- A trace is returned only after its spans are filtered to resources carrying
  exactly this server's UID. Spans of other servers, platform callers, and
  anything without the attribute are dropped, and a trace with none of this
  server's spans is "not found", so a trace ID cannot be probed.
- Search results are rebuilt from the matched spans only; Tempo's trace-wide
  root service and root operation names are never copied.

Servers whose pods were created before the operator stamped the UID export
spans without it; the operator rolls them on its next reconcile after an
update, and until then their traces appear empty. Runtime-api reaches Tempo on TCP 3200 under
the same scoped telemetry policy (`TEMPO_API_URL` overrides the in-cluster
address). The console does not render traces yet.

### Scoped Grafana migration

Existing installs must refresh setup using the CLI built from the target release or source and the
same host, TLS, storage, registry, and mcp-auth choices used to install them.
For the contributor Kind cluster, the supported refresh is:

```bash
./bin/mcp-runtime setup --test-mode --ingress-manifest config/ingress/overlays/http
```

For public installs, follow the existing deployment runbook and repeat its
`mcp-runtime setup` invocation with the installation's original options. Review
the target and preserve certificates and the mcp-auth choice. Do not substitute
manual ingress, Secret, or database edits.

Setup keeps `GRAFANA_SCOPED_USER_ACCESS=false` while applying the new session
route, Grafana auth proxy, and `23-scoped-observability-networkpolicy.yaml`.
With verified policy capability it removes the old direct Grafana ingresses,
waits for workload readiness, then
enables the flag and rolls runtime-api. A partial setup leaves tenant access
disabled. `update` skips just the two scoped Grafana policies on an admin-only
installation and includes the reason in its plan; unrelated updates continue.
For an installation claiming the scoped feature is enabled, update refuses
policy apply before any mutation if the auth-proxy/session-route migration is
incomplete. Update never enables the flag or auth proxy.

Two providers are supported. The first is a fully current, ready and available
`kube-system/cilium` DaemonSet with a `cilium-agent` container and
`kube-system/cilium-config` explicitly setting `enable-k8s-networkpolicy=true`
and `enable-policy=default` or `always`, without disabling argument/environment
overrides. The current agent revision must run `cilium-agent` with explicit
`--enable-policy=default` (or `always`) and `--enable-k8s-networkpolicy=true`;
configuration intent alone is insufficient because config sources can be stale
or overridden. Setup checks those live capabilities before enabling proxy auth;
there is no boolean bypass. [Cilium policy enforcement modes](https://docs.cilium.io/en/stable/security/policy/intro/)
and [agent readiness checks](https://docs.cilium.io/en/stable/network/kubernetes/troubleshooting/)
describe the underlying capability. This check establishes supported configured
capability; live traffic tests still verify the deployed network boundary. Setup
also discovers the Kubernetes API Service and its ready EndpointSlice backends
for runtime-api egress. A kubeconfig loopback tunnel is not an in-cluster API
destination; the backend rules use only the discovered IPs and TCP ports.
[Cilium CIDR matching for API servers](https://docs.cilium.io/en/stable/security/policy/layer3/#selecting-pods-or-nodes-with-cidr-ipblock)
describes the fixture's `policyCIDRMatchMode: [nodes]` requirement.
The option keys, environment names, and argument binding were checked against
[Cilium v1.20.3 option source](https://github.com/cilium/cilium/blob/v1.20.3/pkg/option/config.go)
and [agent flags](https://github.com/cilium/cilium/blob/v1.20.3/daemon/cmd/daemon_main.go)
on 2026-10-17. Setup also refuses other ingress policies that could select the
telemetry backends and existing native Cilium policy resources. Clusters using
those policy extensions remain admin-only until their query boundary has a
supported isolation review; setup does not remove or weaken their policies.
Before proxy auth starts and again before tenant activation, the installed
telemetry policy must exactly match this release's source.

The second is k3s's embedded network policy controller. It has no workload to
inspect, so setup reads each node's `k3s.io/node-args` annotation and accepts it
only on positive evidence: every node carries the annotation, no node passes
`--disable-network-policy` (any value other than `false`), and no node passes
`--flannel-backend=none` (a replaced CNI's policy behavior is not verified).
A default k3s install satisfies this with no change. A node missing the
annotation, an unreadable annotation, no nodes, or any of the above keeps tenant
access and the auth proxy off. When Cilium is installed its own rules decide, and
k3s evidence never rescues an unready Cilium. This reads configured intent only:
settings made some other way are invisible, and live traffic tests still verify
the deployed network boundary, so run the network boundary check on the cluster
before relying on it. The Cilium refusal of native Cilium policy resources applies
only when Cilium is the provider.

Standard Kind kindnet does not enforce these policies. Kindnet, unknown
providers, k3s with the controller disabled or flannel replaced, and
unready/disabled Cilium keep both tenant access and Grafana auth
proxy off, retain the admin-gated route, and print migration guidance. Setup
does not install a CNI. A Kind-only API test cannot prove the network boundary.
Only runtime-api may reach Grafana's auth-proxy listener. Shared Prometheus,
Loki, and Tempo endpoints admit only the declared platform, collector, and
scraper peers. Tenant workloads and ingress controllers cannot reach those
services directly. Preserve these ingress policies; a separate broad allow
policy is additive and can defeat isolation.

### Scoped user observability

The Servers workspace links to gateway metrics only for MCP Servers with
`spec.gateway.enabled: true`. Standalone servers without the gateway have no
gateway scrape target, so the UI omits their metrics and the runtime API rejects
gateway observability queries for them. For gateway-enabled servers, links
include the selected server's namespace, name, and immutable UID. Shared-catalog
viewers keep the card and connect configuration; only the publishing user or an
admin receives observability. Team members receive their team-server observability.

The API checks the live `MCPServer` before returning links or querying
Prometheus. Normal users are limited to their team namespaces or explicitly
caller-owned catalog servers. Their server detail page also shows recent Loki
logs scoped to the authorized server namespace, workload label, and object UID.
After the supported setup migration, the same principals receive bounded Grafana links.
Authorization happens at the datasource request boundary, never in a dashboard
variable or caller-supplied header.

Authorized server cards and details show a fixed one-hour metrics summary:
`tools/call` rate and p95, allowed-call HTTP 5xx rate, policy deny count, and the
slowest tool name only after ClickHouse contains at least five allowed
`tools/call` rows for that tool, current UID, and hour; the largest observed p95
selects the name. Missing or unlabelled historical rows never supply a name. Cards fetch summaries only as they
approach the viewport and share the detail view's short-lived query cache.
Runtime-api builds these PromQL queries from the live server identity and
returns numeric results; callers cannot submit PromQL. The dashboard and
bounded Explore path use the same fixed one-hour queries and repeat live server
authorization for every target in a batch.

The operator sets `mcpruntime.org/server-uid` on stable and canary pods.
Prometheus and Promtail copy it into `server_uid`, and runtime-api includes the
live object's UID in every scoped telemetry query. Reusing a deleted server's
name therefore does not expose its predecessor's logs, metric values, or tool
names. Deploy the matching operator and collector configurations together;
historical telemetry without the UID label is excluded, and existing workloads
must reconcile onto the labelled pod template before new telemetry appears.

Prometheus requests use
`/api/v1/runtime/observability/prometheus/query?namespace=<namespace>&server=<server>&query_id=<id>`.
The `query_id` is allowlisted (`up`, `request_rate`, `deny_rate`,
`latency_p95`, `upstream_5xx_rate`); `up` remains available only for explicit legacy
API links. Arbitrary PromQL is never accepted. `PROMETHEUS_API_URL`
defaults to `http://prometheus.mcp-observability.svc:9090/prometheus`.

The Prometheus query API link form depends on the caller. Requests that arrive
through the UI session proxy (`x-mcp-source: ui`) get
`/api/ui/v1/runtime/observability/...` links. That same-origin proxy forwards
the signed-in platform session to runtime-api. Direct API and CLI callers get
`/api/v1/runtime/observability/...` links, which they call with their own API
key or bearer token. Both paths apply the same runtime-api authorization and
tenant checks. The session proxy allowlists only the fixed query routes.

Server logs use
`/api/v1/runtime/observability/logs/query?namespace=<namespace>&server=<server>`.
The API constructs a fixed Loki selector from the live authorized MCPServer's
namespace, workload name and immutable UID; caller-supplied LogQL is not
accepted. By default it returns at most 100 lines from the last hour. Optional
`since` (Go duration), `start`/`end` (RFC3339 with timezone) and `limit` select a
bounded window: at most 24 hours and 500 lines. `since` and `start` conflict;
with only `end`, the default window is its preceding hour. An omitted end uses
server time. An explicit end up to five minutes ahead is resolved down to server
time; later ends fail. Invalid, duplicated or unsupported parameters are rejected
before querying Loki. Upstream and encoded-response sizes remain bounded.

Responses retain `entries` and identify the resolved `start`, `end`, `limit`,
`returned` and whether the limit was reached. A reached limit is not proof of
additional lines. Empty results do not distinguish quiet traffic, retention,
or missing collector labels. A missing live server UID fails closed; selectors
never fall back to namespace/name without the UID.

Owners and current team members can also read standalone-server container logs
through this REST API and the CLI without `--use-kube`. The gateway capability
requirement remains on metrics, links, traces and Grafana queries. Standalone
UI/Grafana log controls are not added by this change. Existing UI requests use
the session proxy route under `/api/ui/v1/runtime` and retain the default window.
The numeric summary uses
`/api/v1/runtime/observability/metrics?namespace=<namespace>&server=<server>`;
the endpoint applies the same owner/team authorization and fixed-query policy.

The bundled dashboard is provisioned at `/grafana/d/mcp-server/mcp-server` and
uses the scoped session path after a supported setup migration. To use another
admin dashboard on an unmigrated admin-only installation, set
`GRAFANA_SERVER_DASHBOARD_URL` to a URL template containing `{namespace}` and
`{server}`. Tenant access always uses the bundled fixed-query dashboard rather
than an arbitrary template. Its panels 2–5 correspond to the fixed metric links
above; dashboard variables alone never authorize a datasource request.

The bundled Prometheus uses read-only Kubernetes discovery for annotated
MCPServer Services and scrapes the gateway sidecar `/metrics` endpoint.
Gateway metrics include request totals, policy decisions, latency, request and
response bytes, in-flight requests, and policy reload state. HTTP and MCP method
labels are normalized to bounded sets to prevent attacker-controlled label
cardinality.

The platform-api, runtime-api, analytics-api, ingest, and MCP gateway also
export `mcp_request_total`, `mcp_request_errors_total`, and the
`mcp_request_duration_seconds` histogram. Labels are `service`, `operation`,
`status`, and `server`; API operations use registered route patterns and the
gateway uses its allowlisted MCP method names. Errors count server responses
(HTTP 5xx). These Grafana queries show p50, p95, and p99 latency by service
and operation:

```promql
histogram_quantile(0.50, sum by (le, service, operation) (rate(mcp_request_duration_seconds_bucket[5m])))
histogram_quantile(0.95, sum by (le, service, operation) (rate(mcp_request_duration_seconds_bucket[5m])))
histogram_quantile(0.99, sum by (le, service, operation) (rate(mcp_request_duration_seconds_bucket[5m])))
```

runtime-api also exports `mcp_runtime_api_live_inventory_probe_failures_total`
with one `reason` label (`unauthorized`, `unreachable`, `timeout`,
`protocol_error` or `unavailable`, the same values as `live_inventory_reason`).
It counts a failed live inventory probe once per server per 30-second cache
cycle, and only while something reads that server, so it follows servers that
are being looked at rather than request volume. Each counted failure also writes
one log line, `live inventory probe failed namespace=… server=… reason=…
detail=…`; `detail` is the HTTP status or the transport error and never the
URL or the response body. A steady `unauthorized` count is expected for OAuth
and adapter-certificate servers; `unreachable` points at DNS, TLS or a
NetworkPolicy between runtime-api and the ingress controller:

```promql
sum by (reason) (increase(mcp_runtime_api_live_inventory_probe_failures_total[15m]))
```

### Auth model

| Service | Auth behavior |
|---|---|
| **platform-api** | `/health` and `/ready` are open (`/ready` returns `503` when Postgres is unreachable). Authenticated `/api/v1/*` identity, admin, and registry routes accept `x-api-key`, user-generated API keys, platform JWT bearer tokens (audience `platform-api`), or OIDC JWT bearer tokens when OIDC is configured. Only keys listed in `ADMIN_API_KEYS` get admin role. Registry forward-auth (`/api/v1/registry/authz`) keeps admin credentials global and allows normal user credentials only on repository paths scoped to the caller's team slug or team namespace. Token-gated `/internal/*` serves runtime-api and analytics-api. |
| **runtime-api** | `/health` and `/ready` are open (`/ready` returns `503` until the Kubernetes client is available). `/api/v1/runtime/*`, `/api/v1/deployments`, and admin operations routes accept platform JWTs (audience `runtime-api`) or scoped API keys via `pkg/passport`. `/api/v1/dashboard/summary`, `/api/v1/runtime/components`, `/api/v1/runtime/actions/restart`, and the `/api/v1/admin/*` routes require the admin role. |
| **analytics-api** | `/health` and `/ready` are open (`/ready` returns `503` when ClickHouse is unreachable). `/api/v1/events`, `/api/v1/stats`, `/api/v1/sources`, `/api/v1/event-types`, and `/api/v1/analytics/usage` require the admin role because they return unscoped cluster-wide data. `/api/v1/user/analytics/usage` is the non-admin path and is scoped to the caller's team namespaces. Both accept platform JWTs (audience `analytics-api`) or scoped API keys. |
| **ui** | `/auth/login` creates an HttpOnly UI session from `api_key`, `id_token`, or `email`/`password`. Authenticated dashboard requests use same-origin allowlisted `/api/ui/v1/*` routes; the UI exchanges its stored platform bearer for the fixed destination audience or injects the stored API key, and never returns credentials to the browser. All other `/api/v1/*` calls go through Traefik ingress to the owning API service. `/auth/admin-check` accepts admin UI sessions or keys from `ADMIN_API_KEYS`; it falls back to `API_KEYS` only when the explicit legacy dev/test fallback is enabled. Allowlisted cookie-backed writes require the session CSRF token and origin validation before exchange. |
| **ingest** | `/live`, `/ready`, and `/health` are open. `/events` accepts `x-api-key` from `INGEST_API_KEYS`, legacy `API_KEYS`, configured OIDC, or an approved projected ServiceAccount token. Projected-token callers' audit attribution is bound to the verified workload; service-key and OIDC callers keep their trusted contract. Verified identities are cached for up to 60 seconds. Missing authentication configuration refuses startup; the intake middleware also denies every request when unconfigured. |
| **processor** | No data API. It exposes metrics and a simple health check on the metrics port. |
| **mcp-gateway** | No admin API. It authenticates MCP requests according to the rendered server policy and exposes Prometheus metrics at `/metrics`. |
| **mcp-auth-server (opt-in)** | OAuth metadata, authorization, registration, token, and JWKS endpoints are provided by the bundled authorization-server image. Runtime does not place governance decisions in this service. |

Login lockout and audit IP attribution use the socket peer by default. To retain
client IPs behind ingress, configure `MCP_TRUSTED_PROXY_CIDRS` on the UI and API
services with comma-separated, precise ingress/proxy CIDRs (at most 32). Trust
only proxies that append their actual peer or replace untrusted forwarding
headers; do not trust whole tenant pod networks. The resolver walks
`X-Forwarded-For` from right to left and stops at the first untrusted address,
so a caller cannot choose a forged leftmost prefix. An untrusted socket peer,
malformed chain/configuration, oversized chain, or trust-all `/0` configuration
uses the socket peer. IPv4 and IPv6 are supported. With no configuration,
clients behind one proxy share its rate-limit bucket; NAT clients likewise
share their public address. No forwarding header alone establishes trust.
Set this environment variable when running the supported `mcp-runtime setup`
refresh with the installation's existing host/TLS/storage/authentication options;
setup persists it in the shared ConfigMap and preserves it on reruns. Use
`MCP_TRUSTED_PROXY_CIDRS=none` during setup to disable previously configured
forwarding trust. Ordinary updates preserve the setting; there is no implicit
trust for cluster pod ranges.

Public runtime `/health` retains HTTP 200/503 and a boolean `ok` only; `/ready`
returns generic availability messages. Initialization diagnostics remain in
operator-controlled service logs rather than unauthenticated probe responses.

### API services

Traefik routes `/api/v1/*` by path prefix to three HTTP services. There is no `/api/*` compatibility
layer. Each service publishes `GET /api/v1/openapi.yaml` and uses `pkg/apikit`
stable error envelopes.

| Service | Deployment | Port / metrics | Owns |
|---|---|---|---|
| **platform-api** | `mcp-platform-api` | 8080 / 9090 | Postgres identity, auth, admin, registry forward-auth, `/internal/*` |
| **runtime-api** | `mcp-runtime-api` | 8084 / 9094 | MCPServer governance, grants/sessions, deployments, dashboard summary |
| **analytics-api** | `mcp-analytics-api` | 8085 / 9095 | ClickHouse events, stats, usage analytics |

JWT `aud` values: `platform-api`, `runtime-api`, `analytics-api` (`pkg/passport`).
Tokens are signed with ES256. Only platform-api receives the private key
(`JWT_SIGNING_KEY`); runtime-api and analytics-api receive only public keys
(`JWT_VERIFY_KEY`) and pin the algorithm, so a compromised backend can verify
tokens but cannot mint them. Each token carries a `kid`, and the verification
set may hold several keys so a rotation overlaps; see
[platform token keys](https://github.com/tavric-labs/mcp-runtime/blob/main/hack/deploy/reference/platform-token-keys.md).
Password and OIDC login issue a token with only `aud: ["platform-api"]`.
Clients keep sending that one token to the platform gateway. On runtime and
analytics routes, Traefik calls a fixed-target platform exchange handler and
replaces the upstream bearer with a single-audience token valid for at most
60 seconds, capped by the source token's expiry. Direct runtime/analytics API
calls reject the login token. Each API rejects expired or multi-audience JWTs;
an exchanged token cannot authenticate to another API or be exchanged again.
Runtime-api and analytics-api verify that token locally and do not call
platform-api to re-read the account on each request, because the exchange
refreshed it moments earlier for that same request. A deactivated account or
changed membership therefore takes effect at the next exchange, and a token
already minted stays valid for at most those 60 seconds. User API keys are
still resolved by platform-api on every call so a revoked key fails at once.

The internal `/internal/auth/exchange/runtime` and
`/internal/auth/exchange/analytics` handlers authenticate the platform user
bearer and refresh the current account/memberships before minting. Their target
never comes from forwarded headers, a query, or a caller-selected URL. Public
ingress does not publish these paths. Unlike other `/internal/*` APIs, exchange
uses the source bearer rather than `INTERNAL_AUTH_TOKEN`; the gateway and UI
do not receive that broad service secret. API keys retain the destination
API's existing service/user-key rules and never become human JWTs. Anonymous
requests are rejected by the backend.

The UI's server-side session proxy calls the same fixed-target exchange before
reaching the APIs through their internal Service DNS. Tokens stay in the
server-side session/proxy, and cookie-backed writes still require CSRF checks
before exchange. The CLI needs no audience selection. Its legacy duplicate
credential headers are normalized at the exchange boundary: a verified human
bearer is removed from `X-Api-Key`, and only the scoped bearer reaches the
destination; static keys retain only their API-key header.

Upgrade the platform, runtime, analytics and UI images together with the
matching Traefik dynamic configuration and split Ingress routes. Existing
multi-audience login sessions must sign in again. Existing installs should
refresh the platform with supported `setup` using their original configuration
before resuming traffic. Release bundles advertise `requiresAudienceExchange`;
ordinary `update` then checks real split routes, their middleware ordering,
and each active Traefik controller's mounted exchange configuration before any
cluster write. It refuses an unmigrated install with the supported setup
refresh instruction (order and recovery steps:
[troubleshooting](troubleshooting.md#update-refuses-token-audience-setup-migration-required)). A configuration flag alone cannot satisfy this check;
an image-only update never migrates Ingress rules.
Run the `audience-isolation` Staging stage or the Kind `api-platform` request
flow to verify real gateway replacement, direct-service rejection and the
password-backed CLI/UI paths before accepting the rollout.

Route tables and request bodies live in [API reference](api-reference.md). Per-service
OpenAPI specs: `services/platform-api/openapi.yaml`,
`services/runtime-api/openapi.yaml`, `services/analytics-api/openapi.yaml`.
Per-service CI runs OpenAPI response validation tests against those specs.
Adopt consumer-driven contracts (Pact) only when external clients or independently
released teams start consuming these APIs.

Restart request body examples (runtime-api admin operations):

```json
{"component": "platform-api"}
```

```json
{"all": true}
```

Grant/session apply bodies and CRD field details are in the
[API reference](api-reference.md#runtime-governance-api).

#### Team intent journal for development

Set `PLATFORM_TEAM_INTENT_JOURNAL=true` on every Platform API replica in a
disposable environment to exercise durable team intent. Use a direct PostgreSQL
connection and a Platform API database role that can create and migrate the
journal and River schemas.
Team creation records an opaque desired revision and enqueues its River job in
the same PostgreSQL transaction as the team, namespace record, and owner
membership. Soft deletion records a new revision and job in the same
transaction as the tombstones. Each job includes the team and revision IDs,
plus the request ID and W3C trace context when available.

The journal also supports durable team-create acceptance operations for the
HTTP 202 cutover tracked in #873. An authenticated actor's replay key identifies
one normalized request: retries return the same team, operation, and revision;
reusing the key for different input is a conflict. The accepted team contents
remain available after later intent changes. Operation, revision, and River job
IDs are distinct, and all acceptance records commit with the team and queue job
or roll back together. Only a hash of the replay key is stored.

Worker fencing and receipts advance operation execution state. A successful
operation means that the bounded projection step was applied; namespace health
still comes from the independent observer. Raw backend diagnostics and replay
keys are excluded from operation responses. This is the acceptance foundation;
public team routes remain synchronous until their separate route cutover.

The Runtime API continues synchronous namespace provisioning and Traefik
cleanup by default. In isolated development or disposable clusters, opt-in
background components on `mcp-runtime-api` can exercise durable reconciliation
and independent status observation against Platform API's `/internal/team-intents`
endpoints:

- `RUNTIME_TEAM_INTENT_WORKER=true` starts the River worker on schema
  `team_intent_queue` / queue `team_namespace` (requires
  `RUNTIME_TEAM_INTENT_QUEUE_DATABASE_URL`, `PLATFORM_API_URL`,
  `INTERNAL_AUTH_TOKEN`, and Kubernetes access). Each execution claims a
  monotonic per-team fence, enforces namespace `mcpruntime.org/team-id`
  ownership and safe adoption of soft-deleted prior incarnations, removes only
  the Traefik watch on delete while retaining the namespace, and records a
  fenced receipt without fabricating success on failure.
- `RUNTIME_TEAM_INTENT_OBSERVER=true` starts the independent Kubernetes status
  observer using a `SharedInformer` on `mcpruntime.org/managed=true` namespaces
  plus periodic freshness verification. It acquires a monotonic observer lease
  (`RUNTIME_TEAM_INTENT_CLUSTER_KEY`, default `default`) and records observed
  health (`Ready`, `Degraded`, `Deleted`, etc.) without mutating desired
  intent, execution receipts, or River jobs.

Use a fresh disposable database for worker experiments so earlier unconsumed
test jobs are not executed unexpectedly after a cutover. Request-path cutover
and UI/CLI surfacing are tracked in
[#873](https://github.com/tavric-labs/mcp-runtime/issues/873).

### UI service

`services/ui` runs on `PORT` (default `8082`). It serves static assets and
wraps API auth for browser users. Login talks to platform-api via `API_UPSTREAM`.
Allowlisted dashboard GETs are proxied to runtime-api via `RUNTIME_UPSTREAM`
(default `http://mcp-runtime-api.mcp-platform.svc.cluster.local:8084`) or
analytics-api via `ANALYTICS_UPSTREAM`
(default `http://mcp-analytics-api.mcp-observability.svc.cluster.local:8085`).
`API_UPSTREAM` defaults to `http://mcp-platform-api.mcp-platform.svc.cluster.local:8080`.

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/health` | UI health. |
| `GET` | `/config.js` | Runtime browser config: API base, default namespace/policy version, Google client ID. Credentials are never included. |
| `POST` | `/auth/login` | Create a UI session from `{"api_key": "..."}`, `{"id_token": "..."}`, or `{"email": "...", "password": "..."}`. |
| `POST` | `/auth/logout` | Clear the UI session cookie. |
| `GET` | `/auth/status` | Return UI session authentication state and principal. |
| `GET` | `/api/ui/v1/*` | Session BFF for explicitly allowlisted runtime dashboard/catalog and analytics reads. Missing or invalid `mcp_ui_session` returns `401`; query strings are preserved. |
| `GET` | `/*` | Static dashboard assets. Other `/api/v1/*` calls use Traefik ingress directly (see API services above). |

### Ingest service

`services/ingest` runs event intake on `PORT` (default `8081`) and Prometheus
metrics on `METRICS_PORT` (default `9091`).

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/live` | Liveness check. |
| `GET` | `/ready` | Kafka readiness check. Returns `503` with `kafka_unavailable` when no broker is reachable. |
| `GET` | `/health` | Simple health check. |
| `POST` | `/events` | Validate and enqueue one event to Kafka topic `KAFKA_TOPIC` (default `mcp.events`). Max body size is 1 MiB. |
| `GET` | `/metrics` | Prometheus metrics on the metrics server. |

Kafka readiness is checked in the background, so kubelet requests to `/ready`
read cached state and do not perform a DNS lookup or TCP dial. Prometheus scrapes
the service on `mcp-ingest:9091`. To compare DNS and TCP-connect latency, use the
phase label on the check histogram; the total phase covers a full check across
configured brokers:

```promql
histogram_quantile(0.95, sum by (le, phase) (
  rate(mcp_ingest_kafka_readiness_check_duration_seconds_bucket[15m])
))
```

The `reason` label on the failure counter distinguishes DNS failures and
timeouts, refused connections, other dial errors, missing broker configuration,
and an expired cached result:

```promql
sum by (reason) (increase(mcp_ingest_kafka_readiness_check_failures_total[15m]))
```

The last cached Kafka check result is also available as a gauge:

```promql
mcp_ingest_kafka_ready
```

Successful checks slower than one second and readiness state transitions also
include per-broker DNS and connect durations in the `mcp-ingest` logs. Compare
these signals across replicas with Kafka broker load, node pressure, and DNS
resolution data when investigating slow dials. These metrics help localize the
delay; they do not establish a root cause or prove the reference-platform
under-one-second acceptance target. That acceptance still requires measured
reference-platform evidence.

Event intake body:

```json
{
  "timestamp": "2026-05-04T18:00:00Z",
  "source": "mcp-gateway",
  "event_type": "mcp.request",
  "payload": {
    "server": "payments",
    "namespace": "mcp-servers-org",
    "team_id": "7d0a0b8f-7c25-4761-a632-3cf0108e31d6",
    "subject_team_id": "7d0a0b8f-7c25-4761-a632-3cf0108e31d6",
    "decision": "deny",
    "reason": "session_not_found"
  }
}
```

`timestamp` is optional; ingest fills it with the current UTC time when absent.
`source`, `event_type`, and a non-null `payload` are required. Success returns
`202 {"ok": true}`.

### Processor service

`services/processor` consumes Kafka and writes ClickHouse. It does not expose a
query or mutation API.

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/health` | Simple health check on `METRICS_PORT` (default `9102`). |
| `GET` | `/metrics` | Prometheus metrics, including processor intake pause gauges/counters. |

### Central MCP gateway

`services/mcp-central-gateway` is one shared Deployment that every MCP request
passes on its way from Traefik to a server's `mcp-gateway` sidecar. It exists
because a sidecar sees only its own Pod and cannot enforce a limit across all
of a tenant's servers. A *tenant* here is the server's team (`spec.teamID`), or
the server's namespace when no team is set.

It is not the platform gateway (`mcp-platform-gateway`, the Traefik instance in
front of the console and APIs) and not the credential gateway
(`mcp-runtime gateway apply`). The
[design record](internals/central-gateway-design.md) explains the decisions.

What each hop decides:

| Hop | Decides |
|---|---|
| Traefik | TLS, host and path. |
| Central gateway | Which server the request is for (by namespace and UID, from its route table), whether the tenant is within its in-flight cap and rate limit, and whether the server's circuit breaker is closed. It forwards each request once and never retries. |
| `mcp-gateway` sidecar | Caller identity, tool authorization, session revocation, credential injection and audit. None of this moved. |

Which servers use it: every server that has the sidecar
(`spec.gateway.enabled: true`) and a Traefik ingress class. There is no
per-server setting. A server on another ingress class, a server without the
sidecar, and a server whose public path is `/health`, `/ready`, `/.well-known`
or below one of them keep a direct Traefik route and have no route-table
entry. `spec.ingressAnnotations` are not applied to a route served through the
central gateway.

| Property | Value |
|---|---|
| Deployment, Service, ServiceAccount | `mcp-central-gateway` in `mcp-platform`; Pod label `app: mcp-central-gateway` |
| Replicas | 2, with a PodDisruptionBudget of `minAvailable: 1` and a rolling update that adds a Pod before removing one |
| Data port | `8092` (`http`). Traefik is the only admitted caller |
| Ops port | `9104` (`metrics`), plain HTTP: `/metrics`, `/health`, `/ready` and `GET /routes/status`. Admitted callers are Prometheus and the operator |
| Kubernetes API access | None. The ServiceAccount token is not mounted |
| Credentials | None for tenants, databases or the registry |
| Egress | DNS, the OTel collector, and each routed server's Pods on the port its Service targets (one operator-managed NetworkPolicy per server, `mcp-central-egress-<namespace>-<name>-<hash>`) |
| Installed by | `mcp-runtime setup` with the platform stack (`k8s/25-mcp-central-gateway.yaml`). `mcp-runtime update` maintains its image and wiring but never creates it |

With adapter certificates enabled, setup also issues two certificates from the
workload ClusterIssuer into `mcp-platform`:

- `mcp-central-gateway-tls`: the central gateway's own certificate, with the
  SPIFFE identity `spiffe://<trust domain>/ns/mcp-platform/sa/mcp-central-gateway`.
  It is the server certificate towards Traefik and the client certificate
  towards sidecars.
- `mcp-central-gateway-traefik-client-mtls`: the client certificate Traefik
  presents to the central gateway.

Two things on an existing install can stop setup from bringing the gateway up:

- **Certificate approval.** With cert-manager's default approver off, the
  policy for the workload issuer must allow the central gateway URI as well as
  Traefik's ([approval policies](connect-clients.md)). Otherwise setup fails
  with `central gateway certificate mcp-central-gateway-tls is not Ready`. Add
  the URI, delete the Certificate that was never issued so it is requested
  again, and rerun setup.
- **Registry pull scope.** When the bundled registry already requires scoped
  credentials, the `mcp-platform` pull credential was issued before the
  `mcp-central-gateway` repository existed. Setup widens that credential before
  it deploys the gateway
  ([release image repositories](internals/registry-auth.md#release-image-repositories)).
  If it cannot, it stops before deploying and prints the command to run as a
  platform administrator:
  `mcp-runtime registry enable-auth --realm <token URL> --allow-bundled-broker --pull-namespace mcp-platform`.
  Setup from v0.26.0 itself does not widen the credential: its gateway Pods stay
  in `ImagePullBackOff` with a `403` from the token endpoint until you run that
  command and rerun setup.

Servers keep their direct routes until a gateway replica is Ready, so MCP
traffic continues while either is being fixed.

Each hop then accepts exactly one peer: the central gateway accepts only
Traefik, and each sidecar accepts only the central gateway. The central gateway
relays the verified-identity header unchanged and never sets it. Without
adapter certificates it removes any inbound copy of that header and passes
`Authorization` through for the sidecar to validate.

If every central gateway replica is down, MCP traffic to all routed servers is
unavailable. The console and platform APIs are not affected.

#### Central gateway responses

Most error responses on an MCP route still come from the sidecar
([error reference](mcp-implementation/error-reference.md)). The central gateway
produces five of its own. Each is JSON with an `error` field and carries the
response header `X-MCP-Central-Gateway: 1`. A response relayed from a sidecar
never has that header, so check the header first:

```bash
curl -sS -D - -o /dev/null https://mcp.example.com/my-server/mcp | grep -i x-mcp-central-gateway
```

| Status | `error` | Meaning | Check |
|---|---|---|---|
| 404 | `route_not_found` | No route-table entry matches the host and path. There is no fallback by server name. | The URL. Then the server's `CentralRouteReady` condition and the [route table](#route-table). |
| 429 | `tenant_limit_exceeded` | The tenant's in-flight cap or rate limit is used up. The request was not forwarded. The body field `limit` is `in_flight` or `rate`, and `Retry-After` gives a wait in seconds. | Which of the tenant's servers carries the load (`mcp_central_gateway_requests_total` by `route`), and open streams, which count as in-flight for as long as they stay open. See [Tenant limits](#tenant-limits). |
| 503 | `target_unavailable` | The server's circuit breaker is open after 5 consecutive failures. The server is not contacted for 5 seconds (`Retry-After`), then one probe request is let through. Other servers, including the tenant's other servers, are not affected. | The server's Pods and sidecar: `mcp-runtime server status`, Pod readiness and sidecar logs. |
| 502 | `target_unreachable` | The single attempt failed before the server sent response headers: connection refused, TLS failure, or no headers within 30 seconds. The request is not retried. It does not prove the server did no work, so check server state before repeating a call with side effects. | Server Pods are Ready, the server's NetworkPolicy and `mcp-central-egress-*` policy exist, and with adapter certificates that the server's certificate is valid. |
| 403 | `untrusted_proxy` | Adapter certificates only: the caller's client certificate is not Traefik's pinned identity. A client cannot cause this through the public route. | Something other than Traefik reached port 8092, or Traefik's identity changed and setup has not been rerun. |

A failure counts towards the breaker when the connection or TLS handshake
fails, response headers time out, or the server answers 502, 503 or 504. Any
other response, including a sidecar's 401 or 403, counts as a healthy server.
A 502, 503 or 504 from the server is still relayed to the client as it is,
without the header.

Each response the central gateway generates is also one structured log line
with the reason, tenant, server namespace, name and UID, and the trace ID:

```bash
mcp-runtime ops logs mcp-central-gateway --since 10m
```

#### Central route state

Each server reports a `CentralRouteReady` condition
(`kubectl get mcpserver <name> -n <namespace> -o jsonpath='{.status.conditions}'`):

| Reason | Status | Meaning |
|---|---|---|
| `RouteServed` | `True` | The server's public route goes through the central gateway. |
| `WaitingForRouteTable` | `False` | At least one ready central gateway replica does not serve the current route table yet. The server keeps the route it had. This normally clears within seconds. |
| `WaitingForSidecarRollout` | `False` | Adapter certificates: the server's Pods have not finished rolling out with the central gateway as their accepted peer. |
| `GatewayUnavailable` | `False` | No central gateway replica is ready. The server stays on its direct route until one is. |
| `Disabled` | `False` | The central route is turned off for the install, or this server cannot use it. The message gives the cause, for example a non-Traefik ingress class. |

The operator publishes a server's route only after every ready central gateway
replica reports that it serves the route-table revision containing that
server. A new server or a switch therefore does not open a period of
`route_not_found`. An install on which the central route was never turned on
reports no `CentralRouteReady` condition.

`mcp-runtime cluster doctor` includes a `central MCP gateway readiness` check:
it fails when the Deployment is missing, when not all replicas are ready, or
when `REPLICA_COUNT` differs from the replica count.

#### Route table

The operator writes the route table to the ConfigMap
`mcp-central-gateway-routes` in `mcp-platform`, key `routes.json`. It rebuilds
the whole table from the list of `MCPServer` objects; the central gateway
mounts it as a file and re-reads it every 2 seconds. Reading it changes
nothing:

```bash
kubectl --kubeconfig "$KUBECONFIG_FILE" -n mcp-platform get configmap mcp-central-gateway-routes \
  -o jsonpath='{.data.routes\.json}'
kubectl --kubeconfig "$KUBECONFIG_FILE" -n mcp-platform get configmap mcp-central-gateway-routes \
  -o jsonpath='{.metadata.annotations.mcpruntime\.org/routes-revision}'
```

Each entry has `namespace`, `name`, `uid`, `tenant`, an optional `host`,
`pathPrefix` and `target` (the server's Service URL, `https` with
`tlsServerName` under adapter certificates). The annotation
`mcpruntime.org/routes-revision` is `sha256:` followed by the hash of the exact
`routes.json` bytes. Each replica reports the revision it serves on
`GET /routes/status` (port 9104) and in the `revision` label of
`mcp_central_gateway_route_table_revision_info`; a replica whose revision
differs from the annotation has not loaded the current table.

Do not edit the ConfigMap. The operator overwrites it, and the central gateway
rejects a table with any invalid entry as a whole and keeps serving the last
valid one. A server deleted and recreated under the same name has a new UID and
is a new route; breaker state is not carried over.

Each routed server's public route is a Traefik `IngressRoute` in
`mcp-platform` named `mcp-route-<namespace>-<name>-<hash>`:

```bash
kubectl --kubeconfig "$KUBECONFIG_FILE" -n mcp-platform get ingressroutes.traefik.io \
  -l mcpruntime.org/central-route=true
```

#### Central gateway metrics

Prometheus scrapes port 9104 as job `mcp-central-gateway`. Counters and gauges
are per replica; sum across replicas for an install-wide view.

| Metric | Labels | Meaning |
|---|---|---|
| `mcp_central_gateway_requests_total` | `tenant`, `route` (`namespace/name`), `outcome`, `status_class` | Requests handled. `outcome` is `forwarded`, one of the five reasons above, or `client_closed` (the client left before the server answered). |
| `mcp_central_gateway_in_flight_requests` | `tenant` | Admitted requests in flight on this replica, open streams included. |
| `mcp_central_gateway_breaker_state` | `route` | `0` closed, `1` open, `2` half-open (one probe admitted). |
| `mcp_central_gateway_route_table_revision_info` | `revision` | Always `1`; the label is the served route-table revision. |
| `mcp_central_gateway_route_table_generation` | | Increases each time a table is activated. |
| `mcp_central_gateway_route_table_last_reload_success` | | `1` if the last load was activated, `0` if it was rejected and the previous table stayed active. |
| `mcp_central_gateway_route_table_last_success_timestamp_seconds` | | When the active table was activated. |
| `mcp_central_gateway_route_table_reload_errors_total` | | Loads that were rejected or could not be read. |

No Grafana dashboard or alert rule is shipped for these metrics yet, other than
the existing required-scrape-target alerts, which now include this job.

#### Tenant limits

The limits are environment variables on the `mcp-central-gateway` Deployment.
They apply to every tenant; there is no per-tenant value.

| Variable | Release value | Meaning |
|---|---|---|
| `TENANT_MAX_IN_FLIGHT` | `256` | Requests in flight per tenant across all of its servers. An open stream counts until it closes. `0` disables the cap. |
| `TENANT_RATE_PER_SECOND` | `200` | Sustained requests per second per tenant. `0` disables the rate limit. |
| `TENANT_RATE_BURST` | `400` | Requests a tenant may send at once before the rate applies. |
| `REPLICA_COUNT` | `2` | Must equal the Deployment's replica count. |

The limits are approximate. Replicas share no counter: each one enforces the
configured value divided by `REPLICA_COUNT`, rounded up. When Traefik spreads a
tenant's requests unevenly, the tenant can be limited below the configured
value on one replica while another has room. How far the effective limit
drifts from the configured one has not been measured. If the replica count
changes without `REPLICA_COUNT`, the effective limit changes with it;
`cluster doctor` reports the mismatch.

There is no `setup` flag for these values. They are set in
`k8s/25-mcp-central-gateway.yaml`, and rerunning `setup` re-applies that
manifest. These are coarse protection for the platform, not per-caller limits:
the central gateway does not know who the caller is.

#### Turning the central route off

The operator setting `MCP_CENTRAL_GATEWAY` controls the central route for the
whole install. `setup` writes `true` on the operator Deployment when it deploys
the platform stack. `false`, or leaving it unset, makes the operator restore
direct Traefik-to-sidecar routing for every server: it recreates each server's
own route, points the sidecar and the server's NetworkPolicy back at Traefik,
then removes the central route and empties the route table. This is the
rollback if the central gateway itself is the problem. It is not a supported
second mode: with it off there is no tenant-wide limit.

There is no `setup` flag or CLI command for this switch. It is an environment
variable on the operator Deployment, so changing it is a deliberate direct
Kubernetes change. Record the current Deployment first, and pass the
kubeconfig explicitly:

```bash
kubectl --kubeconfig "$KUBECONFIG_FILE" -n mcp-runtime get deploy mcp-runtime-operator-controller-manager -o yaml > operator-deploy.before.yaml
kubectl --kubeconfig "$KUBECONFIG_FILE" -n mcp-runtime set env deploy/mcp-runtime-operator-controller-manager MCP_CENTRAL_GATEWAY=false
kubectl --kubeconfig "$KUBECONFIG_FILE" -n mcp-runtime rollout status deploy/mcp-runtime-operator-controller-manager
```

Then watch each server's `CentralRouteReady` condition reach `Disabled`.
What to expect:

- The operator restores a server's direct route before it deletes the central
  one, and keeps both proxies admitted by NetworkPolicy for a few seconds
  around the change.
- With adapter certificates, a sidecar accepts one peer identity at a time.
  Changing that identity restarts each server's Pods, and while they roll,
  a request that reaches a Pod through the proxy it does not accept is denied
  by the sidecar with `untrusted_proxy`. Expect a short period of these
  denials per server in both directions of the switch. Its length has not
  been measured.
- Rerunning `setup` with the platform stack writes `MCP_CENTRAL_GATEWAY=true`
  again.
- The central gateway Deployment keeps running with an empty route table. It
  carries no traffic while the setting is off.

#### Upgrading an install without the central gateway

`mcp-runtime update` does not create the central gateway, its route table or
its certificates. On a platform install that does not have the
`mcp-central-gateway` Deployment, an update to a release that requires it stops
before any cluster write with:

```text
central MCP gateway setup required (deployment mcp-platform/mcp-central-gateway not found); no update changes were made: next, run `mcp-runtime setup` from this release with the installation's existing TLS, host, storage and mcp-auth options (setup first, then update) so it deploys the gateway, its route table and, with adapter certificates, its certificates, then re-run `mcp-runtime update`; see docs/internals/central-gateway-design.md
```

Follow [Update refuses: central MCP gateway setup required](troubleshooting.md#update-refuses-central-mcp-gateway-setup-required).
An install without the platform stack (`setup --without-platform-stack`) has no
central gateway by design; its update is not refused and its servers keep the
direct route.

### MCP gateway sidecar

`services/mcp-gateway` is injected into gateway-enabled `MCPServer` pods as the
`mcp-gateway` container. It listens on `PORT` (operator default: the server's
gateway port), forwards to `UPSTREAM_URL`, reads policy from `POLICY_FILE`, and
emits audit events to `ANALYTICS_INGEST_URL` when configured.

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/health` | Liveness. Always OK while the process is serving. |
| `GET` | `/ready` | Readiness. Fails until a valid policy snapshot is activated. |
| `GET` | `/config/status` | Sanitized applied-policy metadata: `schema_version`, `revision`, `loaded_at`, `last_reload_error`. Never the policy body. |
| `GET` | `/metrics` | Prometheus metrics, including policy reload and active revision. |
| `GET`, `HEAD` | `/.well-known/oauth-protected-resource...` | OAuth protected-resource metadata for the server's configured issuer and audience. |
| any | `/*` | Reverse proxy to the MCP server. `POST` JSON-RPC `tools/call` requests are inspected and authorized before forwarding. |

The sidecar emits audit events on allowed and denied tool calls. Denied calls do
not reach the upstream MCP server. With `policy.mode: observe` the call is
allowed before identity, session, grant, side-effect, and trust checks run. The
audit trail still records it, but nothing is enforced.

`MCPAccessGrant.spec.mode: monitor` is narrower: it shadows only that matched
grant's tool, trust, and side-effect restrictions. The gateway records the
original denial as `would_deny` while allowing the call after identity and
required-session checks. Disabled or expired grants and matching enforce-mode
denials remain blocking. Monitor policies use schema v5 and are rejected by
older gateways.

### First-party OAuth authorization server

The bundled `mcp-auth-server` is an opt-in authorization server for test
fixtures and separately deployed MCP environments. It issues tokens; Runtime
governance and policy remain in the gateway.

The official MCP SDK provides MCP transport and client-side OAuth helpers.
The gateway and upstream MCP application form the policy-aware protected
resource and both validate the same bearer audience. The separate OAuth service
is the token issuer and resource-owner login boundary.

## Governance UI walkthrough

The UI's **Governance** tab creates and operates the same grants and sessions the CLI manages. Grants are `MCPAccessGrant` resources. Sessions are platform records; `MCPAgentSession` YAML is an admin apply input and is not the authorization store. The same flows are available via the Runtime Governance API ([API → Runtime Governance](api-reference.md#runtime-governance-api)).

| Action | What it does |
|---|---|
| **Create grant** | `Create Grant` button. Required: name, namespace, server, at least one of human, agent, or team ID, and the allowed side-effect classes. Tool rules use one rule per line: `tool:allow` or `tool:allow:trust`. |
| **Create session** | `Create Session`. Pick a consented trust level and optional expiry. The gateway looks it up at `tools/call` time alongside the grant. |
| **Disable / enable grant** | Single-action row. Disable sets `spec.disabled=true`. The grant is kept for audit, and the gateway treats it as denying. |
| **Revoke / unrevoke session** | The platform persists revocation in Postgres and its session change log. Gateways poll every 500 ms and deny later calls after synchronization, targeting roughly one-second propagation subject to latency. Calls already in progress are not recalled. |
| **Filter** | Search box on each table filters by server, human ID, agent ID, or team ID. Filters only the loaded set; refresh first if cluster state has changed. |

Tool-rule example:

```text
list_invoices:allow
refund_invoice:allow:high
```

CLI parity: `mcp-runtime access grant` (`init`, `apply`, `list`, `get`,
`enable`, `disable`, `delete`, `revoke-sessions`) manages the same grants.
`access session` (`init`, `apply`, `list`, `get`, `revoke`, `unrevoke`,
`delete`) manages sessions through the platform API; `init` and `apply` are for
administrators. Agents and normal users do not create sessions by hand: the
adapter creates one through `POST /api/v1/runtime/adapter/sessions` when
`mcp-runtime adapter proxy` connects. Grants are `MCPAccessGrant` resources;
sessions are platform records stored in Postgres, as described above.

For platform API writes, grants and sessions must reference a server in the same
namespace as the access resource. Non-admin callers cannot write access
resources into a namespace they are not authorized for. Team namespace writes
default and validate server `spec.teamID` against the authenticated principal
namespace. Grant/session writes default missing `subject.teamID` from the
referenced server team, while preserving an explicit foreign `subject.teamID`
for delegated cross-team access.

## Verifying per-server policy isolation

Verify that one server's rendered gateway policy does not apply to another
server. For the team namespace model, see [Multi-team isolation](teams-and-access.md).

The operator renders a per-server policy ConfigMap
(`<server>-gateway-policy`) holding only the grants and sessions whose
`serverRef` points at that server. The `mcp-gateway` sidecar evaluates
traffic against that policy alone. To verify isolation end-to-end, deploy two
gateway-enabled servers in `mcp-servers-org` and grant disjoint subjects on each.

Apply two `MCPServer` resources (same image is fine, different `metadata.name` and `publicPathPrefix`) with `gateway.enabled: true`, OAuth settings under `auth`, `policy.mode: allow-list`, `session.required: true`, and tool inventory entries that declare `sideEffect`. Then apply two grant + session pairs:

```yaml
apiVersion: mcpruntime.org/v1alpha1
kind: MCPAccessGrant
metadata: {name: alice-server-a, namespace: mcp-servers-org}
spec:
  serverRef: {name: server-a-mcp}
  subject:   {humanID: alice, agentID: agt_01arz3ndektsv4rrffq69g5fav}
  maxTrust: high
  allowedSideEffects: [read]
  toolRules: [{name: add, decision: allow, requiredTrust: low}]
---
# bob-server-b mirrors the above with serverRef server-b-mcp and a different toolRule
```

Confirm each server's policy contains only its own subject (after
`mcp-runtime auth login --api-url <platform-url>`):

```bash
mcp-runtime server policy inspect server-a-mcp --namespace mcp-servers-org   # alice only
mcp-runtime server policy inspect server-b-mcp --namespace mcp-servers-org   # bob only
```

Drive the cross-server matrix using OAuth tokens carrying the matching subject,
client, team, and session claims. The expected
outcomes distinguish the two deny modes:

| Subject | Target server | Tool | Outcome |
|---|---|---|---|
| alice | A | grant-listed tool | **200** allow |
| alice | A | other tool | **403**: known subject, tool not in grant |
| alice | B | any | **401**: gateway has no session/grant for alice on B |
| bob | B | grant-listed tool | **200** allow |
| bob | A | any | **401** |
| no headers / unknown session | any | any | **401** (`reason: session_not_found`) |

The 401-vs-403 split is the isolation signal: cross-server traffic is rejected
at session lookup before tool evaluation; same-server unallowed tools are
rejected by allow-list policy. Audit confirms it:
`/api/v1/events?server=<name>` returns events scoped to that server only,
and cross-server attempts appear as denies on the targeted server with the
source subject preserved, never on the other server.

## Manifests

| Group | Files |
|---|---|
| **Core app** | `00-namespace`, `00-priority-classes`, `01-config`, `02-secrets`, `03-clickhouse`, `04-clickhouse-init`, `05-kafka`, `05-kafka-networkpolicy`, `05-kafka-topic-init`, `06-ingest`, `07-processor`, `08-platform-api`, `08-platform-api-rbac`, `08-runtime-api`, `08-runtime-api-rbac`, `08-analytics-api`, `09-ui`, `10-gateway`, `20-postgres`, `21-platform-admin-bootstrap-job`, `22-split-api-networkpolicy`, `25-mcp-central-gateway` |
| **Observability** | `11-prometheus`, `12-grafana`, `15-otel-collector`, `16-tempo`, `17-loki`, `18-promtail`, `19-grafana-datasources`, `21-grafana-dashboards`, `23-scoped-observability-networkpolicy`, `24-resource-history-networkpolicy` |
| **MCP Auth (opt-in)** | `23-mcp-auth-server`, `23-mcp-auth-rbac` |
| **Example wiring** | `13-mcp-example`, `14-mcp-gateway-sidecar` |

The files are under `k8s/`; `03-clickhouse-hostpath`, `05-kafka-hostpath` and
`20-postgres-hostpath` are storage variants of their counterparts.

The example manifests use `oauth-example-go-2025-11-25-standalone` for the
direct server and `oauth-example-go-2025-11-25-gateway` for the sidecar,
matching the Go example's gateway metadata and E2E names.

`mcp-runtime setup` builds the platform images and deploys this stack by default. Use `--without-platform-stack` to skip.

## Operating the stack

These commands require **admin/operator kubectl** access and act on the current
kube context, so check `kubectl config current-context` first. Normal users use
the platform dashboard and `/api/v1/*`.

```bash
# Health + Kubernetes events
mcp-runtime ops status
mcp-runtime ops events

# Logs
mcp-runtime ops logs ingest --since 15m --follow
mcp-runtime ops logs grafana --tail 500

# Local UI / API access (listens on 127.0.0.1 by default; --address changes it; targets: analytics-api, grafana,
# platform-api, prometheus, runtime-api, ui; --port overrides the local port)
mcp-runtime ops port-forward ui
mcp-runtime ops port-forward grafana

# Restart (acts immediately, no confirmation; --all also restarts the
# gateway, ClickHouse and Kafka, so do not run it under live traffic)
mcp-runtime ops restart gateway
mcp-runtime ops restart --all

# Grafana admin credential drift (see Grafana access); reset backs up the
# Grafana database first and runs only when drift is detected
mcp-runtime ops grafana check
mcp-runtime ops grafana reset-admin-password --yes
```

`ops events` lists Kubernetes events, oldest first, from `mcp-runtime`, `mcp-platform`, `mcp-observability`, and `mcp-log-collector`. Component logs, port-forward, and restart use the namespace from `pkg/topology` for that component.
Use `/api/v1/events` with query filters when you need the request/audit
events emitted by `mcp-gateway`.

See [CLI → ops](cli-reference.md#ops) for component keys and flag details.

## Repository structure note

Services live in `services/`, manifests in `k8s/`, and shared libraries in `pkg/`. `pkg/access`, `pkg/policy`, `pkg/controlplane`, `pkg/events`, `pkg/clickhouse`, `pkg/envcfg`, `pkg/httpx`, `pkg/telemetry`, `pkg/transport`, `pkg/kubeworkload`, and `pkg/k8sclient` are used by the CLI, operator, or platform services according to their ownership boundaries.

## Console navigation

The console keeps workspace navigation in one left sidebar. Runtime and
Workspace links include **My workspace** (`#/workspace`), also reachable from
the compact account menu. Opening that menu reads no server directory. My
workspace lists actual memberships, team-owned agents with explicit management
permissions, accessible versus manageable servers, personal and team grants,
and the current human's sessions. The API derives these scopes from the
resolved principal; administrator authority does not invent memberships or
deployment history. **Deployed by me** remains unavailable because ownership
labels are authorization metadata rather than immutable deployment actors.
Each team appears once, with its membership role and permitted agents in the
same roster. A separate column summarizes accessible servers and personal
access, with direct links to namespace-qualified grants and sessions. Expired
sessions retain their expiry state. The compact summary distinguishes catalog
visibility from management permission; it does not infer deployment ownership.
Each section loads independently, so an analytics outage does not hide teams.
Recent activity is explicitly namespace-wide, rather than attributed to the
signed-in user. Team owners can follow **Manage members** to
`#/workspace/team?team=<slug>`; member accounts cannot manage memberships.

Admin-only Organization links include **Platform overview** (`#/admin/overview`),
Teams and Operations; Platform links include Requests. Platform overview
combines resource totals and service health on one page, including component
readiness, Grafana, confirmed restarts, and expandable platform maintenance. The
overview uses complete database counts for non-deleted users/teams, agents of
current teams, and unrevoked, unexpired sessions excluding retired servers and
inactive agents. Server totals come from the complete MCPServer list, not a
partial operations page. Directory counts, server failures, component health
and recent administrative audit records load independently and link to their
existing management pages. Both overview APIs enforce administrator authority.
Unknown data stays unavailable rather than displaying a misleading zero. Selecting
a page changes the main content without opening a second sidebar. Filtering
includes individual page names and section headings; the active page is marked
in the sidebar. On compact screens, the navigation menu contains the same
sections and closes after a selection.

The Requests page has three expandable sections: Summary, Recent requests and
Gateway decisions. Summary presents the gateway request trend and policy outcomes below
four primary filters and four headline metrics. **More filters** exposes MCP
method, tool, policy version and HTTP outcome filters while preserving active
values when collapsed. Request groups combine related server, method/tool,
policy and trace information. Reliability and actor counts remain available
without a grid of competing headline cards. A zero-request window has no
calculated deny rate or invented trend. Recent requests merges tool calls with
CLI, console and API actions and their trace ids. Gateway decisions is
independently loaded and remains separate from the usage filters.

Managed Traefik v3 installation includes its matching CRDs and discovery RBAC:
namespace-scoped EndpointSlice/ConfigMap watches, pod GET for OTel metadata,
and cluster-scoped read-only Node/IngressClass discovery. Dynamic team namespaces
receive the same scoped watch permissions. Upgrade the image, CRDs and RBAC
together; a ready controller can still return 404 when a provider's cache cannot
synchronize. See [Traefik's migration requirements](https://doc.traefik.io/traefik/migrate/v3/).

### Per-tool golden metrics

Gateway `mcp_gateway_tool_call_total{namespace,server,tool,decision,reason,status}`
counts actual `tools/call` requests; initialize, list and ping do not create tool
series. `mcp_gateway_tool_call_duration_seconds{namespace,server,tool,decision}`
measures the whole gateway exchange with buckets from 5 ms through 60 seconds.
Allowed, denied and HTTP-failed calls remain visible. HTTP success does not prove
an MCP result was successful: a server can return `isError=true` with HTTP 200.
Use the instrumented server's method error span for that distinction.

Tool labels are limited to the first 128 names in the active policy inventory
(with names at most 128 bytes). Unknown and overflow names share `__other__`;
an arbitrary caller cannot create a new time series for every supplied name.
The server dashboard shows per-tool rate and allowed-call p95. With sampled
traces, latency observations carry a `trace_id` exemplar rather than a trace-ID
series label. OpenMetrics negotiation, Prometheus exemplar storage and the
Grafana-to-Tempo destination are configured together. No credentials or arguments
are metric labels. Metrics cover gateway time, not network/edge time before it.

## Next

- [API → Runtime Governance API](api-reference.md#runtime-governance-api): the HTTP surface the UI uses.
- [Architecture](architecture.md): how the proxy fits into the request path.
