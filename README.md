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

MCP Runtime is an open-source Kubernetes control plane for [Model Context Protocol](https://modelcontextprotocol.io/) servers. It runs your MCP servers in your own cluster, decides on every call which agent may use which tool, and records each decision.

![Capabilities](https://img.shields.io/badge/capability%20scorecard-10%20of%2010-2ea44f) ![Licence](https://img.shields.io/badge/licence-Apache%202.0-blue) ![Price](https://img.shields.io/badge/small%20teams-free%2C%20always-2ea44f) ![Stage](https://img.shields.io/badge/stage-alpha-orange) ![Built](https://img.shields.io/badge/built-solo-8250df)

**[Website](https://mcpruntime.org/) · [Docs](https://docs.mcpruntime.org/) · [Quickstart](docs/hosted-quickstart.md) · [Public preview](https://platform.mcpruntime.org/) · [API reference](https://docs.mcpruntime.org/api-reference) · [Articles](https://articles.mcpruntime.org/)**

> [!CAUTION]
> MCP Runtime is alpha software, built by a solo founder. APIs, commands and behavior are still evolving. Use the docs, CRDs and `api/v1alpha1` types as the source of truth before production use.

## What you can do

| You want to | You use | How |
|---|---|---|
| Run an MCP server in your cluster | `MCPServer` resource and the CLI | `mcp-runtime server init`, then `build`, `push`, `deploy`. [Publish a server](docs/publish-mcp-server.md) |
| Decide who may call which tool | Access grant: person, agent or team, per-tool rules, trust ceiling, allowed side effects | `mcp-runtime access grant init`, or the console's Access page. [Teams and access](docs/teams-and-access.md) |
| Give an agent time-limited access | Agent session, with expiry and instant revocation | `mcp-runtime access session init`. [Identity and authorization](docs/identity-and-authorization.md) |
| Connect Claude Code, Cursor or a script | Local adapter with a session-bound certificate | `mcp-runtime adapter proxy --server <name> --agent <id>`. [Connect clients](docs/connect-clients.md) |
| Share a server with another team | Cross-team grant from the owning team, with a required expiry | [Cross-team access](docs/teams-and-access.md) |
| Keep upstream tokens away from agents | Credential broker | `mcp-runtime credential source` and `binding`. [Credential broker](docs/credential-broker.md) |
| See what was allowed and denied | Audit records, dashboards and traces | Console, or the [platform API](docs/api-reference.md) |

Everything else is in the [documentation](https://docs.mcpruntime.org/): concepts, the full [CLI reference](docs/cli-reference.md), and how the [console maps to commands](docs/reference-overview.md#console-and-cli).

## Quick start

```sh
curl -fsSL https://raw.githubusercontent.com/mcp-runtime/mcp-runtime/main/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"
mcp-runtime auth login --api-url <platform-url>
```

- **Try the hosted preview** (no cluster needed): follow the [Quickstart](docs/hosted-quickstart.md). It also covers Windows and the macOS adapter app (`--with-desktop`).
- **Install on your own cluster:** [Getting Started](docs/self-hosting.md), after choosing a [deployment target](docs/deployment-targets.md). `mcp-runtime setup` installs the whole stack.
- **Build from source or run a local Kind cluster:** [Contributor Guide](docs/contributor/README.md).

## Comparison

### MCP gateways and platforms

We divide MCP governance into three layers, and MCP Runtime covers all three in one system:

| | Layer | What it means |
|:-:|---|---|
| 1️⃣ | **Run and catalog the servers** | Build, publish and deploy MCP servers into your own Kubernetes cluster, listed in a private catalog that shows which team owns each one. |
| 2️⃣ | **Identify agents and control tools** | Each agent has a named identity. Per-tool rules, a trust ceiling and allowed side effects limit what it may call, bound to a session that expires and can be revoked. |
| 3️⃣ | **Share across teams** | The team that owns a server grants another team scoped access with a required expiry. The server stays with its owner, and every call is audited. |

#### Why MCP Runtime

- 🕒 **Access that ends on its own.** A grant or session carries an expiry on the authorization itself and can be revoked at any moment. A session never outlives its grant.
- ⚖️ **Policy that weighs trust against what a tool does.** Each tool declares its side effect (read, write or destructive) and the trust it needs. A caller's trust ceiling decides which of those it may run.
- 🎯 **Policy as fine as you need it.** One grant can cover a whole server, or a single tool, resource, prompt or skill for one agent, and can run in monitor mode before it enforces. Rules on a tool's parameters are the next step.
- 🤝 **Sharing that leaves the owner in charge.** The owning team grants another team access to named tools, with a required expiry. No administrator has to hand the server over.
- 💚 **Free, and always free for small teams.** Apache 2.0, no user cap, no licence key, no feature held back for a paid edition.

#### Scorecard

✅ documented · 🟡 partly, or with a limit (see the notes) · ❌ not offered, or not found in the project's documentation

Read from each project's own documentation, repository and pricing page on 2026-12-27. These projects move quickly: check their current documentation, and open an issue if a cell is out of date.

#### 🇮🇳 India-linked

Companies with founding or engineering roots in India.

| Capability | MCP Runtime | [Portkey](https://portkey.ai/docs/product/mcp-gateway) | [TrueFoundry](https://www.truefoundry.com/docs/ai-gateway/mcp-overview) | [Bifrost](https://github.com/maximhq/bifrost) | [Composio](https://github.com/ComposioHQ/composio) | [Akto](https://www.akto.io/mcp-gateway) |
|---|:-:|:-:|:-:|:-:|:-:|:-:|
| Runs your MCP servers in your own Kubernetes cluster | ✅ | ❌ | ✅ | ❌ | ❌ | ❌ |
| Private catalog of your organisation's servers | ✅ | ✅ | ✅ | 🟡 | 🟡 | 🟡 |
| Agents are named identities that access rules can target | ✅ | 🟡 | ✅ | ❌ | ❌ | 🟡 |
| Per-tool allow and deny rules | ✅ | 🟡 | 🟡 | ✅ | ✅ | 🟡 |
| Trust ceiling combined with tool side effects | ✅ | ❌ | 🟡 | ❌ | 🟡 | ❌ |
| Grants and sessions that expire on their own, plus revocation | ✅ | ❌ | 🟡 | 🟡 | ❌ | 🟡 |
| Owning team shares a server with another team, with an expiry | ✅ | 🟡 | 🟡 | ❌ | ❌ | ❌ |
| Every allow and deny decision recorded per call | ✅ | 🟡 | ✅ | 🟡 | 🟡 | 🟡 |
| Upstream credentials stay server-side, never with the agent | ✅ | ✅ | ✅ | ✅ | ✅ | ❌ |
| Every feature free when self-hosted, with no user cap | ✅ | 🟡 | ❌ | 🟡 | ❌ | 🟡 |

<details>
<summary>Notes and sources for the India-linked scorecard</summary>

- **Portkey:** founded in Bengaluru; acquired by Palo Alto Networks in May 2026 and now sold as Prisma AIRS AI Gateway. Servers are registered by URL and proxied. Access is set per workspace by an organisation admin; tool-level authorization is marked "coming soon". The open-source gateway is MIT, but its MCP gateway is not in the released open-source code, and there is no public pricing page.
- **TrueFoundry:** offices in San Jose and Bengaluru. A closed-source commercial product. Agents are a principal and denied calls are traced. Access is granted per server, with per-caller tool subsets through virtual servers; time-limited approvals exist for tool calls, not for ordinary grants; a server's manager can share it with teams, without an expiry. The free tier is limited to 3 users, and self-hosting is on the Enterprise plan.
- **Bifrost (Maxim AI):** offices in India and the US. Apache 2.0 gateway that connects to servers and can run stdio servers as subprocesses. Tools are allowed per virtual key; a key can expire; tool logs record success and error. Single sign-on, custom roles and compliance audit trails are in the Enterprise edition.
- **Composio:** operates from San Francisco and Bengaluru. An integration layer with hosted toolkits; your own MCP servers are added as remote URLs. Tools can be allowed, blocked or held for approval by side-effect hint, with no caller trust level. The free plan is limited to 3 members, and self-hosting is through sales.
- **Akto:** a security proxy in front of servers that run elsewhere, with an approved-server list and time-limited server approvals. It forwards the caller's credentials to the server. Per-tool rules and allow/deny logging are stated on its product page. Pricing is not published.

</details>

#### 🌍 Global

| Capability | MCP Runtime | [Obot](https://docs.obot.ai/) | [ToolHive](https://docs.stacklok.com/toolhive/) | [Archestra](https://archestra.ai/docs/) | [Microsoft MCP Gateway](https://github.com/microsoft/mcp-gateway) | [IBM ContextForge](https://ibm.github.io/mcp-context-forge/) |
|---|:-:|:-:|:-:|:-:|:-:|:-:|
| Runs your MCP servers in your own Kubernetes cluster | ✅ | ✅ | ✅ | ✅ | ✅ | ❌ |
| Private catalog of your organisation's servers | ✅ | ✅ | ✅ | ✅ | 🟡 | ✅ |
| Agents are named identities that access rules can target | ✅ | ✅ | 🟡 | 🟡 | ❌ | ❌ |
| Per-tool allow and deny rules | ✅ | 🟡 | ✅ | 🟡 | 🟡 | 🟡 |
| Trust ceiling combined with tool side effects | ✅ | ❌ | 🟡 | 🟡 | ❌ | ❌ |
| Grants and sessions that expire on their own, plus revocation | ✅ | 🟡 | ❌ | 🟡 | ❌ | 🟡 |
| Owning team shares a server with another team, with an expiry | ✅ | ❌ | ❌ | 🟡 | ❌ | ❌ |
| Every allow and deny decision recorded per call | ✅ | 🟡 | ✅ | 🟡 | ❌ | 🟡 |
| Upstream credentials stay server-side, never with the agent | ✅ | ✅ | ✅ | ✅ | 🟡 | ✅ |
| Every feature free when self-hosted, with no user cap | ✅ | 🟡 | 🟡 | 🟡 | ✅ | ✅ |

<details>
<summary>Notes for the Global scorecard</summary>

- **Obot:** access profiles grant tools but have no deny rule; expiry applies to API keys, not to access policies; the audit log records requests and filter rejections. The free Community edition is capped at 100 users.
- **ToolHive:** policies can read a tool's read-only and destructive hints, but there is no caller trust level; agents are matched through token claims. Turnkey Okta and Entra ID sign-on and central audit reporting are in the paid Enterprise edition.
- **Archestra:** an owner can share an item with another team, without an expiry; grants can be removed but do not expire; trust describes a session's content. Role-based access control, single sign-on and guardrails are under an enterprise licence that is free below 30 users.
- **Microsoft MCP Gateway:** access is by Entra ID application role per registered tool or adapter; it lists what a caller can reach but has no catalog product.
- **IBM ContextForge:** federates servers that run elsewhere; tool access is by visibility and role; API tokens expire and can be revoked.

</details>

#### Other gateways and proxies

These work mainly on the second layer, as a gateway in front of servers you run elsewhere.

| Project | Focus | Compared with MCP Runtime |
|---|---|---|
| [agentgateway](https://github.com/agentgateway/agentgateway) | Data-plane proxy for MCP, agent and model traffic, with RBAC policies and a Kubernetes Gateway API controller; a Linux Foundation project | Routing and policy in the data plane. MCP Runtime also owns the server workloads and access state. |
| [Agent Router](https://github.com/theagentrouter/agent-router) | Control plane for AI and agent traffic on Envoy; formerly Envoy AI Gateway | Routing, credentials and quotas for model and MCP traffic. |
| [Kong](https://github.com/Kong/kong) | General API gateway with LLM and MCP gateway features | General-purpose gateway. |
| [LiteLLM](https://github.com/BerriAI/litellm) | Model gateway with MCP access, provider routing, keys and spend controls | Model routing and spend. |
| [Preloop](https://github.com/preloop/preloop) | Agent control plane: per-tool rules, approvals, model gateway and budgets | Approvals and model controls for agents on a machine. |
| [MCPJungle](https://github.com/mcpjungle/MCPJungle) | Self-hosted gateway for developers and teams: one endpoint, discovery, access control | Aggregation of existing servers. |
| [OpenZiti MCP Gateway](https://github.com/openziti/mcp-gateway) | Zero-trust network access to MCP tools without public endpoints | The network path to a server. |
| [Unla](https://github.com/AmoyLab/Unla) | Converts existing APIs and MCP servers into MCP endpoints from configuration | API conversion. |

#### Agent identity: following the standards

How an agent proves who it is has no settled standard yet. Today MCP Runtime gives each agent a named identity and a session-bound [SPIFFE certificate](docs/spiffe-agent-identity.md), and uses OAuth where an MCP server requires it. We keep a close eye on the agent identity protocols now being proposed, including the MCP authorization specification and the IETF workload identity work, and will adopt the one that suits governed MCP access best instead of inventing our own.

### MCP directories and catalogs

Directories help you find public MCP servers. MCP Runtime runs and governs servers, your own or ones you found in a directory, inside your cluster. The two are complementary, but the line has moved: some directories now sit in the call path too.

| Service | What it is today | In the call path? |
|---|---|:-:|
| [Official MCP Registry](https://registry.modelcontextprotocol.io/) | The official metadata feed for public servers, still in preview. Built for other registries and clients to consume; it does not list private servers. | ❌ |
| [GitHub MCP Registry](https://github.com/mcp) | Server listing with install buttons for GitHub and VS Code users. | ❌ |
| [PulseMCP](https://www.pulsemcp.com/) | Daily-updated directory with a data API. | ❌ |
| [mcp.so](https://mcp.so/) | Independent community directory of servers, clients and skills. | ❌ |
| [Smithery](https://smithery.ai/) | Now part of Arcade. Its proxy and hosting shut down in October 2026; it remains a public registry that links to each vendor's own endpoint. | ❌ |
| [Glama](https://glama.ai/mcp) | Directory that also hosts servers and runs a gateway which carries and logs every tool call. | ✅ |
| [Docker MCP Catalog](https://hub.docker.com/mcp) | Catalog of containerized servers, run locally through the MCP Toolkit in Docker Desktop, whose gateway proxies calls and injects credentials. Its open-source gateway repository was archived in December 2026. | ✅ on your machine |

Cloud and client vendors also keep their own catalogs, such as [Azure API Center](https://learn.microsoft.com/en-us/azure/api-center/register-discover-mcp-server), the [AWS Agent Registry](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/registry.html), and the Claude and Cursor marketplaces.

| | Directories and catalogs | MCP Runtime |
|---|---|---|
| Purpose | Find and install public servers | Host, deploy, govern and audit your own servers |
| Data | Discovery metadata, popularity, install snippets | `MCPServer` resources, grants, sessions, policy decisions, audit events |
| Where it runs | A third-party service or a client feature | Your Kubernetes cluster |
| Who decides access | The service's accounts and plans, where it is in the call path at all | Your grants: per agent, per tool, with trust, consent and expiry |

### When to choose MCP Runtime

Choose MCP Runtime when you want one system to deploy MCP servers into your cluster, enforce who may call which tool with what trust and consent, and let the owning team share a server with another team without handing it over.

Another project may fit better if your main need is broad SaaS integrations, model routing and spend controls, API-to-MCP conversion, remote zero-trust networking, or a full agent and chat product.

## Get involved

MCP Runtime is built solo, in the open. If you run or are evaluating an internal MCP platform, open a [GitHub issue](https://github.com/tavric-labs/mcp-runtime/issues) with your use case, cluster shape or integration feedback: it shapes what gets built next.

Evaluating it for your company? Email [admin@tavric-labs.net](mailto:admin@tavric-labs.net) with what you need.

## Development

```bash
gofmt -s -l .
go build -o bin/mcp-runtime ./cmd/mcp-runtime
go test ./... -count=1 -race
go vet ./...
```

For targeted tests, E2E setup and debugging runbooks, see [`AGENTS.md`](AGENTS.md) and the [Contributor Guide](docs/contributor/README.md). Claude-specific local configuration lives in [`.claude/`](.claude/README.md); its `skills` entry is a symlink to `../.codex/skills`.

## License

Apache License 2.0. See [LICENSE](LICENSE).
