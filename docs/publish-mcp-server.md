# Publish an MCP Server

Publishing turns your Model Context Protocol (MCP) server code into a running,
governed server on your platform. Publish means the whole flow; "deploy" is only
its last step.

1. **Init**: describe the server with `mcp-runtime server init`
2. **Validate**: check that description on your machine
3. **Build**: build the container image
4. **Push**: upload the image to the platform registry
5. **Deploy**: start the server on the platform
6. **Verify**: confirm that it is ready and governed

Then [grant access and connect](#grant-access-and-connect) an agent. Use a
hand-written `MCPServer` manifest only for an admin or GitOps workflow.

**Audience and prerequisites.** This page is for server authors and team
members who publish to a platform. It also covers the admin and GitOps
`MCPServer` path near the end.

- A platform account and a team, or your own platform from
  [Platform Installation](self-hosting.md). The
  [Public Platform Walkthrough](hosted-quickstart.md) shows how to install the
  CLI and log in.
- Docker on your machine, to build and push the image.
- A server that speaks Streamable HTTP MCP and has a `Dockerfile`.

Commands use `mcp-runtime` on `PATH`; source builds use `./bin/mcp-runtime`.
Read top to bottom the first time; later sections are reference.

## Choose an authoring format

You can describe a server in two ways:

- `.mcp` metadata
  Use this for user and team deployments. The CLI creates the metadata and
  handles build, push, and deploy.
- `MCPServer` manifest
  Use this for an admin/operator or GitOps workflow that directly manages the
  Kubernetes resource.

Either way, the operator reconciles a server deployment, service, route, and optional governed request path.

## Recommended workflow: initialize or edit `.mcp` metadata

The CLI reads your server description from YAML files under `.mcp`. These
commands publish a server named `payments` for the team `acme`, so it runs in
the namespace `mcp-team-acme`. Run them from the directory that holds your
server's `Dockerfile`.

```bash
# 1. Init (on your machine)
mcp-runtime server init payments --scope tenant --tool list_invoices --tool-spec refund_invoice:high:destructive

# 2. Validate (on your machine)
mcp-runtime server validate

# 3. Build (needs Docker; sign in first for a tenant server)
mcp-runtime auth login --api-url <platform-url>
mcp-runtime server build image payments --tag v1.0.0

# 4. Push the exact image reference that the build printed
mcp-runtime server push --scope tenant --image <image-ref-from-build>

# 5. Deploy
mcp-runtime server deploy payments --scope tenant --team acme

# 6. Verify
mcp-runtime server status payments --namespace mcp-team-acme
```

For the organization catalog, use `--scope org` (without `--team`); the server
runs in the namespace `mcp-servers-org`, which is also the default `--namespace`
of the status commands.

`server init` creates `.mcp/servers.yaml` with defaults. `--tool <name>` alone
declares a read, low-trust tool. Use
`--tool-spec <name>:low|medium|high:read|write|destructive` to set the trust level
and side effect of each tool. Re-run with `--force` to replace the same server
entry, or edit the generated file.

Example metadata:

```yaml
version: v1
servers:
  - name: payments
    description: Payments MCP server for invoice lookup and refund workflows.
    scope: tenant
    image: registry.example.com/acme/payments
    imageTag: v1.0.0
    route: /payments/mcp
    publicPathPrefix: payments
    port: 8088
    replicas: 1
    gateway:
      enabled: true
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
```

### Metadata fields

- `name`
  The server name.
- `description`
  A short summary shown on the **Servers** page of the console.
- `image`
  The image repository.
- `imageTag`
  The image tag.
- `scope`
  Optional publish destination: `tenant` or `org`. `server init`
  writes `scope: tenant` by default, the private team publish path. `org`
  resolves to the org catalog namespace. `tenant` selects one of the
  authenticated user's team namespaces when you publish through the platform
  API; when generating Kubernetes YAML directly, set `namespace` explicitly for
  team deployments.
- `route`
  The public path of the server (for example `/payments/mcp`).
- `port`
  The container port.
- `replicas`
  The desired replica count.
- `namespace`
  The target namespace.
- `tools`
  Tool inventory for the platform catalog and policy authoring. Include each tool's description when the MCP server SDK exposes one through `tools/list`, and set `sideEffect` to `read`, `write`, or `destructive`. Tool side effects are required when a tool is listed. Optional `riskLevel` (`low`, `medium`, `high`) is informational for catalog and audit views; it does not change gateway authorization.
- `auth`, `policy`, `session`, and `gateway`
  Governed request-path settings. `server init` writes `gateway.enabled: true`, an `allow-list` policy with default decision `deny`, and `session.required: true`, so tool calls go through the adapter/session path by default. Use `--policy-mode`, `--default-decision`, or `--session-required=false` to change those scaffolded values. Init omits platform-managed gateway wiring and auth/session header details unless you override them intentionally.

### Metadata defaults

If fields are omitted, the loader applies defaults:

- image defaults toward the platform registry path
- `server init` writes `scope: tenant` unless you pass `--scope org`
- `scope: org` prefixes default image repositories with `org/` and defaults the
  generated namespace to `mcp-servers-org`
- tag defaults to `latest`
- route is normalized with a leading `/`
- port defaults to `8088`
- replicas default to `1`
- namespace defaults to `mcp-servers-org`
- `server init` omits platform-managed gateway wiring and auth/session header
  details; add those fields only when you intentionally need to override the
  platform/operator defaults

For multi-team deployments, set `scope: tenant` and deploy through
`server deploy --scope tenant` with platform credentials. The platform API
resolves the target team namespace and fills in team ownership. The
namespace is the write boundary for the `MCPServer`, grants, sessions, and
secrets. `server deploy` creates by default; if a server with the same name
already exists, pass `--update` to redeploy it intentionally.
For private registry images, the platform deployment path also creates or
refreshes `mcp-runtime-registry-pull` in that namespace and attaches it to the
workload service account. Raw `kubectl apply` does not run this provisioning;
create the pull Secret in the manifest's namespace before applying raw YAML.

Deploy from metadata:

```bash
mcp-runtime server deploy payments --scope tenant --team acme --metadata-dir .mcp

# Redeploy an existing server after changing metadata or image tag.
mcp-runtime server deploy payments --scope tenant --team acme --metadata-dir .mcp --update

# Optional: write YAML for review or GitOps.
mcp-runtime server generate --metadata-dir .mcp --output manifests/
```

## Build and push the server image

Use one image flow per server so tags stay consistent.

`server push` is the user-facing command for publishing MCP server images
through the authenticated platform API. Registry commands are reserved for
registry administration; use `admin registry push` only for direct Kubernetes
operator debugging.

### Flow A: metadata-driven build with the CLI

```bash
mcp-runtime server build image payments --tag v1.0.0 --platform linux/amd64
```

`server build image` builds the image, resolves the target registry host, tags the local image with that resolved reference, and rewrites matching `.mcp` metadata (`image` and `imageTag`). The command defaults Docker builds to `linux/amd64`, matching common amd64 Kubernetes nodes; set `--platform` or `MCP_DOCKER_PLATFORM` when your target nodes use another architecture. Without `--registry`, the registry host comes from the active `auth login` profile (the registry host saved at login, or `registry.<domain>` derived from a `platform.<domain>` API URL), then `MCP_REGISTRY_INGRESS_HOST`, `MCP_REGISTRY_HOST`, then `MCP_PLATFORM_DOMAIN`, the same order `server push` uses. The command prints the built image ref and the `server push` command to run next. `MCP_REGISTRY_ENDPOINT` is reserved for internal pulls and transfers; it does not configure an Ingress hostname, image name, or credential host. During manifest generation, unqualified and platform-registry image refs are rewritten to the kubelet's internal pull host; external registry refs such as `ghcr.io/owner/image` remain unchanged. When metadata sets `scope: tenant`, the build command uses platform credentials to resolve the same team repository prefix that `server push --scope tenant` uses, so log in first or set `MCP_PLATFORM_API_TOKEN` with a saved or explicit `MCP_PLATFORM_API_URL`.

After this command, push the exact image reference produced by the build output (or read it from the rewritten metadata):

```bash
mcp-runtime auth login --api-url <platform-url>
mcp-runtime server push --scope tenant --image <exact-image-ref-from-build>
```

`server push` requires platform credentials from `mcp-runtime auth login` or
`MCP_PLATFORM_API_TOKEN` with a saved or explicit `MCP_PLATFORM_API_URL`;
unauthenticated pushes are
rejected before Docker or the in-cluster helper starts. `<exact-image-ref-from-build>`
may be a resolved public registry host such as `registry.example.com/acme/payments:v1.0.0`,
or a registry Service address when no public registry Ingress is configured.
Use `--scope org` for org catalog images. Use `--scope tenant` for team
images; if the image name has no repository prefix, the CLI prefixes it with
the authenticated user's sole team slug. For users in multiple teams, initialize
the metadata with a team-scoped repository, for example
`mcp-runtime server init payments --scope tenant --image registry.example.com/acme/payments`,
then run `server build image`, push
the printed image ref and deploy to that team. Explicit tenant repository
prefixes must match one of the user's teams; ambiguous unscoped tenant
repositories are rejected before Docker runs.
The publish scopes are `tenant` and `org`, in both platform modes (`org` and
`public`); `server push` and `server deploy` reject any other scope and list the
enabled ones. Uploads may take up
to `MCP_REGISTRY_PUSH_UPLOAD_TIMEOUT` (default `20m`) on `mcp-runtime-api`;
archives over 512 MiB are rejected with `413`. The saved API URL must be
`https://` when the front door redirects HTTP to HTTPS, or the upload POST
becomes a GET and the API returns `405 method_not_allowed`. The proxy in
front of `/api/v1/runtime/registry/push` must allow a body large enough for
the archive. A 1 MiB default on `/api/` rejects the push even when `/v2/`
is already unlimited.

Then deploy from metadata:

```bash
mcp-runtime server deploy payments --scope tenant --team acme --metadata-dir .mcp
```

### Flow B: manual Docker build, push, and direct platform deploy

Use this when you manage image tags directly and want the platform API to write
the `MCPServer` for you:

```bash
docker build -t payments:v1.0.0 .
mcp-runtime auth login --api-url <platform-url>
mcp-runtime server push --scope tenant --image payments:v1.0.0
mcp-runtime server deploy payments --scope tenant --team acme --image payments --tag v1.0.0
```

Short names like `payments:v1.0.0` are valid for `server push` when that
exact local image tag exists. For `server deploy`, the platform API accepts
short names such as `payments` and resolves them to the configured registry and
scope prefix, for example `<registry>/org/payments` with org scope or
`<registry>/<team-slug>/payments` with tenant scope.
`server deploy --scope org` resolves the org catalog namespace; `--scope tenant` uses the
authenticated user's team namespace unless `--team` or `--namespace` selects one
explicitly. `server deploy` uses the default public route `/<name>/mcp`, and
the operator sets `MCP_PATH` to the path the server receives so the bundled Go,
Python, and Rust examples listen on the route the ingress exposes. The platform API and CLI
deploy flow also default `spec.gateway.enabled: true`, so published servers use
the governed gateway path unless you explicitly provide `spec.gateway`. When
you run `server deploy` from a directory with `.mcp/*.yaml`, the CLI copies the
matching server metadata into the request. If the metadata directory contains
exactly one server, it uses that server's inventory even when the deployed
runtime name is different; this keeps `spec.tools` side-effect metadata in sync
with governance policy.

### Flow C: manual Docker build, push, and manifest apply (admin/GitOps)

Use this when you need full control of `MCPServer` fields and have
admin/operator Kubernetes access. For the normal tenant platform path, use
**Flow A** or **Flow B** with `server deploy`.

```bash
docker build -t payments:v1.0.0 .
mcp-runtime auth login --api-url <platform-url>
mcp-runtime server push --scope org --image payments:v1.0.0
mcp-runtime server apply --file payments.yaml --use-kube
```

## What happens after deploy

After the server description reaches the platform, the operator:

1. stores the `MCPServer` resource in Kubernetes
2. resolves the final image reference
3. creates or updates a `Deployment`
4. creates or updates a `Service`
5. creates or updates an `Ingress`
6. renders gateway policy when governed access is enabled
7. updates `MCPServer.status` with readiness and progress

With the default path-based shape, the server becomes available at:

```text
/{publicPathPrefix}/mcp
```

For the example above, that is:

```text
/payments/mcp
```

## Verify from the CLI

Check that the server is ready. Team servers live in `mcp-team-<team-slug>`, so
pass `--namespace` to these commands:

```bash
mcp-runtime auth login --api-url <platform-url>
mcp-runtime server status --namespace mcp-team-acme
mcp-runtime server get payments --namespace mcp-team-acme
```

In the console: **Servers**, then **View details** on the server.

If the server uses governed access, check the policy the gateway enforces:

```bash
mcp-runtime server policy inspect payments --namespace mcp-team-acme
```

If traffic is failing:

```bash
mcp-runtime server policy inspect payments --namespace mcp-team-acme
mcp-runtime status   # checks login and API reachability only

# Admin/operator only
mcp-runtime ops status
mcp-runtime ops logs gateway --follow
mcp-runtime server logs payments --namespace mcp-team-acme --follow --use-kube
```

## Grant access and connect

A new server denies tool calls until an access grant allows an agent to use it.
Run these after the server is ready.

**1. Find the agent ID.** An agent is a team-owned identity your MCP client uses.

```bash
mcp-runtime agent list acme --status active
```

**2. Create and apply the grant.** This one allows both tools; the agent may
read and make destructive changes.

```bash
mcp-runtime access grant init payments-cursor \
  --namespace mcp-team-acme \
  --server payments \
  --agent-id <agent-id> \
  --tool-rule list_invoices:allow:low \
  --tool-rule refund_invoice:allow:high \
  --side-effect read \
  --side-effect destructive \
  --trust high \
  --output grant.yaml

mcp-runtime server validate --grant-file grant.yaml
mcp-runtime access grant apply --file grant.yaml
```

In the console: **Access control**, then **Create grant**.

**3. Start the adapter** and connect your MCP client:

```bash
mcp-runtime adapter proxy --runtime-url https://mcp.example.com/payments/mcp --server payments --namespace mcp-team-acme --agent <agent-id> --auto-refresh
```

Leave it running and point your MCP client at `http://127.0.0.1:8099`. Sessions
request low trust by default, so add `--requested-trust high` when the agent
needs to call `refund_invoice`. See [Client Connections](connect-clients.md).

### Grant another team

A cross-team grant requires an expiry, at most 168 hours (seven days). Use an
active agent of the other team (`mcp-runtime agent list globex --status active`)
and that team's ID, not its slug (`mcp-runtime agent get <agent-id>`):

```bash
mcp-runtime access grant init payments-globex-cursor \
  --namespace mcp-team-acme \
  --server payments \
  --team-id <globex-team-id> \
  --agent-id <globex-agent-id> \
  --tool list_invoices \
  --expires-in 24h \
  --output grant.yaml

mcp-runtime access grant apply --file grant.yaml
```

`--tool <name>` allows a tool at the `--trust` level (default `low`). Use
repeated `--tool-rule <name>:allow|deny:low|medium|high` when a grant needs mixed
decisions or trust levels.

### Check session files (admin)

Agents get their session from the adapter, so you do not apply one by hand.
Administrators who manage sessions as YAML can write and check one with
`access session init`, which supports `--trust`, `--expires-in`, `--expires-at`,
`--revoked`, and upstream-token secret flags:

```bash
mcp-runtime access session init cursor-session \
  --namespace mcp-team-acme \
  --server payments \
  --human-id <user-id> \
  --agent-id <agent-id> \
  --trust high \
  --expires-in 1h \
  --output session.yaml

mcp-runtime server validate --grant-file grant.yaml --session-file session.yaml
# Platform API session apply is admin-only:
# mcp-runtime access session apply --file session.yaml
```

`server validate` cross-checks grant and session files against the server
metadata before they reach the platform. Both `--grant-file` and
`--session-file` are repeatable, and `--metadata-file <path>` replaces
`--metadata-dir` when the metadata lives outside `.mcp`.

## Retire a server

Use `mcp-runtime server delete <name> --namespace <namespace>` or the UI's
**Retire** action. Both use the same platform retirement operation: disable
grants, revoke sessions, remove all access records referencing that exact
server namespace/name (including records in other namespaces), remove its
exclusively managed analytics credential, and delete the server. Shared image
pull credentials, user-provided secrets, agents, teams, and historical audit
and analytics records are retained.

The operator links issued per-server gateway and ingress-client TLS Secrets to
the MCPServer as non-controller dependents. Retirement garbage-collects those
credentials even when cert-manager keeps Secrets after Certificate deletion.
Reconciliation adds the link only when the issued TLS Secret identifies the
expected Certificate and configured ClusterIssuer; it preserves certificate
data and any cert-manager controller owner. A matching name alone does not
authorize adopting a user-provided credential. Credentials orphaned before
this ownership repair need a separately reviewed cleanup after checking that
no server, Certificate or workload references them.

For servers applied directly through Kubernetes, retirement repairs a missing
namespace-local API credential binding after checking ownership. It waits up to
five seconds for Kubernetes authorization to observe that binding and never
extends credential access to reserved infrastructure namespaces.

A cleanup error means retirement is incomplete. Retry the same command; the
server remains marked as retiring and refuses new access or redeployment while
cleanup completes. Administrators and team owners can still delete, disable,
or revoke existing access through its management endpoints; the retiring
server retains its ownership checks. New grants and manually applied sessions
return `409 Conflict`, and adapter enrollment remains blocked.

If the server was already deleted, a platform admin must
run the same command to recover orphaned grants, sessions, and managed
credentials, because its previous ownership labels are no longer available.
Publishing the same name creates a fresh deployment and requires new access.
The explicit Kubernetes deletion path (`--use-kube`) deletes only the server
object and does not perform platform authorization cleanup.

## External egress for MCP servers

MCP server pods run under a default-deny egress NetworkPolicy. They can reach the
platform API, DNS, observability, the registry, other pods in their namespace and
the ingress controller, and nothing else. A server that calls an external API
(for example `youtube` calling Google) therefore fails with an error such as
`could not reach YouTube` even though its grants, sessions and gateway are
healthy. Declare the hosts the server needs and have an administrator approve
them.

### Declare the hosts

Set `egress` in the server's `.mcp` metadata (or `spec.egress` on the
`MCPServer`), or scaffold it with `mcp-runtime server init --egress-host <host>`
(repeat it for more hosts; `--egress-port` adds ports). `server validate`,
`server build` and `server deploy` check the same rules:

```yaml
spec:
  egress:
    hosts:
      - www.googleapis.com
      - oauth2.googleapis.com
    ports: [443]      # optional; TCP only, defaults to [443]
```

- `hosts` is required when `egress` is set: DNS names only. Wildcards and IP
  literals are rejected.
- `ports` lists TCP ports and defaults to `443`.
- A server without `spec.egress` is unchanged and stays under default-deny.

### Approve it

Declaring egress does not open the network. A platform administrator reviews the
hosts and approves them:

```bash
mcp-runtime server egress approve youtube --namespace mcp-servers-org --use-kube
mcp-runtime server egress revoke  youtube --namespace mcp-servers-org --use-kube
```

Approval currently needs `--use-kube`, which requires administrator cluster
access, because there is no platform API endpoint for it yet. The command pins
the version it read, so it fails instead of approving a declaration that
changed in between. An approval stays in place across a redeploy only while the
hosts and ports are unchanged; changing either one revokes it.

Approval is recorded as the `mcpruntime.org/egress-approved` annotation on the
`MCPServer`. The platform API ignores that annotation on deploy, so a publisher
cannot grant themselves internet access.

### What the operator creates

After approval the operator reconciles one NetworkPolicy owned by the server,
named `<server>-external-egress`. It selects the server's pods and allows the
declared TCP ports to public addresses only. Private (RFC 1918), loopback,
link-local (including the cloud metadata address) and cluster pod and service
ranges stay blocked. Retiring the server or revoking approval removes the policy.

The `ExternalEgressReady` condition on `MCPServer.status` reports the state:

| Reason | Meaning |
|---|---|
| `NotRequested` | The server declares no `spec.egress`. |
| `PendingApproval` | Hosts are declared, no administrator has approved them, and no policy exists. |
| `Applied` | Approved; `<server>-external-egress` is in place. |

### Current limit: hosts are recorded, not enforced by name

Kubernetes NetworkPolicy cannot match hostnames, and the reference cluster has no
FQDN-aware network plugin. This release enforces the approved ports and "public
addresses only" and records the declared hosts for review and audit. It does not
stop an approved server from connecting to another public host on the same port.
Treat approval as permission for outbound HTTPS to the internet, and review the
declared hosts accordingly. Hostname enforcement needs an FQDN-aware plugin or an
egress proxy and is tracked in
[#957](https://github.com/tavric-labs/mcp-runtime/issues/957).

### Troubleshooting

- **`could not reach <service>` in the server log, grants and sessions fine.**
  Check `mcp-runtime server get <name> --namespace <namespace>` for the
  `ExternalEgressReady` condition.
  `NotRequested` means the server never declared `spec.egress`.
- **`PendingApproval`.** An administrator has not approved the declaration.
  Review the hosts, then run `server egress approve`.
- **`Applied` but calls still fail.** Confirm the server needs a port other than
  `443`, that the destination is a public address (private and cluster addresses
  stay blocked by design), and that the name resolves from inside the pod.
- **A hand-applied egress NetworkPolicy already exists.** Declare
  `spec.egress`, approve it, confirm `Applied`, then delete the manual policy so
  one managed policy remains.

Example, the `youtube` server: declare `www.googleapis.com` and
`oauth2.googleapis.com` on port `443`, approve with `server egress approve
youtube`, and its tools can reach Google once `ExternalEgressReady` is `Applied`.

## Common failure points

### Image built, but deploy still points at the wrong image

Check:

- the `spec.image` and `spec.imageTag` in your manifest
- the metadata entry updated by `server build image`
- whether you pushed the exact same image reference (registry/repo/tag) that your metadata or manifest points to

### Image pushed, but server never becomes ready

Check:

- `mcp-runtime server get <name> --namespace <namespace>`
- `mcp-runtime server status --namespace <namespace>`

Most often this is an image reference, image-pull, or routing mismatch.

### Route exists, but governed calls fail

Check:

- `mcp-runtime server policy inspect <name> --namespace <namespace>`
- your grants and sessions (**Access control** in the console)
- `mcp-runtime ops logs gateway --follow` (admin/operator)

### Event count is 0

Check the following (admin/operator cluster access):

- `kubectl get mcpserver <name> -n <namespace> -o yaml`
- `GatewayReady=True` and `PolicyReady=True` on the MCPServer status
- the server pod is `2/2` and includes the `mcp-gateway` sidecar
- `kubectl logs -n <namespace> <pod> -c mcp-gateway`
- `mcp-runtime ops status`
- `mcp-runtime ops logs ingest --follow`
- `mcp-runtime ops logs processor --follow`

Request analytics only exist for traffic that flows through `mcp-gateway`.
The gateway is on by default; the adapter is optional for analytics and is
required only when you enforce grants/sessions via `spec.policy`. If you apply
raw YAML with `kubectl apply` or `server apply --use-kube`, nothing extra is
needed: the operator mounts a projected ServiceAccount token (audience
`mcp-ingest`) into the gateway sidecar and ingest validates it with a
Kubernetes TokenReview, so no ingest key has to be copied into your namespace.
Opt out of emission with:

```yaml
analytics:
  disabled: true
```

## Admin and GitOps workflow: write an `MCPServer` manifest

Start with a minimal manifest:

```yaml
apiVersion: mcpruntime.org/v1alpha1
kind: MCPServer
metadata:
  name: payments
  namespace: mcp-servers-org
spec:
  description: Payments MCP server for invoice lookup and refund workflows.
  image: registry.example.com/org/payments
  imageTag: v1.0.0
  port: 8088
  publicPathPrefix: payments
  gateway:
    enabled: true
```

`namespace: mcp-servers-org` publishes to the organization catalog. For a tenant deployment,
use the team namespace (`mcp-team-<team-slug>`) and set `spec.teamID`: the
platform API fills both when you publish with `server deploy --scope tenant`,
but hand-written YAML must state them explicitly.

### What each field does

- `metadata.name`
  The server name inside the platform. This is also the default public route prefix when you do not override it.
- `metadata.namespace`
  Usually `mcp-servers-org` for a single-team setup. In a multi-team deployment,
  use the team's namespace, for example `mcp-team-acme`; see
  [Multi-team isolation](teams-and-access.md).
- `spec.teamID`
  Stable platform team ID for the server owner. The platform API defaults this
  for team namespaces; hand-written YAML should set it explicitly.
- `spec.description`
  A short summary shown on the **Servers** page of the console.
- `spec.image`
  The image repository to run.
- `spec.imageTag`
  The image tag when the tag is not embedded directly in `spec.image`.
- `spec.port`
  The port your MCP process listens on inside the container.
- `spec.publicPathPrefix`
  The public route prefix. `payments` becomes `/payments/mcp`.
- `spec.egress`
  Optional external hosts and TCP ports the server must reach. Applied only
  after administrator approval; see
  [External egress](#external-egress-for-mcp-servers).
- `spec.gateway.enabled`
  Sends requests through `mcp-gateway` for metrics, traces, and request
  analytics. The sidecar is **on by default** (including `gateway: {}`). Set
  `enabled: false` to opt out. Policy enforcement is separate: omit
  `spec.policy` for observe-mode (tool calls allowed, decisions still recorded);
  set `spec.policy` (for example allow-list + deny) when you want grant/session
  enforcement with the adapter.
- `spec.analytics`
  Analytics emission is on by default whenever the gateway is on and an
  ingest URL is configured. The platform API fills `spec.analytics.ingestURL`
  from `MCP_ANALYTICS_INGEST_URL` when publishing a server; an explicit URL in
  the server metadata takes precedence. The operator also accepts its own
  ingest URL setting. Set `spec.analytics.disabled: true`
  to opt out. The gateway sidecar authenticates to ingest with a projected
  ServiceAccount token the operator mounts automatically; `apiKeySecretRef` is
  an optional override.

`mcp-runtime server deploy` and the platform API (`POST /api/v1/runtime/servers`)
default the gateway on. Hand-written YAML can omit `gateway` or use
`gateway: {}`; only `gateway.enabled: false` disables the sidecar.

### Common edits

- Add `spec.ingressHost` for host-based routing instead of path-based routing.
- Add `spec.servicePort` when you want a Service port other than `80`.
- Add `spec.envVars` or `spec.secretEnvVars` for runtime configuration.
- Add `spec.imagePullSecrets` if your registry requires explicit pull credentials.
- Add `spec.tools` with tool descriptions, trust levels, and side-effect classes so the platform catalog and policy engine mirror the tool summaries clients see from `tools/list`.
- Add `spec.auth`, `spec.policy`, `spec.session`, or `spec.rollout` when you want stricter governance or more delivery control.

Apply the manifest only from an admin/operator workstation. `server apply`
requires `--use-kube`, kubectl, and kubeconfig/RBAC access to the target
namespace. For normal platform workflows, use the platform-backed
`server deploy` flow in Flow A or Flow B.

```bash
mcp-runtime server apply --file payments.yaml --use-kube
mcp-runtime server status --use-kube   # pod detail; omit --use-kube for platform API summary
```

## Related docs

- [Getting Started](self-hosting.md)
- [CLI](cli-reference.md)
- [Runtime](runtime-operations.md)
- [API](api-reference.md)
- [Platform services](platform-services.md)

**Next:** [Teams and Access](teams-and-access.md) sets up teams and grants, then
[Client Connections](connect-clients.md) connects your MCP client through the
adapter.
