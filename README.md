# MCP Runtime

<p align="center">
  <img src="website/static/brand/mcp-runtime-banner.png" alt="MCP Runtime: deploy, govern, and broker MCP servers using a Kubernetes-native control plane" />
</p>

[![Unit + Integration Tests](https://img.shields.io/github/check-runs/mcp-runtime/mcp-runtime/main?nameFilter=Unit%20%2B%20Integration%20Tests&label=Unit%20%2B%20Integration%20Tests)](https://github.com/tavric-labs/mcp-runtime/actions/workflows/ci.yaml?query=branch%3Amain+job%3AUnit%20%2B%20Integration%20Tests)
[![Live platform version](https://img.shields.io/endpoint?url=https%3A%2F%2Fraw.githubusercontent.com%2Fmcp-runtime%2Fmcp-runtime%2Fmain%2F.github%2Fstatus%2Flive-platform.json)](https://github.com/tavric-labs/mcp-runtime/deployments/production)
[![QA E2E](https://img.shields.io/github/actions/workflow/status/mcp-runtime/mcp-runtime/ci.yaml?event=pull_request&label=QA%20E2E&job=QA%20E2E)](https://github.com/tavric-labs/mcp-runtime/actions/workflows/ci.yaml?query=event%3Apull_request+job%3AQA%20E2E)
[![Staging E2E](https://img.shields.io/github/actions/workflow/status/mcp-runtime/mcp-runtime/staging-e2e.yaml?branch=main&label=Staging%20E2E)](https://github.com/tavric-labs/mcp-runtime/actions/workflows/staging-e2e.yaml)
[![Gosec Scan](https://img.shields.io/github/actions/workflow/status/mcp-runtime/mcp-runtime/security-gosec.yaml?branch=main&label=Gosec%20Scan)](https://github.com/tavric-labs/mcp-runtime/actions/workflows/security-gosec.yaml)
[![Gitleaks Scan](https://img.shields.io/github/actions/workflow/status/mcp-runtime/mcp-runtime/security-gitleaks.yaml?branch=main&label=Gitleaks%20Scan)](https://github.com/tavric-labs/mcp-runtime/actions/workflows/security-gitleaks.yaml)
[![Trivy FS Scan](https://img.shields.io/github/actions/workflow/status/mcp-runtime/mcp-runtime/security-trivy.yaml?branch=main&label=Trivy%20FS%20Scan&job=Trivy%20FS%20Scan)](https://github.com/tavric-labs/mcp-runtime/actions/workflows/security-trivy.yaml?query=branch%3Amain+job%3ATrivy%20FS%20Scan)
[![Trivy Image Scan](https://img.shields.io/github/actions/workflow/status/mcp-runtime/mcp-runtime/security-trivy.yaml?branch=main&label=Trivy%20Image%20Scan&job=Trivy%20operator%20Image)](https://github.com/tavric-labs/mcp-runtime/actions/workflows/security-trivy.yaml?query=branch%3Amain+event%3Apush)
[![Coverage](https://codecov.io/gh/mcp-runtime/mcp-runtime/branch/main/graph/badge.svg)](https://codecov.io/gh/mcp-runtime/mcp-runtime/branch/main)

MCP Runtime is a Kubernetes control plane for [Model Context Protocol](https://modelcontextprotocol.io/) servers. It deploys MCP servers into your cluster, enforces per-tool access policy on every call, and records each decision for audit.

The workflow has three steps:

1. **Describe your server** in `.mcp/servers.yaml`: each tool's name, the trust level it requires, and its side effect. `mcp-runtime server init` creates the file, and `--from-server` fills in tools from a running instance. Then `server build`, `server push`, and `server deploy` publish it.
2. **Grant access.** An access grant (`mcp-runtime access grant init`) lets a person, agent, or team call specific tools on that server, up to a maximum trust level and only with the side effects you allow.
3. **Open a session.** An agent session (`mcp-runtime access session init`) time-boxes that access for one agent, and you can revoke it at any time.

On every call, a gateway in front of the server checks the caller's identity, session, trust level, and the tool's side effect before the call reaches your code, and records the decision for audit. `MCPServer` and `MCPAccessGrant` are cluster resources, and the operator creates the Deployment, Service, Ingress, and policy for you. Agent sessions are platform records in Postgres: create and revoke them with the CLI or UI. `MCPAgentSession` YAML is only an admin apply input, and there is no session CRD.

A public preview runs at [platform.mcpruntime.org](https://platform.mcpruntime.org/). The same stack installs into your own cluster with `mcp-runtime setup`.

- [Website](https://mcpruntime.org/) · [Docs](https://docs.mcpruntime.org/) ([`docs/`](docs/)) · [API reference](https://docs.mcpruntime.org/api-reference) · [Articles](https://articles.mcpruntime.org/)
- Running or evaluating an internal MCP platform? Open a [GitHub issue](https://github.com/tavric-labs/mcp-runtime/issues) with your use case, cluster shape, or integration feedback.

> [!CAUTION]
> MCP Runtime is alpha software. APIs, commands, and behavior are still evolving. Use the docs, CRDs, and `api/v1alpha1` types as the source of truth before production use.

## Features

- `MCPServer` and `MCPAccessGrant` are namespaced CRDs, so servers and grants are visible and reviewable with `kubectl`. Agent sessions are stored by the platform and synchronized to the gateway.
- The `mcp-gateway` sidecar applies deny-by-default tool rules, trust ceilings, side-effect limits, session expiry, and revocation on every `tools/call`.
- Every allow and deny decision is recorded with the identity, tool, reason, and policy version, and is queryable through the platform API and dashboards.
- `adapter proxy` gives IDEs, agent frameworks, and scripts a local Streamable HTTP endpoint that adds a session-bound client certificate with automatic refresh and forwards OAuth when the target requires it.
- Team namespaces, RBAC, and `teamID` subject matching let several teams publish and govern servers on one cluster, with private team and org-wide catalogs.
- Setup, registry and image-pull wiring, ingress, rollout readiness, `cluster doctor`, `cluster diagnostics`, and status commands are included.
- Documented install paths cover Kind, k3s, self-managed clusters, and managed Kubernetes with external registries.

## What ships

- `mcp-runtime` CLI for `auth`, `bootstrap`, `setup`, `status`, `registry`, `server`, `catalog`, `cluster`, `access`, `team`, and `ops`
- `mcp-runtime adapter proxy` for governed Streamable HTTP agent integrations.
  It enrolls a session-bound client certificate with
  `--server <name> --agent <id>` once an enabled grant exists; `--auto-refresh`
  renews the certificate (see [Agent Adapter](docs/connect-clients.md))
- Platform UI for authenticated MCP catalog browsing, platform state, and web operations
- `MCPServer` and `MCPAccessGrant` CRDs, plus platform-stored agent sessions
- Kubernetes operator for `Deployment`, `Service`, `Ingress`, and policy materialization
- Internal or provisioned registry workflows
- Optional gateway enforcement for identity, tool policy, trust, and audit emission
- Bundled platform stack for ingest, processing, API, UI, and observability.
  Control-plane services run in `mcp-platform`. The event pipeline and
  telemetry stack run in `mcp-observability`. Promtail runs in
  `mcp-log-collector`. MCP servers stay in `mcp-servers-org`
  or `mcp-team-{slug}`. See [Namespaces](docs/namespaces.md).

## Requirements

Using the hosted platform requires the CLI; release installation needs `curl`
or `wget` on macOS/Linux, or PowerShell on Windows.

For self-hosting and source/contributor workflows, host tools include:

- Go `1.27+` and Make for source builds and contributor workflows (release CLI installs do not need them)
- Docker or a Docker-compatible client, with the daemon running
- `kubectl` on `PATH`, configured for the target cluster
- `curl`, `jq`, and `python3` for documented dev and traffic-generation flows
- `kind` for local Kind-based clusters

Cluster prerequisites:

- A running Kubernetes cluster: kind, k3s, minikube, Docker Desktop Kubernetes, EKS, GKE, AKS, or equivalent
- Working DNS, default storage class, ingress, and load-balancing path for your distribution
- See [`docs/deployment-targets.md`](docs/deployment-targets.md) to choose the install shape, then [`docs/cluster-readiness.md`](docs/cluster-readiness.md) before running production-like installs

`mcp-runtime setup` installs the platform stack, including platform services such as ClickHouse and Kafka. You do not install those separately for the default flow.

## Quick start

Install the CLI on macOS or Linux (the installer detects your OS and CPU):

```sh
curl -fsSL https://raw.githubusercontent.com/mcp-runtime/mcp-runtime/main/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"
mcp-runtime --version
```

On macOS 13 or later, add `--with-desktop` to install the CLI and the Adapter
desktop preview together (Apple Silicon and Intel):

```sh
curl -fsSL https://raw.githubusercontent.com/mcp-runtime/mcp-runtime/main/install.sh | sh -s -- --with-desktop
```

The app installs to `~/Applications/MCPRuntimeAdapter.app` without sudo. It is
an **unsigned preview**; if macOS blocks it, follow the
[unsigned-app note](docs/connect-clients.md#allow-the-unsigned-app). Open the app,
choose **Install and start**, then run `~/.local/bin/mcp-runtime auth login --api-url <platform-url>` (by default the CLI goes to `~/.local/bin`; set `MCP_RUNTIME_INSTALL_DIR` to change it) and choose
**Add your first profile**. The installer
verifies release checksums and preserves any existing app. See the
[macOS adapter guide](docs/connect-clients.md#macos-background-adapter-and-companion) for setup
and updates. Set `MCP_RUNTIME_APP_DIR` to choose another app directory.

For Windows, installation options, and your first hosted deployment, follow the
[Quickstart](docs/hosted-quickstart.md). No Kubernetes cluster is needed to use the
hosted platform.

To install the platform on your own cluster, follow
[Getting Started](docs/self-hosting.md). Choose a
[deployment target](docs/deployment-targets.md) and check
[cluster readiness](docs/cluster-readiness.md) before setup.

To build from source or run a disposable local Kind cluster, start with the
[Contributor Guide](docs/contributor/README.md).

## Common commands

```bash
mcp-runtime auth login --api-url <platform-url>   # sign in and save a profile
mcp-runtime status                                # check the platform API and your login
mcp-runtime server list                           # list servers you can see
mcp-runtime server status --namespace <namespace> # check whether servers are ready
mcp-runtime catalog tools                         # search tools across visible servers
mcp-runtime access grant list                     # inspect access grants
mcp-runtime adapter proxy --runtime-url <https-mcp-url> \
  --server <server> --namespace <namespace> --agent <agent-id> --auto-refresh   # connect an MCP client
```

Platform administration (needs cluster access):

```bash
mcp-runtime bootstrap                              # check cluster prerequisites
mcp-runtime setup                                  # install the platform stack
mcp-runtime team create <team-slug> --name "Acme Corp"  # create a team (platform admin sign-in)
mcp-runtime registry status                        # inspect the registry
mcp-runtime ops status                             # inspect the platform stack
```

Source builds use `./bin/mcp-runtime`. To match console pages with commands, see
[Console and CLI](docs/reference-overview.md#console-and-cli).

## Comparison

Features and deployment models change; check each project's current documentation before choosing.

### MCP directories and catalogs

The [Official MCP Registry](https://registry.modelcontextprotocol.io/),
[Glama](https://glama.ai/mcp), [Smithery](https://smithery.ai/),
[Docker MCP Catalog](https://hub.docker.com/mcp),
[PulseMCP](https://www.pulsemcp.com/), [mcp.so](https://mcp.so/), and
client-specific catalogs help people find and install public MCP servers.
MCP Runtime runs MCP servers inside your own cluster and governs calls to them.
The two are complementary: a server you find in a directory can be deployed and
governed with MCP Runtime.

| | Directories and catalogs | MCP Runtime |
|---|---|---|
| Purpose | Find and install public servers | Host, deploy, govern, and audit your own servers |
| Data | Discovery metadata, popularity, install snippets | `MCPServer` resources, grants, sessions, policy decisions, audit events |
| Where it runs | Third-party hosted service or client feature | Your Kubernetes cluster |
| Request path | Ends once the client is configured | Every tool call passes through the gateway |

### MCP gateways and platforms

We divide MCP governance into three layers, and MCP Runtime covers all three in
one system:

1. **Run and catalog the servers.** Build, publish and deploy MCP servers into
   your own Kubernetes cluster, and list them in a private catalog that shows
   which team owns each one.
2. **Identify agents and control tools.** Give each agent a named identity,
   then limit which tools it may call: per-tool rules, a trust ceiling and
   allowed side effects, bound to a session that expires and can be revoked.
   The gateway checks every call and records the decision.
3. **Share across teams.** The team that owns a server grants another team
   scoped access with a required expiry. The server stays with its owner, and
   the grant and every call made under it are audited.

#### What MCP Runtime has that the closest projects do not

Four things set MCP Runtime apart from the projects nearest to it:

- **Access that ends on its own.** A grant or session carries an expiry on the
  authorization itself, and can be revoked at any moment. A session never
  outlives its grant.
- **Policy that weighs trust against what a tool does.** Each tool declares its
  side effect (read, write or destructive) and the trust it needs. A caller's
  trust ceiling decides which of those it may run, in addition to per-tool
  allow and deny rules.
- **Policy as fine as you need it.** One grant can be as broad as a whole
  server or as narrow as a single tool, resource, prompt or skill for one
  agent, with its own trust requirement, and can run in monitor mode before
  it enforces. Rules on a tool's parameters are the next step: the policy
  model is built to go down to what a call may pass, which is where agent
  access control is heading.
- **Sharing that leaves the owner in charge.** The team that owns a server
  grants another team access to named tools, with a required expiry. No
  administrator has to hand the server over.

| Capability | MCP Runtime | [Obot](https://docs.obot.ai/) | [ToolHive](https://docs.stacklok.com/toolhive/) | [Archestra](https://archestra.ai/docs/) | [Microsoft MCP Gateway](https://github.com/microsoft/mcp-gateway) | [IBM ContextForge](https://ibm.github.io/mcp-context-forge/) |
|---|:-:|:-:|:-:|:-:|:-:|:-:|
| Runs your MCP servers in your own Kubernetes cluster | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| Private catalog of your organisation's servers | ✅ | ✅ | ✅ | ✅ | ◐ | ✅ |
| Agents are named identities that access rules can target | ✅ | ✅ | ◐ | ◐ | — | — |
| Per-tool allow and deny rules | ✅ | ◐ | ✅ | ◐ | ◐ | ◐ |
| Trust ceiling combined with tool side effects (read, write, destructive) | ✅ | — | ◐ | ◐ | — | — |
| Access grants and sessions that expire on their own, plus revocation | ✅ | ◐ | — | ◐ | — | ◐ |
| Owning team shares a server with another team, with an expiry | ✅ | — | — | ◐ | — | — |
| Every allow and deny decision recorded per call | ✅ | ◐ | ✅ | ◐ | — | ◐ |
| Upstream credentials stay server-side, never with the agent | ✅ | ✅ | ✅ | ✅ | ◐ | ✅ |
| Every feature free when self-hosted, with no user cap | ✅ | ◐ | ◐ | ◐ | ✅ | ✅ |

✅ documented · ◐ partly, or with a limit (see notes) · — not found in the
project's documentation. Read from each project's own documentation, README
and pricing page on 2026-12-27; these projects move quickly, so check their
current documentation, and open an issue if a cell is out of date.

Notes on the partial marks:

- **Obot:** access profiles grant tools but have no deny rule; expiry applies
  to API keys, not to access policies; the audit log records requests and
  filter rejections. The free Community edition is capped at 100 users.
- **ToolHive:** policies can read a tool's read-only and destructive hints but
  there is no caller trust level; agents are matched through token claims.
  Turnkey Okta and Entra ID sign-on and central audit reporting are in the
  paid Enterprise edition.
- **Archestra:** an owner can share an item with another team, without an
  expiry; grants can be removed but do not expire; trust describes a session's
  content. Role-based access control, single sign-on and guardrails are under
  an enterprise licence that is free below 30 users.
- **Microsoft MCP Gateway:** access is by Entra ID application role per
  registered tool or adapter; it lists what a caller can reach but has no
  catalog product.
- **IBM ContextForge:** federates servers that run elsewhere; tool access is by
  visibility and role; API tokens expire and can be revoked.

#### Free, and always free for small teams

MCP Runtime is open source under Apache 2.0. Every feature above is in this
repository: there is no user cap, no licence key and no feature held back for a
paid edition. Running it yourself is free, and it will always be free for small
teams.

#### Agent identity: following the standards

How an agent proves who it is has no settled standard yet. Today MCP Runtime
gives each agent a named identity and a session-bound
[SPIFFE certificate](docs/spiffe-agent-identity.md), and uses OAuth where an MCP
server requires it. We keep a close eye on the agent identity protocols now
being proposed, including the MCP authorization specification and the IETF
workload identity work, and will adopt the one that suits governed MCP access
best instead of inventing our own.

#### How other projects map to the three layers

Many projects work on one or two of these layers. The table places each by the
layers its own documentation emphasises; it is not a feature audit. Project
status was last checked against each repository on 2026-12-27.

| Project | Focus | Closest layers | Compared with MCP Runtime |
|---|---|---|---|
| [Archestra](https://github.com/archestra-ai/archestra) | Enterprise AI platform: MCP gateway, private registry, Kubernetes orchestrator for servers, SSO and RBAC, plus agent and chat features | 1, 2 | Overlaps on hosting and access control inside a broader agent platform. MCP Runtime centers access on grant and session resources. |
| [Obot](https://github.com/obot-platform/obot) | AI governance platform: MCP hosting, catalogs, gateways, access to servers and tools by user or identity-provider group, audit logs | 1, 2 | The closest overlap on hosting and governing servers. MCP Runtime adds per-tool trust and side-effect limits and owner-granted, expiring access for another team. |
| [ToolHive](https://github.com/stacklok/toolhive) | Runs MCP servers in isolated containers, locally or on Kubernetes, with a registry and per-request identity and access policy | 1, 2 | Also overlaps on hosting and policy. MCP Runtime models grants and consented sessions as the unit of access, including across teams. |
| [Microsoft MCP Gateway](https://github.com/microsoft/mcp-gateway) | Reverse proxy and management layer for MCP servers on Kubernetes: routing, lifecycle management, authorization with Entra ID | 1, 2 | Overlaps on Kubernetes lifecycle and routing. MCP Runtime models deployment, grants and consented sessions as resources. |
| [IBM ContextForge](https://github.com/IBM/mcp-context-forge) | Registry and proxy that federates MCP, A2A, REST and gRPC behind one endpoint | 1 (catalog), 2 | Broader protocol federation of servers that run elsewhere. MCP Runtime also deploys the server workloads. |
| [MCPJungle](https://github.com/mcpjungle/MCPJungle) | Self-hosted gateway for developers and teams: one endpoint, discovery, access control | 1 (catalog), 2 | Centers aggregation. MCP Runtime ties access decisions to reconciled cluster resources. |
| [agentgateway](https://github.com/agentgateway/agentgateway) | Data-plane proxy for MCP, agent and model traffic, with RBAC policies and a Kubernetes Gateway API controller | 2 | Focused on routing and policy in the data plane. MCP Runtime owns workload lifecycle and access state. |
| [Agent Router](https://github.com/theagentrouter/agent-router) | Control plane for AI and agent traffic on Envoy; formerly Envoy AI Gateway, now an Agentic AI Foundation project | 2 | Focused on routing, credentials and quotas for model and MCP traffic. MCP Runtime also manages server workloads and session consent. |
| [Kong](https://github.com/Kong/kong) | General API gateway with LLM and MCP gateway features | 2 | General-purpose gateway. MCP Runtime is an MCP-specific control plane for workloads, grants and sessions. |
| [Portkey](https://github.com/Portkey-AI/gateway) | AI gateway, with an MCP gateway that controls which teams and users reach which servers and tools | 2 | Focused on AI traffic. MCP Runtime is self-managed and reconciled from Kubernetes resources. |
| [LiteLLM](https://github.com/BerriAI/litellm) | Model gateway with MCP access, provider routing, keys and spend controls | 2 | Focused on model routing and spend. MCP Runtime focuses on MCP server lifecycle and consented access. |
| [Preloop](https://github.com/preloop/preloop) | Agent control plane: per-tool rules, approvals, model gateway and budgets | 2 | Focused on approvals and model controls for agents on a machine. MCP Runtime combines Kubernetes grants with platform-stored sessions. |
| [OpenZiti MCP Gateway](https://github.com/openziti/mcp-gateway) | Zero-trust network access to MCP tools without public endpoints | 2 (network path) | Focused on networking. MCP Runtime governs workloads and agent access inside Kubernetes. |
| [Unla](https://github.com/AmoyLab/Unla) | Gateway that converts existing APIs and MCP servers into MCP endpoints from configuration | 1 (conversion) | Focused on API conversion. MCP Runtime focuses on deployed workloads and governed sessions. |
| [Composio](https://github.com/ComposioHQ/composio) | Integration layer for agents: toolkits for SaaS products with managed authentication | Tools, not governance | Focused on integration breadth. MCP Runtime focuses on operating MCP workloads and access policy. |
| [Docker MCP Gateway](https://github.com/docker/mcp-gateway) | Local Docker-based MCP server lifecycle, catalog and configuration. The repository was archived on 2026-12-17 | 1 (local) | Focused on local developer workflow. MCP Runtime targets platform-managed Kubernetes. |

The third layer is where MCP Runtime is most specific: access for another team
is granted by the owning team, limited to named tools, and ends on its own.

### When to choose MCP Runtime

Choose MCP Runtime when you want one system to deploy MCP servers into your
cluster, enforce who may call which tool with what trust and consent, and let
the owning team share a server with another team without handing it over.

Another project may fit better if your main need is broad SaaS integrations,
model routing and spend controls, API-to-MCP conversion, remote zero-trust
networking, or a full agent/chat product.

## Development checks

```bash
gofmt -s -l .
go build -o bin/mcp-runtime ./cmd/mcp-runtime
go test ./... -count=1 -race
go vet ./...
```

For targeted tests, e2e setup, and debugging runbooks, use [`AGENTS.md`](AGENTS.md) and the docs site.

## Agent tool configuration

The repo keeps Claude-specific local configuration in [`.claude/`](.claude/README.md). Its `skills` entry is expected to be a symlink to `../.codex/skills`, so Claude Desktop and the Codex CLI discover the same repository skills during local development.

## License

Apache License 2.0. See [LICENSE](LICENSE).
