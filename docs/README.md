# MCP Runtime

MCP Runtime lets teams deploy MCP servers, control which agents may use each
tool, and see what happened when an agent made a call. You can explore user and
team workflows on the public reference platform, then install MCP Runtime in
your own cloud or on-premises environment to manage it yourself.

<div class="docs-home" markdown>
<p class="docs-brand-banner"><img src="assets/brand/mcp-runtime-banner.png" alt="MCP Runtime: deploy, govern, and broker MCP servers using a Kubernetes-native control plane" /></p>
<section class="docs-hero" markdown>
  <div class="docs-hero-copy" markdown>
  <p class="docs-eyebrow">Kubernetes control plane for MCP servers</p>

  <p class="docs-lead">Build and push an MCP server image, deploy it as an <code>MCPServer</code> resource, and control which agents may call which tools with grants and sessions.</p>

  <div class="docs-actions" markdown="span">

[Try the public platform](hosted-quickstart.md){ .docs-button .docs-button-primary }
[Concepts](core-concepts.md){ .docs-button }
[Architecture](architecture.md){ .docs-button }
[Install your platform](self-hosting.md){ .docs-button }
[API reference](api-reference.md){ .docs-button }
[Go packages](https://docs.pkg.mcpruntime.org/github.com/mcp-runtime/mcp-runtime){ .docs-button }

  </div>
  </div>
</section>
</div>

## Choose your path

| I want to… | Start with | Have ready |
|---|---|---|
| See it work on the public platform | [Public platform walkthrough](hosted-quickstart.md) | A user account with team membership; Git, Go and Docker (running) for the example |
| Learn the ideas before touching anything | [Guided tutorials](learn/README.md) | Nothing for module 1; the public platform for module 2; your own installation for module 3 |
| Publish my own MCP server | [Server Publishing](publish-mcp-server.md) | An account on a running platform and Docker |
| Let an agent call my tools and connect a client | [Teams and Access](teams-and-access.md), then [Client Connections](connect-clients.md) | A deployed server and an agent in your team |
| Install the platform in my own cluster | [Platform Installation](self-hosting.md) | A prepared Kubernetes cluster, Docker and `kubectl` |
| Adapt the reference deployment | [Reference deployment](reference-deployment.md) | A chosen Kubernetes distribution and deployment profile |
| Run, monitor and fix a platform | [Runtime Operations](runtime-operations.md), [Troubleshooting](troubleshooting.md) | Admin access to the platform |
| Look up a command, field or resource | [Console and CLI map](ui-and-cli-map.md), [CLI Commands](cli-reference.md), [API and Resources](api-reference.md) | The name of what you are looking for |
| Change MCP Runtime itself | [Local Kind and test mode](contributor/local-kind.md) | A source checkout and the contributor prerequisites |

A ready server confirms deployment. A successful governed tool call also needs
a valid caller identity and policy. If you are not sure where to begin, use
[Getting Started](start-here.md).

<span id="where-to-go-next"></span>

## Documentation sections

The site has seven sections, in the order a newcomer needs them. Each opens
with an overview page that says who it is for, what to have ready and what to
read first.

| Section | Read it when | Kind of page |
|---|---|---|
| [Getting Started](start-here.md) | You are new and want a first result | Tutorials |
| [Server and Client Guides](usage-overview.md) | You have a platform and need to publish, grant access or connect a client | How-to guides |
| [Deployment and Operations](hosting-overview.md) | You install, run or troubleshoot a platform | How-to guides and runbooks |
| [Concepts and Architecture](concepts-overview.md) | You want to understand how resources, identity and policy fit together | Explanation |
| [CLI and API Reference](reference-overview.md) | You know what you want and need the exact command, field or route | Reference |
| [Development and Testing](contributor/README.md) | You change the code, run the tests or cut a release | How-to guides |
| [Implementation Details](internals/README.md) | You need source-level contracts, request flows and component behavior | Explanation and reference |

## How it works

- An `MCPServer` resource describes a server: image, port, route, and the tools it
  exposes with their required trust and side effect. The operator turns it into a
  Deployment, Service, Ingress, and a policy ConfigMap.
- An `MCPAccessGrant` says which agent or team may call which tools, up to what
  trust level. An `MCPAgentSession` carries the trust a person consented to, an
  expiry, and a revoke switch.
- With allow-list policy enabled, the `mcp-gateway` sidecar checks each
  `tools/call` against the grant, any required session, and the tool metadata
  before forwarding it. It emits an audit event with the decision. Observe mode
  forwards calls without enforcing policy.

See [Concepts](core-concepts.md) for details.

## Try a server deployment on the public platform

These commands use `platform.mcpruntime.org` to try the user workflow. For
your own organization, first follow [Platform Installation](self-hosting.md)
and use your platform, registry, and MCP route hostnames.

Prerequisites: a user account with team membership on the platform, the CLI
([walkthrough step 1](hosted-quickstart.md#1-install-the-cli)), and Docker with
its daemon running. Your team slug is your team's short ID. **My workspace**
shows it as the namespace `mcp-team-<team-slug>`.

```bash
mcp-runtime auth login --api-url https://platform.mcpruntime.org --email you@example.com
mcp-runtime server init my-server --tool <tool-name>
mcp-runtime server validate --metadata-dir .mcp
mcp-runtime server build image my-server --tag v1
# Copy the "Push it with: ..." line that this command prints.
mcp-runtime server push --image <image-ref-from-build> --scope tenant
mcp-runtime server deploy my-server --scope tenant --team <team-slug> --metadata-dir .mcp
```

Run these commands from your server's source directory, which must contain a
Dockerfile. `auth login` asks for your password. Use the exact image reference
printed by the build command. Repeat `--tool` for each tool your server offers.
The CLI generates the Kubernetes resources.

To connect an MCP client, follow the [client connection guide](connect-clients.md).
On macOS, the Adapter app manages saved profiles and can install a profile into
Cursor, Codex, Claude Code, or VS Code; other platforms can use the CLI proxy.
The public platform lets you test the connection, but the example tool calls
are denied because it cannot verify which agent made them. The
[walkthrough](hosted-quickstart.md) explains what to expect. To match console
pages with commands, see [Console and CLI](reference-overview.md#console-and-cli).

## Who is this for?

| You are | MCP Runtime gives you |
|---|---|
| **Platform engineer** | Operator, registry, and ingress wiring generated from one resource |
| **Security team** | Per-tool audit trail, trust levels, session revocation, deny rules, compliance evidence |
| **Team lead** | Isolated namespace per team, grants scoped to teams, cross-team access without sharing credentials |
| **Developer** | Try user and team workflows, including sample server deployment and access grants, on the public reference platform |

## Why I built this

I started building MCP servers at work in 2024 and went on to build many of them. Implementing the MCP specification led me to think beyond individual servers: how could teams host MCP servers internally, and how could they authorize access to them? That led me to build an internal platform and an authorization server, drawing on what I learned at work. Now I am bringing those lessons together in MCP Runtime, a platform for hosting, governing, and connecting MCP servers. Here I am building it in the open.

I have been reading the MCP SEPs for gateway and identity management patterns. There are active proposals for exactly these problems. The gateway policy enforcement is a work in progress, and I am following the spec and iterating. MCP still has a long way to go here, and so do I.

## What MCP Runtime installs

`mcp-runtime setup` installs the CRDs, the namespaces in
[Namespaces](namespaces.md), an operator, registry integration, ingress
wiring, and the platform services. Those services include the gateway request
path, grant/session policy materialization, analytics ingest and processing,
dashboard and API services, and observability components.

## Comparison

For how MCP Runtime relates to MCP directories and to other MCP gateways, see
the [README](https://github.com/tavric-labs/mcp-runtime#comparison).

## Governance, audit, and compliance

With allow-list policy enabled, the gateway evaluates `MCPAccessGrant` and any
required `MCPAgentSession` before tool calls reach a server. Checks include
tool-level allow/deny rules, side-effect allowances, trust requirements,
consented trust, expiry, and revocation. Observe mode records decisions but
does not enforce these checks.

Each decision can emit audit and analytics events with the server, namespace,
team ID, human ID, agent ID, session ID, tool name, policy version, decision,
reason, and trust and side-effect context. Use these records to review access,
investigate denied calls, and prepare compliance evidence.

## Before setup

You need a running Kubernetes cluster and a workstation with the CLI
prerequisites installed. `mcp-runtime setup` applies the runtime manifests,
installs the operator and platform services, and wires ingress and registry
resources for your environment.

For provider-specific prerequisites such as container runtime registry trust,
DNS, ingress, TLS, and Kubernetes distribution configuration, start with
[Deployment Options](deployment-targets.md) to choose the right install shape,
then [Cluster Requirements](cluster-readiness.md) for distribution-specific
preparation.

## Project status

MCP Runtime is **alpha**. The architecture is stable enough to evaluate as governed MCP infrastructure, but API and UX details are still evolving. Treat the `v1alpha1` types as the source of truth. A security audit is planned but has not been completed, so do not use this in production without your own review.

## Community

- [GitHub Issues](https://github.com/tavric-labs/mcp-runtime/issues): bug reports and feature requests
- [GitHub Discussions](https://github.com/tavric-labs/mcp-runtime/discussions): questions, ideas, and general discussion
- [Releases](https://github.com/tavric-labs/mcp-runtime/releases): changelog and binary downloads
