# Architecture

MCP Runtime has four planes: control, runtime, data and policy, and
observability. This page is a map of how the pieces connect.

**Audience:** anyone new to the platform, operators choosing a deployment shape,
and maintainers checking where a responsibility lives. No prerequisites.

**Reading order:** the diagram, the service split, the request path, then
[Deployment shapes](#deployment-shapes). The linked guides cover each part in
detail.

## Planes

```mermaid
flowchart TB
    subgraph clients [Clients]
        CLI[mcp-runtime CLI]
        Browser[Platform dashboard in browser]
        Adapter[Agent adapter]
        MCP[MCP client]
    end
    subgraph platform [mcp-platform]
        UI[UI and session BFF]
        PlatAPI[platform-api]
        RunAPI[runtime-api]
        Central[mcp-central-gateway]
        DB[(Postgres identity, agent directory and sessions)]
    end
    subgraph operatorns [mcp-runtime]
        Op[MCPServer operator]
    end
    subgraph observability [mcp-observability]
        AnaAPI[analytics-api]
        Ingest[ingest]
        Kafka[(Kafka)]
        Processor[processor]
        CH[(ClickHouse)]
    end
    subgraph servers [MCP server namespace]
        Grant[MCPAccessGrant]
        Server[MCPServer]
        Policy[Policy ConfigMap]
        GW[mcp-gateway sidecar]
        Srv[MCP application]
    end
    Ing[Traefik ingress]
    K8s[Kubernetes API]
    Reg[Container registry]
    CLI --> PlatAPI
    CLI --> RunAPI
    CLI -. setup or explicit admin Kubernetes mode .-> K8s
    Browser --> Ing
    Ing --> UI
    UI --> PlatAPI
    UI --> RunAPI
    UI --> AnaAPI
    PlatAPI --> DB
    RunAPI -->|identity and session management| PlatAPI
    RunAPI --> K8s
    K8s -->|watch events| Op
    Server --> Op
    Grant --> Op
    Op -->|render| Policy
    Op -->|reconcile workload| Srv
    Policy -->|mounted snapshot| GW
    GW -->|server-scoped session sync on port 8085| PlatAPI
    MCP --> Adapter
    Adapter -->|session and certificate enrollment| RunAPI
    Adapter -->|MCP over HTTPS| Ing
    Ing --> Central --> GW --> Srv
    RunAPI -->|in-cluster image push| Reg
    Reg -. pull image .-> Srv
    GW --> Ingest --> Kafka --> Processor --> CH
    AnaAPI -->|query| CH
```

Service placement is in [Namespaces](namespaces.md). The `/api/v1` surface is
served by three services behind Traefik path routing: **platform-api** (identity, auth, registry authorization, admin), **runtime-api**
(servers, grants, sessions, deployments, adapter sessions), and **analytics-api**
(events, stats, usage). See [Platform services](platform-services.md) for the
per-service route and RBAC split.

## What each layer owns

| Layer | Owns | Read next |
|-------|------|-----------|
| **Runtime** | Bootstrap, setup, registry workflow, `MCPServer` reconciliation, grants/sessions, rollout | [Runtime](runtime-operations.md) |
| **Platform services** | Gateway sidecar policy enforcement, analytics ingest, dashboards | [Platform services](platform-services.md) |
| **Split APIs** | platform-api (teams, identity, registry authz), runtime-api (deploy/push, grants, adapter sessions), analytics-api (events, usage) | [API](api-reference.md), [Platform services](platform-services.md) |
| **Multi-team** | Namespace isolation, team RBAC, Traefik watch scope | [Multi-Team Isolation](teams-and-access.md) |

## Typical request path

1. An MCP client (or agent adapter) calls `https://mcp.<domain>/<server>/mcp`.
   `<server>` is the server name unless `spec.publicPathPrefix` sets another
   prefix.
2. **Traefik** terminates TLS and matches the host and path. It makes no
   policy decision. Every server's route points at the central gateway.
3. The **central gateway** (`mcp-central-gateway`, a shared Deployment in
   `mcp-platform`) looks the host and path up in its route table and finds the
   server by namespace and UID. It applies the tenant's in-flight cap and rate
   limit, which are shared by all of that tenant's servers, and a circuit
   breaker per server. It forwards each request once and never retries. It
   does not authenticate the caller and holds no grants, sessions or
   credentials.
4. The server's **mcp-gateway** sidecar verifies the caller's identity,
   evaluates rendered `MCPAccessGrant` policy and its locally synchronized
   platform sessions (including revocation), injects brokered credentials and
   writes the audit record, then forwards to the app in the same Pod.
5. Allowed and denied tool calls can emit analytics events through ingest → Kafka → processor
   → ClickHouse; Grafana surfaces usage and traces.

A tenant is the server's team (`spec.teamID`), or its namespace when no team is
set. Two kinds of server skip step 3 and keep a direct Traefik route: a server
on an ingress class other than Traefik, and a server without the gateway
sidecar (`spec.gateway.enabled: false`). An install without the platform
stack has no central gateway, so all of its servers use the direct route. See
[Central MCP gateway](platform-services.md#central-mcp-gateway) for limits,
responses and rollback.

Local scaffolding commands (`server init`, `access grant init`, `access session init`)
write manifests on the workstation. `server init --from-server` also calls
the supplied MCP endpoint (`tools/list`) to discover tools. None of these
commands writes to the platform API or Kubernetes.

Control-plane changes (setup, `auth login`, `server deploy`, `access grant apply`,
and admin-only `access session apply`) flow through the CLI or the split APIs
into their owning stores; the operator materializes Deployments, Services, Ingress, and
grant/tool policy ConfigMaps. `auth login` authenticates against platform-api, while
server, grant, and session writes land on runtime-api. Runtime-api delegates
session persistence to platform-api and Postgres. Sessions for agent
traffic are usually issued through
`POST /api/v1/runtime/adapter/sessions`; explicit session manifests are
admin-only. `MCPAgentSession` YAML remains an input format for platform session
apply; there is no session CRD or Kubernetes session persistence path.
Direct `--use-kube` session management is rejected. See the
[session sync contract](contributor/gateway-session-sync.md) for authentication,
revocation and failure behavior.

See [Request Flows](internals/request-flows.md) for allow/deny sequence diagrams,
component-level paths, and E2E scenario mapping.

## Deployment shapes

| Shape | When to use | Guide |
|-------|-------------|-------|
| Kind + `--test-mode` | Local contributor development | [Contributor Local Kind](contributor/local-kind.md) |
| k3s lab (HTTP registry) | Single-node evaluation | [Deployment Targets - k3s lab](deployment-targets.md#k3s-lab-example) |
| k3s / on-prem + bundled HTTPS | Public domain with Let's Encrypt | [Deployment Options](deployment-targets.md), [Public Reference Deployment](reference-deployment.md) |
| Managed Kubernetes + external registry | EKS, GKE, AKS | [Deployment Targets - Managed Kubernetes](deployment-targets.md#managed-kubernetes) |

## Related reading

- [Getting Started](self-hosting.md): install and first server
- [Publish an MCP Server](publish-mcp-server.md): metadata, build, push, deploy
- [Client Connections](connect-clients.md): HTTP proxy
- [CLI](cli-reference.md): command reference
- [Cluster Requirements](cluster-readiness.md): registry, DNS, TLS, node trust checks
