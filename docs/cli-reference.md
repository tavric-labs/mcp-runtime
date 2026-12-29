# CLI reference

**Audience:** developers and operators who use the `mcp-runtime` CLI. Read
[Quick reference](#quick-reference) to find a command, then the section for it.
Read the [end-to-end example](#end-to-end-example) first for the whole flow
from sign-in to an allowed and a denied tool call. For a guided first
deployment, see [Publish an MCP server](publish-mcp-server.md).

**Prerequisites:** the `mcp-runtime` CLI on your PATH (source builds use
`./bin/mcp-runtime`) and the URL of a running platform. Commands for users and
team owners need only a platform login (`auth login`). **[Admin]** and
**[Operator]** commands also need cluster access through your kubeconfig. The
`server build image` step needs Docker.

Examples on this page use the example servers in the repository.
Access and adapter examples show a sample managed agent ID
(`agt_01arz3ndektsv4rrffq69g5fav`). For live commands, replace it with an
active ID from `mcp-runtime agent list <team-slug> --status active`; display
names such as `cursor` are not IDs. A team owner or admin can create an agent
with `mcp-runtime agent create <team-slug> --name <name>`.

## Quick reference

| Goal | Commands |
|---|---|
| Log in | `auth login` → `auth use <profile>` |
| Deploy a server | `server init` → `server validate` → `server build image` → `server push` → `server deploy` |
| Grant an agent access | `access grant init` → `server validate --grant-file` → `access grant apply` |
| Bind an upstream credential | `credential source apply --file source.json` → `credential binding apply --file binding.json`; [provider setup and scope](credential-broker.md) |
| Create a session manually | `access session init` → `access session apply` |
| Connect an MCP client | `adapter proxy --server ... --agent-id ... --auto-refresh` |
| Find a tool | `catalog tools` · `catalog tool <name>` |
| Create a team and assign users | `team create` → `team user create` or `team user add` |
| Check platform health | `status` |
| Inspect a running server | `server list` · `server get` · `server policy inspect` |
| View platform logs | `ops status` · `ops logs platform-api` |
| Check setup readiness | `cluster doctor` |
| Inspect workload adapter certificate health | `cluster identity status --server <namespace>/<name>` |
| Diagnose an installed cluster | `cluster diagnostics` |
| Check an OIDC provider before mcp-auth | `auth provider-check` |
| Check whether a tool call would be allowed | `access explain` |

## End-to-end example

One pass from sign-in to an allowed and a denied tool call. Replace
`platform.example.com`, `mcp.example.com`, `acme`, the email, the image ref and
the agent ID with your values. Run the server steps in your server's source
directory, next to its Dockerfile.

```bash
# 1. Administrator: sign in, then create the team and its owner
mcp-runtime auth login --api-url https://platform.example.com --email admin@example.com
mcp-runtime status
mcp-runtime team create acme --name "Acme Corp"
mcp-runtime team user create acme --email alice@acme.com --role owner

# 2. Team owner: publish and deploy the server
mcp-runtime auth login --api-url https://platform.example.com --email alice@acme.com
mcp-runtime server init workspace-demo --scope tenant --tool echo --tool add --tool upper
mcp-runtime server validate
mcp-runtime server build image workspace-demo --tag v1
# use the image ref that the build printed
mcp-runtime server push --image registry.example.com/acme/workspace-demo:v1 --scope tenant
mcp-runtime server deploy workspace-demo --scope tenant --team acme
mcp-runtime server status workspace-demo --namespace mcp-team-acme

# 3. Create an agent (prints the agent ID) and grant it two of the three tools
mcp-runtime agent create acme --name "Build assistant"
mcp-runtime access grant init workspace-ops \
  --server workspace-demo --namespace mcp-team-acme \
  --agent-id agt_01arz3ndektsv4rrffq69g5fav \
  --tool echo --tool add --output grant.yaml
mcp-runtime access grant apply --file grant.yaml

# 4. Run the local adapter and point the MCP client at http://127.0.0.1:8099
mcp-runtime adapter proxy \
  --runtime-url https://mcp.example.com/workspace-demo/mcp \
  --server workspace-demo --namespace mcp-team-acme \
  --agent-id agt_01arz3ndektsv4rrffq69g5fav \
  --auto-refresh --log-level info
```

Call `echo` (granted) and `upper` (not granted) from the MCP client. With
`--log-level info` the adapter logs runtime denials. In another terminal, check
the decisions and the traffic:

```bash
# Find the adapter's session and pass its ID as --session. The human, agent
# or team you do not name is taken from the session; one that you do name
# must match the session's subject
mcp-runtime access session list --namespace mcp-team-acme
mcp-runtime access explain --server workspace-demo --namespace mcp-team-acme \
  --human-id <user-id> --agent-id agt_01arz3ndektsv4rrffq69g5fav \
  --session <session-name> --tool echo
# a denied decision exits with status 1
mcp-runtime access explain --server workspace-demo --namespace mcp-team-acme \
  --human-id <user-id> --agent-id agt_01arz3ndektsv4rrffq69g5fav \
  --session <session-name> --tool upper
mcp-runtime server policy inspect workspace-demo --namespace mcp-team-acme
mcp-runtime server logs workspace-demo --namespace mcp-team-acme --since 30m
mcp-runtime server metrics workspace-demo --namespace mcp-team-acme
```

**Example servers in this repo:**

| Server | Language | Run command | Tools |
|---|---|---|---|
| `oauth-example-go-2025-11-25-gateway` | Go | `go run .` | `whoami`, `aaa-ping`, `echo`, `add`, `upper`, `lower`, `slugify`, `create_task`, `draft_release_note` |
| `example-python-2025-11-25-gateway` | Python | `python app.py` | `echo`, `add`, `multiply`, `upper`, `lower`, `ping`, `reverse` |
| `example-rust-2025-11-25-gateway` | Rust | `cargo run` | `repeat`, `word_count`, `extract_keywords` |
| `oauth-example-typescript-2025-06-18-standalone` | TypeScript | See [the example README](https://github.com/tavric-labs/mcp-runtime/blob/main/examples/oauth-example-typescript-2025-06-18/README-oauth-example-typescript-2025-06-18.md) | `whoami` (server-side OAuth) |

The Go, Python, and Rust examples listen on `http://localhost:8088/mcp` by
default. The Go server validates OAuth tokens directly when OAuth settings are
configured and runs without server auth when they are omitted. The TypeScript
OAuth example listens on port `8081` and uses its standalone server-side OAuth
route. Gateway-enabled examples apply Runtime grants, sessions, policy, and
gateway audit; standalone OAuth validates tokens in the MCP server itself.
`--from-server http://localhost:8088` appends `/mcp` automatically.

Tool discovery first probes MCP `2026-07-28` with [`server/discover` and the
Streamable HTTP compatibility rules](https://modelcontextprotocol.io/specification/2026-07-28/basic/versioning). If the
endpoint returns an HTTP 400 without a recognized modern protocol error, the
CLI falls back to the `2025-11-25` initialize handshake. Unsupported-version
and header-mismatch errors are surfaced; they do not trigger a legacy retry.
This compatibility applies to CLI tool discovery only and does not certify
gateway, adapter, streaming, or extension support for either revision.

## Access model

Three roles control what each command can do:

| Role | Who | How to authenticate |
|---|---|---|
| User | Team member deploying servers | `mcp-runtime auth login` |
| Admin | Platform admin or kube operator | Platform API admin role, or `--use-kube` with cluster-admin RBAC |
| Operator | Cluster operator | `KUBECONFIG` with cluster-admin RBAC; no platform login needed |

Commands on this page are labelled **[User]**, **[Admin]**, or **[Operator]**.

## Profiles

Credentials are saved in `~/.mcpruntime/config.json`. Each `auth login` creates a
named profile. Switch with `auth use` or override for a single command with
`MCP_PLATFORM_API_PROFILE`.

```bash
# Save as the default profile
mcp-runtime auth login --api-url https://platform.example.com

# Save under a named profile
# you are asked for the password (hidden input)
mcp-runtime auth login \
  --api-url https://platform.example.com \
  --email alice@acme.com \
  --profile alice
# Omit --password to be asked with hidden input; the flag value is visible in
# shell history and the process list

# Switch the active profile
mcp-runtime auth use alice

# Use a different profile for one command without switching
MCP_PLATFORM_API_PROFILE=admin mcp-runtime team list

# Check which profile is active
mcp-runtime auth status

# Check every saved profile's API key against its platform (ok / rejected / unreachable)
mcp-runtime auth check

# Switch only if the profile's API key still works on the platform
mcp-runtime auth use alice --check

# Delete one saved profile (not the current one; switch first)
mcp-runtime auth remove old-profile

# Delete all saved profiles on this machine
mcp-runtime auth logout
```

## Command map

| Command | Role | What it does | Guide |
|---|---|---|---|
| `auth` | User | Sign in to the platform and manage saved profiles | [auth](#auth) |
| `auth provider-check` | Operator | Check an OIDC provider before mcp-auth setup | [MCP authorization](mcp-oauth.md) |
| `status` | User | Check your sign-in and that the platform API is reachable | [status](#status) |
| `catalog` | User | Find tools across the servers you can see | [catalog](#catalog) |
| `server` | User / Admin | Publish, deploy and inspect MCP servers | [Publish a server](publish-mcp-server.md) |
| `registry` | Operator | Manage the container image registry (admin) | [registry](#registry) |
| `access` | User / Admin | Control who may use which server and tools | [API reference](api-reference.md) |
| `adapter` | User | Connect an MCP client through a local proxy | [Agent adapter](connect-clients.md) |
| `team` | Admin | Manage teams and their members | [Multi-team](teams-and-access.md) |
| `ops` | Operator | Operate the bundled platform services | [Platform services](platform-services.md) |
| `bootstrap` | Operator | Check cluster prerequisites before setup | [Cluster Requirements](cluster-readiness.md) |
| `setup` | Operator | Install MCP Runtime on a Kubernetes cluster | [setup](#setup) |
| `update` | Operator | Update installed platform services to a release | [update](#update) |
| `cluster` | Operator | Prepare and diagnose the Kubernetes cluster | [Deployment targets](deployment-targets.md) |
| `agent` | User / Admin | Manage agent identities used in grants | [agent](#agent) |
| `credential` | User / Admin / Operator | Manage credential sources and bindings for servers | [Credential broker](credential-broker.md) |
| `user` | Admin | Deactivate platform accounts | [team](#team) |
| `gateway` | Operator | Manage the shared credential gateway | [Credential gateway](#optional-mcp-auth-credential-gateway) |
| `completion` | Any | Generate the autocompletion script for the specified shell | [completion](#completion-commands) |

`server push` publishes an image through the authenticated platform API.
Registry administration is under `registry`. Use `admin registry push` only for
direct Kubernetes operator debugging.

MCP Runtime is alpha software. Commands, flags, and output shapes on this page
may change between releases.

## auth

**[User]**

```bash
# paste an API key at the prompt (create one on the console API keys page)
mcp-runtime auth login --api-url https://platform.example.com

# Non-interactive (CI)
mcp-runtime auth login \
  --api-url https://platform.example.com \
  --token-stdin < token.txt

# Email + password (omit --password to be asked with hidden input)
mcp-runtime auth login \
  --api-url https://platform.example.com \
  --email alice@acme.com \
  --profile alice

mcp-runtime auth use alice
mcp-runtime auth status
mcp-runtime auth logout
```

`--api-url` takes scheme and host only, with no `/api` path. `--username` is an
alias for `--email`; prefer `--email`. Passing `--email` switches from API-key
login to password login with a hidden prompt. `--password` exists only for
non-interactive use; the value lands in your shell history and process list, so
prefer the prompt. `--registry-host` is optional; it saves the registry that
`server build image` uses.

**[Operator]** Check an OIDC provider before enabling the bundled mcp-auth
authorization server. The command fetches
`/.well-known/openid-configuration` and reports what setup needs:

```bash
mcp-runtime auth provider-check --issuer-url https://keycloak.example.com/realms/mcp
```

See [MCP authorization](mcp-oauth.md) for the full provider flow.

## status

**[User]** (saved platform login required)

```bash
mcp-runtime status    # quick platform API check
```

For cluster-side checks, an operator with admin cluster access can run
`mcp-runtime registry status` (registry pod and endpoint) and
`mcp-runtime ops status` (bundled platform workloads). Both use the current
kube context.

`status` checks whether the platform API is reachable and accepts your saved
login, with a five-second timeout. It prints the platform URL and `READY`,
`NOT READY`, `LOGIN REQUIRED`, or `NOT CONFIGURED`. The result line goes to
stdout and the cause to stderr; any result other than `READY` exits with status 1.
`READY` means the authenticated API request succeeded. Use `server list` for
servers and `cluster status` or `ops status` for cluster and workload health.
The command does not query Kubernetes or list servers.

## Scripting and output formats

Commands exit `0` on success and `1` on failure (the CLI entry point exits `1`
for any returned error). Errors go to stderr as `Error: ...`.

Machine-readable output is not uniform, so check the command's `--help`. These
are examples, not an exhaustive list:

| Flag | Commands |
|---|---|
| `--json` (boolean) | `access explain`, `team delete`, `user deactivate` |
| `--output json` (also `-o json` where shown; `catalog` and `server connect-config` also take `yaml`) | `catalog tool`, `catalog tools`, `server logs`, `server metrics`, `server connect-config`, `update`, `adapter service status` |

On `server generate`, `access grant init` and `access session init`, `--output`
is a file or directory path for the written manifests, not a format. On
`adapter service profile client-config` it is the new file for the secret client
configuration. Other `list` and `status` commands, including `status`, `server list`
and `cluster status`, print human text only; do not parse them.

`access explain` separates a deny from an error. A denied decision is printed on
stdout (as JSON with `--json`), then `Error: policy denied: ...` is printed on
stderr and the exit code is `1`. An actual failure, such as a bad policy file or
an unreachable platform, prints only the `Error:` line and no decision.

## catalog

**[User]** platform API only

```bash
mcp-runtime catalog tools
mcp-runtime catalog tools --query invoice --risk high
mcp-runtime catalog tools --namespace mcp-team-acme --side-effect write
mcp-runtime catalog tool refund_invoice --server payments --output json
```

The catalog is read-only. It shows tools from visible servers with trust,
side effect, computed or declared risk, drift (`declared`, `ungoverned`,
`missing`), and copyable connect config.

A `HINT` column appears when a running server advertises, in its MCP tool
annotations, a side effect that needs review: `suggest`, `raise` or
`downgrade_blocked`. JSON output always carries the full `hints` object. Filter with `--hint-review raise`. See
[server tool annotations](core-concepts.md#server-tool-annotations-are-hints).

## server

**[User]** by default, **[Admin]** with `--use-kube`

> Full guide: [Publish an MCP Server](publish-mcp-server.md)

The developer flow: **init → validate → build → push → deploy**.

### server init

`server init` creates `.mcp/servers.yaml` with tool names, trust levels, side effects,
and policy. Tool names must exactly match what your server implements.

Use `--from-server` to discover them from a running local instance:

```bash
# oauth-example-go-2025-11-25-gateway (Go)
cd examples/oauth-example-go-2025-11-25
go run . &
SERVER_PID=$!
mcp-runtime server init workspace-demo --from-server http://localhost:8088
kill $SERVER_PID
# Discovered: aaa-ping, add, create_task, draft_release_note, echo, lower, slugify, upper
```

```bash
# example-python-2025-11-25 (Python)
cd examples/example-python-2025-11-25
pip install "mcp[cli]"
python app.py &
SERVER_PID=$!
mcp-runtime server init data-util --from-server http://localhost:8088
kill $SERVER_PID
# Discovered: add, echo, lower, multiply, ping, reverse, upper
```

```bash
# example-rust-2025-11-25 (Rust)
cd examples/example-rust-2025-11-25
cargo run &
SERVER_PID=$!
mcp-runtime server init text-analysis --from-server http://localhost:8088
kill $SERVER_PID
# Discovered: extract_keywords, repeat, word_count
```

Manual alternative when you already know the tool names:

```bash
# --tool name                         adds an allow rule with read side-effect and low trust
# --tool-spec name:trust:side-effect  full control  (trust: low|medium|high,
#                                                    side-effect: read|write|destructive)
mcp-runtime server init workspace-demo \
  --tool echo \
  --tool add \
  --tool upper \
  --tool-spec create_task:medium:write \
  --tool-spec draft_release_note:medium:write
```

### server validate

Checks tool names before a build. A mismatch causes `tool_side_effect_unknown`
errors at the gateway at runtime.

```bash
mcp-runtime server validate --metadata-dir .mcp

# Point at a servers.yaml outside the default .mcp directory
mcp-runtime server validate --metadata-file config/servers.yaml

# Validate a grant alongside the metadata
mcp-runtime server validate --metadata-dir .mcp --grant-file grant.yaml

# Validate a session manifest, or several grants and sessions at once
mcp-runtime server validate --metadata-dir .mcp --session-file session.yaml
mcp-runtime server validate --metadata-dir .mcp \
  --grant-file grant.yaml --grant-file grant-cross.yaml \
  --session-file session.yaml --session-file session-cross.yaml

# Cross-check against the locally running server
mcp-runtime server validate --metadata-dir .mcp --from-server http://localhost:8088
```

`--grant-file` and `--session-file` are repeatable. `--metadata-file`
overrides `--metadata-dir`.

### server build image

Run from the directory where the Dockerfile lives:

```bash
cd examples/oauth-example-go-2025-11-25
mcp-runtime server build image workspace-demo --tag v1
```

The command prints the exact image ref and the matching push command:

```text
Built image registry.example.com/acme/workspace-demo:v1
Push it with: mcp-runtime server push --image registry.example.com/acme/workspace-demo:v1 --scope tenant
```

Without `--registry`, the registry host comes from the active `auth login`
profile (the registry host saved at login), then `MCP_REGISTRY_INGRESS_HOST`,
`MCP_REGISTRY_HOST`, or `MCP_PLATFORM_DOMAIN`, then cluster discovery.

Builds target `linux/amd64` by default, including on Apple Silicon. Use
`--platform` (or `MCP_DOCKER_PLATFORM`) for another architecture. Without
`--tag`, the tag is the git SHA or `latest`.

For a user in multiple teams, select the team repository when initializing
the server:

```bash
mcp-runtime server init workspace-demo --scope tenant \
  --image registry.example.com/acme/workspace-demo
```

The build keeps that repository, prints it before Docker runs, and rejects an
unscoped tenant repository when the team choice is ambiguous. Use the printed
image ref for `server push` and `server deploy` in the same team.

### server push

Use the exact ref printed by `server build image`:

```bash
mcp-runtime server push \
  --image registry.example.com/acme/workspace-demo:v1 \
  --scope tenant

# Organization-wide catalog instead of your team
mcp-runtime server push --image registry.example.com/acme/workspace-demo:v1 --scope org
```

`server push` requires platform credentials. Use an `https://` API base URL.
Uploads reject redirects that change method, scheme, or origin and report
the final HTTPS origin to configure with `auth login --api-url`. The proxy in front of
`/api/v1/runtime/registry/push` must also allow a large request body. A
server image archive can be hundreds of mebibytes. Publish scopes are `tenant`
(a team) and `org`. For a `tenant` push the caller must belong to a team. An
admin API key with no membership can create the team and still cannot push. Add a user to
the team and push with that user's token.

### server deploy

```bash
mcp-runtime server deploy workspace-demo \
  --scope tenant \
  --team acme \
  --metadata-dir .mcp

# Re-deploy after a code or image change
mcp-runtime server deploy workspace-demo \
  --scope tenant \
  --team acme \
  --metadata-dir .mcp \
  --update
```

`--team` takes the team slug and selects `mcp-team-<slug>`. It is required when
you belong to more than one team.

`server deploy` waits up to five minutes for a pending server. If the operator
sets the server to `Error`, the command stops on its next poll and prints the
status message and the latest false condition reason. A pending timeout also
includes the last observed status and condition. Correct the cause shown in
the error, then rerun with `--update`.

### Full example: oauth-example-go-2025-11-25-gateway

```bash
cd examples/oauth-example-go-2025-11-25

go run . &
SERVER_PID=$!
mcp-runtime server init workspace-demo --from-server http://localhost:8088
kill $SERVER_PID

mcp-runtime server validate --metadata-dir .mcp

mcp-runtime auth use alice
mcp-runtime server build image workspace-demo --tag v1
# prints: registry.example.com/acme/workspace-demo:v1

mcp-runtime server push \
  --image registry.example.com/acme/workspace-demo:v1 \
  --scope tenant

mcp-runtime server deploy workspace-demo --scope tenant --team acme --metadata-dir .mcp

mcp-runtime server list
mcp-runtime server get workspace-demo --namespace mcp-team-acme
mcp-runtime server policy inspect workspace-demo --namespace mcp-team-acme
```

### Inspect and manage

`server list` requires no filter. It lists servers visible to the signed-in user:
the organization catalog, the personal namespace, and
the user's teams. Admins see all servers. The output includes each server's
namespace to distinguish servers with the same name.

A server whose stored `MCPServer` object cannot be read is listed with status
`Invalid` and its metadata only (name, namespace, age). It still counts toward
the owner's active-server limit until it is repaired or deleted.

Use `server list --team acme` to filter to one authorized team. `--team` accepts
a team slug such as `acme`, not a Kubernetes namespace such as `mcp-team-acme`.
Read authorization still applies, including when selecting a team explicitly.
`--namespace` remains useful for catalog-only or personal-only lists, which
have no team slug; for example, `server list --namespace mcp-servers-org`
selects the default organization catalog. Use the namespace shown in list
output for a personal namespace filter. `--team` and `--namespace` are mutually
exclusive.

`server get <name>` prints a JSON detail record from the platform API. Alongside
readiness, endpoint, authentication configuration, and declared tools, it
includes the most recently probed live tools, prompts, and resources when a
probe has completed. When the server advertises protocol extensions,
`live_inventory.extensions` lists each identifier with its settings unchanged.
`runtime_status` reports transport, connection readiness,
authentication source, the last observed error, and the most recent probe time.
The last error is kept after the server recovers: `last_error.resolved` is
`true` once the server is ready again, with `resolved_at` when the recovery time
is recorded, so only an error without `resolved` is a current failure.
For viewers allowed to inspect server activity, it also reports the latest
observed session and tool call. `live_inventory_error` explains why a live
inventory is not available; it can be empty while the first probe is still
running. `live_inventory_reason` is the stable form of the same answer:
`pending` (the probe is still running), `unauthorized` (the server answered 401
or 403; the probe sends no credentials, so this is expected for an OAuth or
adapter-certificate server and does not mean the server is down), `unreachable`
(no HTTP response: DNS, connection, TLS or a NetworkPolicy), `timeout`,
`protocol_error` (the endpoint answered, but not with a usable MCP response),
`invalid_server` (the MCPServer spec could not be read) and `unavailable` (no
probe can be made). Credential values and request payloads are never included.

In explicit direct Kubernetes mode, use
`server list --use-kube --namespace mcp-team-acme`. This requires operator
Kubernetes access, defaults to `mcp-servers-org` when no namespace is supplied, and
does not support `--team`.

```bash
mcp-runtime server list
mcp-runtime server list --team acme
mcp-runtime server get workspace-demo --namespace mcp-team-acme
mcp-runtime server status --namespace mcp-team-acme
mcp-runtime server status workspace-demo --namespace mcp-team-acme
mcp-runtime server connect-config workspace-demo --namespace mcp-team-acme --client claude
mcp-runtime server connect-config workspace-demo --namespace mcp-team-acme --client vscode --output yaml
mcp-runtime server policy inspect workspace-demo --namespace mcp-team-acme
mcp-runtime server delete workspace-demo --namespace mcp-team-acme
mcp-runtime server generate --metadata-dir .mcp --output manifests/
```

`--client` picks which MCP client's configuration to print (`claude`, `cursor`,
`vscode` or `json`; default `json`). `--output` picks how the result is
formatted (`text`, `json` or `yaml`; default `text`). They are independent:
`--client vscode` selects the client, `--output yaml` selects the encoding.

### Server status, logs and metrics [User]

Use your platform login to inspect a single server and its authorized telemetry:

```bash
mcp-runtime server status workspace-demo --namespace mcp-team-acme
mcp-runtime server logs workspace-demo --namespace mcp-team-acme --since 30m --limit 200
mcp-runtime server logs workspace-demo --namespace mcp-team-acme \
  --start 2026-12-24T10:00:00Z --end 2026-12-24T10:20:00Z --limit 300 --output json
mcp-runtime server metrics workspace-demo --namespace mcp-team-acme
mcp-runtime server metrics workspace-demo --namespace mcp-team-acme --links-only
```

`server status [name]` accepts zero or one name. Without a name it retains the
namespace listing. Named status uses the platform's server detail authorization;
Kubernetes pod inventory requires `--use-kube`. The default namespace remains
`mcp-servers-org`; specify a personal or team namespace explicitly.

`server logs` uses the platform API by default, without Kubernetes credentials.
Owners and current team members can read their servers' container logs,
including standalone servers without a gateway. Catalog visibility and a
tool-call grant do not authorize reading someone else's logs. Administrators
retain platform-wide access. Every query uses the live server's immutable UID,
so a recreated name cannot expose the preceding server's logs.

The default log window is the last hour with at most 100 lines. `--since`
accepts positive Go durations such as `30m`, `1h` or `24h`; it cannot be combined
with `--start`. `--start` and `--end` use RFC3339 timestamps with a timezone.
An omitted end uses server time; an explicit end up to five minutes ahead is
resolved down to server time for clock skew. Later ends are rejected. An end
without a start selects the preceding hour. The API enforces a maximum
24-hour window and a limit from 1 through 500; it rejects invalid and conflicting
options. These are query bounds, not a retention guarantee.

Text output prints the selected recent lines in chronological order, with
timestamps and available pod/container names; window/limit notices go to stderr.
`--output json` preserves the structured entries and resolved window/limit
metadata. A full limit does not prove more entries exist. Narrow the window or
raise the allowed limit when needed. Oversized responses require a smaller
limit or narrower window. An empty result does not prove that collection or
retention is healthy.

An explicitly supplied positive `--tail` can select the API line limit instead
of `--limit`; supplying both is an error. API reads do not support unbounded
`--tail=-1`, live `--follow`, or `--previous`. Direct Kubernetes logs retain
their existing operator flags and default tail of 200. API-only time-range and
output options must not be used with `--use-kube`. API failures never fall back
to Kubernetes.

Deploy the bounded-log API before using the new CLI log options. The CLI rejects
a response missing the resolved window/limit contract rather than printing data
from an older server that silently ignored the requested options.

`server metrics` uses the platform API's gateway metric summary (the last hour)
and authorized links. It displays the actual measurement window and units; missing samples
remain unavailable. Use `--output json` for scripts or `--links-only` when only
dashboard/query links are needed. These commands do not provide Kubernetes
CPU/memory metrics. Metrics and Grafana links require a gateway-enabled server;
standalone log access does not expand those capabilities.

Prometheus links point to the authenticated platform query API and require
your API credentials. Grafana links use the browser's platform session after a
supported scoped-Grafana setup migration. When tenant Grafana is not configured,
the CLI reports the availability reason instead of inventing a link. Credentials
are never embedded in URLs. Preparing or installing the CLI does not activate
production Grafana SSO.

### Direct Kubernetes operations (--use-kube) [Admin]

Bind the CLI to an explicit kubeconfig and context once, then use `--use-kube`
without changing kubectl's current context:

```bash
mcp-runtime cluster bind --kubeconfig ~/.kube/prod-mcp-runtime-config --context prod-mcp-runtime
mcp-runtime cluster binding
mcp-runtime server status --use-kube
```

The binding stores only the absolute file path and context under
`~/.mcpruntime/kube-binding.json` (or `$MCP_RUNTIME_CONFIG_DIR`). It overrides
ambient `KUBECONFIG` and the source file's current context for `--use-kube`
commands. Each invocation prints its bound target. An unreadable file or missing
context causes an error; the CLI does not fall back to another cluster.
Binding validates local configuration without contacting the cluster or copying
credentials. It does not change kubectl's configuration, platform API login,
or cluster/setup/update commands that do not use `--use-kube`.

The saved target is used only by commands run with `--use-kube`. `cluster doctor`,
`cluster status`, `cluster diagnostics` and `setup` do not take `--use-kube` and run
against the current kube context; check it with `kubectl config current-context`.

Use `mcp-runtime cluster unbind` to remove the binding. It does not touch your
kubeconfig or current context. Without a binding,
`--use-kube` retains normal kubectl selection through `KUBECONFIG` and the current
context. The binding is local to the user's CLI configuration directory and is
shared by binaries using that directory.

```bash
mcp-runtime server create workspace-demo --image repo/workspace-demo --tag v1 \
  --namespace mcp-team-acme --use-kube
mcp-runtime server apply  --file server.yaml --use-kube
mcp-runtime server export workspace-demo --namespace mcp-team-acme --use-kube
mcp-runtime server patch  workspace-demo --namespace mcp-team-acme \
  --patch '{"spec":{"imageTag":"v2"}}' --use-kube
mcp-runtime server logs   workspace-demo --namespace mcp-team-acme --follow --use-kube
```

## registry

**[Operator]**

```bash
# Inspect
mcp-runtime registry status
mcp-runtime registry info

# Configure an external registry
mcp-runtime registry provision --url registry.example.com
```

Publish MCP server images with [`server push`](#server-push). The registry
group covers operator tasks: status, info, and external registry provisioning.
`admin registry push` is a separate hidden command for direct Kubernetes
debugging and requires cluster-admin access.

## access

**[User]** for grants, **[Admin]** for session `apply`

> Full reference: [API reference](api-reference.md)

Prerequisites: sign in with `auth login`, deploy the target server, and have an
active agent ID (see the note at the top of this page). Pass `--namespace` for
team servers; the default is `mcp-servers-org`.

Tool names in grants must exactly match `.mcp/servers.yaml`. Run
`server validate --grant-file grant.yaml` before applying to catch mismatches
that cause `tool_side_effect_unknown` at the gateway.

### Grants

```bash
# Allow specific tools (read side-effect, low trust)
mcp-runtime access grant init workspace-ops \
  --server workspace-demo \
  --namespace mcp-team-acme \
  --agent-id agt_01arz3ndektsv4rrffq69g5fav \
  --tool echo \
  --tool add \
  --tool upper \
  --output grant.yaml

# Mixed allow/deny rules: --tool-rule name:allow|deny:low|medium|high
mcp-runtime access grant init workspace-ops \
  --server workspace-demo \
  --namespace mcp-team-acme \
  --agent-id agt_01arz3ndektsv4rrffq69g5fav \
  --tool-rule echo:allow:low \
  --tool-rule add:allow:low \
  --tool-rule create_task:deny:medium \
  --output grant.yaml

# Not signed in: name the agent's team ID yourself
mcp-runtime access grant init workspace-ops \
  --server workspace-demo \
  --namespace mcp-team-acme \
  --agent-id agt_01arz3ndektsv4rrffq69g5fav \
  --team-id <team-id> \
  --tool echo \
  --output grant.yaml

# Validate then apply
mcp-runtime server validate --metadata-dir .mcp --grant-file grant.yaml
mcp-runtime access grant apply --file grant.yaml

# Manage
mcp-runtime access grant list
mcp-runtime access grant list    --namespace mcp-team-acme
mcp-runtime access grant get     workspace-ops --namespace mcp-team-acme
mcp-runtime access grant disable workspace-ops --namespace mcp-team-acme
mcp-runtime access grant enable  workspace-ops --namespace mcp-team-acme
mcp-runtime access grant revoke-sessions workspace-ops --namespace mcp-team-acme
mcp-runtime access grant delete  workspace-ops --namespace mcp-team-acme
```

A grant to an agent also needs the agent's team ID. When you are signed in,
`--agent-id` alone is enough: the team ID is looked up and written to
`subject.teamID` for you. Otherwise the file is still written, with a warning,
and `access grant apply` answers `API 422: agent is unknown, inactive, or
outside the subject team` until you pass `--team-id` (see
`mcp-runtime agent get <agent-id>`).

`access grant list` and `access session list` (platform API) end each row with a
`STATUS` column (`active`, `disabled`, `revoked` or `expired`; revoked and
disabled take precedence over expired) and the `EXPIRES` time, or `-` when none is set.

The identity flags are `--human-id`, `--agent-id` and `--team-id` on `access grant init`,
`access session init` and `access explain`, and `--agent-id` on the adapter commands
(`adapter proxy`, `adapter enroll`, `adapter service profile add`). The shorter
`--human`, `--agent` and `--team` spellings are accepted as aliases wherever the
corresponding `-id` flag exists.

`grant revoke-sessions` revokes all active adapter sessions explicitly linked
to the grant, keeps the grant enabled, and records the revocations in the
platform audit trail. It requires platform API authentication; it is not a
direct `--use-kube` operation.

### Sessions

Agents normally get sessions from `adapter proxy`. Use
`session init` + `session apply` only for manual sessions.

Sessions are stored in Postgres, not Kubernetes. `session init` creates YAML
input for admin platform apply; it does not create a CRD manifest. Manage
sessions through the platform API; `--use-kube` session operations are rejected.

```bash
mcp-runtime access session init cursor-session \
  --server workspace-demo \
  --namespace mcp-team-acme \
  --agent-id agt_01arz3ndektsv4rrffq69g5fav \
  --trust low \
  --expires-in 4h \
  --output session.yaml

MCP_PLATFORM_API_PROFILE=admin \
  mcp-runtime access session apply --file session.yaml

mcp-runtime access session list
mcp-runtime access session get      cursor-session --namespace mcp-team-acme
mcp-runtime access session revoke   cursor-session --namespace mcp-team-acme
mcp-runtime access session unrevoke cursor-session --namespace mcp-team-acme
```

### Explain a hypothetical decision

Evaluate a request against the live rendered gateway policy without sending
traffic. Sign in first. The command exits 0 for an allow decision and 1 for a
deny decision. Name the identity with `--human`, `--agent` or `--team` (or take
the human identity from a token's `sub` claim with `--token-file` or
`--token-env`). A server that requires agent sessions denies a request without
one, so also pass `--session` and the `--agent` it was issued to. The session
is read from the platform API, and the human, agent or team you do not name is
taken from it, as the gateway does. `session_not_found` for a session that
`access session list` shows means that an identity you named differs from the
session's subject. Use
`--policy-file` to test a local rendered policy document; the file must include
a valid policy revision.

Servers created with `server init` require agent sessions by default. Pass
`--agent-id <agt_...>` and `--session <id>` (list sessions with
`mcp-runtime access session list`), or the decision is a deny. `--human` takes
the platform user ID (see `mcp-runtime team user list <team-slug>`) or the
IdP `sub` claim. `--team`
takes the team ID, not the slug; `mcp-runtime agent get <agent-id>` shows it.

```bash
mcp-runtime access explain \
  --server workspace-demo \
  --namespace mcp-team-acme \
  --human-id <user-id> \
  --agent-id agt_01arz3ndektsv4rrffq69g5fav \
  --session <session-name> \
  --tool write-file

mcp-runtime access explain \
  --server workspace-demo \
  --namespace mcp-team-acme \
  --human-id <user-id> \
  --agent-id agt_01arz3ndektsv4rrffq69g5fav \
  --session <session-name> \
  --tool write-file \
  --policy-file candidate-policy.json \
  --json
```

### Cross-team access

Team A can grant Team B's agents access to Team A's servers:

```bash
mcp-runtime access grant init workspace-to-globex \
  --server workspace-demo \
  --namespace mcp-team-acme \
  --team-id <globex-team-id> \
  --agent-id agt_01arz3ndektsv4rrffq69g5fav \
  --expires-in 4h \
  --tool echo \
  --tool add \
  --output grant-cross.yaml
mcp-runtime access grant apply --file grant-cross.yaml

# Manual session (administrator only); most agents get sessions from `adapter proxy`
MCP_PLATFORM_API_PROFILE=admin \
  mcp-runtime access session init globex-session \
    --server workspace-demo \
    --namespace mcp-team-acme \
    --team-id <globex-team-uuid> \
    --agent-id agt_01arz3ndektsv4rrffq69g5fav \
    --trust low \
    --expires-in 4h \
    --output session-cross.yaml
MCP_PLATFORM_API_PROFILE=admin \
  mcp-runtime access session apply --file session-cross.yaml
```

See [Multi-team isolation](teams-and-access.md).

The grant expiry is the maximum lifetime of the delegation. Any session issued
from it expires no later than that time, and `--auto-refresh` cannot renew a
session after the grant expires. Use `--expires-at <RFC3339 timestamp>` when a
fixed deadline is more appropriate than a duration.

## adapter

**[User]**

> Full guide: [Agent adapters](connect-clients.md)

The adapter identifies its enrolled session with a client certificate. When the
target configures OAuth (`spec.auth`), it also forwards the local MCP client's
bearer token. Use `adapter enroll` to save a certificate under
`MCP_RUNTIME_CONFIG_DIR/certs` (default `~/.mcpruntime/certs`), or let `proxy`
enroll one in memory at startup with `--server` and `--agent`. The gateway
derives session identity from the verified certificate and, on OAuth-enabled
targets, requires its human identity to match the OAuth subject. Governance
identity headers are not supported.

Prerequisites: sign in with `auth login`, and apply a grant first with
`access grant apply`. The platform issues certificates only when an enabled
`MCPAccessGrant` matches the server, signed-in user, and agent.

`adapter enroll` and automatic `adapter proxy` enrollment request low session
trust by default. Pass `--requested-trust medium|high` (or set
`MCP_RUNTIME_ADAPTER_REQUESTED_TRUST`) when the intended tool needs it. The
platform caps the request at the applicable grant's maximum trust; the CLI
never infers higher consent from a grant.

Before creating a session, `adapter enroll` checks the operator's existing
adapter-certificate choice, matching operator/API issuer and trust domain, issuer
readiness, and the selected route's actual client-certificate TLSOption and
workload CA bundle reference. Configuration drift, unreadable configuration and
routes without client-certificate verification fail with the current readiness
state. `update` installs the required read-only permissions without enabling
certificates on an installation where the operator has them off. The API repeats
these checks before session and certificate issuance. A later failure removes
only the newly created, caller-owned session while it is still pending;
reused and completed sessions survive, including concurrent enrollment cleanup.
Completing enrollment cannot undo an administrator's concurrent revocation.

`--platform-url` takes scheme and host only, with no `/api` path. It overrides the URL saved by `auth login` and defaults to `$MCP_PLATFORM_API_URL`.

```bash
# Enroll and save client.crt, client.key, and ca.crt under ~/.mcpruntime/certs
mcp-runtime adapter enroll \
  --platform-url https://platform.example.com \
  --server workspace-demo \
  --namespace mcp-team-acme \
  --agent-id agt_01arz3ndektsv4rrffq69g5fav \
  --trust-domain mcpruntime.org

# Run with an in-memory certificate and refresh it before expiry
mcp-runtime adapter proxy \
  --runtime-url https://mcp.example.com/workspace-demo/mcp \
  --server workspace-demo \
  --namespace mcp-team-acme \
  --agent-id agt_01arz3ndektsv4rrffq69g5fav \
  --auto-refresh \
  --listen 127.0.0.1:8099

# Reuse files produced by enroll
mcp-runtime adapter proxy \
  --runtime-url https://mcp.example.com/workspace-demo/mcp \
  --tls-client-cert ~/.mcpruntime/certs/<scope>/client.crt \
  --tls-client-key ~/.mcpruntime/certs/<scope>/client.key \
  --tls-ca-bundle ~/.mcpruntime/certs/<scope>/ca.crt

# macOS background daemon. Each server is a path on 127.0.0.1:8099.
mcp-runtime adapter service install
mcp-runtime adapter service start
mcp-runtime adapter service profile add \
  --server workspace-demo \
  --namespace mcp-team-acme \
  --agent-id agt_01arz3ndektsv4rrffq69g5fav \
  --runtime-url https://mcp.example.com/workspace-demo/mcp
mcp-runtime adapter service status --output json
```

`adapter service` is the macOS per-user background daemon:

- `install` copies the universal helper to `~/.mcpruntime/bin/mcp-runtime`,
  writes the LaunchAgent, and starts it.
- It listens only on `127.0.0.1:8099` and serves each profile at
  `http://127.0.0.1:8099/<server>/mcp`. Other localhost ports are not used.
- Each profile presents its own enrolled certificate upstream and forwards the
  MCP client's OAuth bearer when the server requires one. Certificate renewal
  stays bound to the existing session and cannot extend its authorization
  expiry; an expired session needs interactive authorization.
- Export a client configuration with
  `adapter service profile client-config <id> --output FILE`. It contains a
  per-profile local credential, is written owner-only, and never overwrites an
  existing file. The daemon requires that credential.
- `status` reports listener readiness separately from upstream reachability and
  certificate state. `uninstall` keeps profiles unless `--purge` is set.
- Closing the Dock app does not stop the daemon.

The enrollment output prints the actual certificate directory and TLS file
paths. Private keys use mode `0600`; the certificate directory uses mode
`0700`. Set `MCP_RUNTIME_CONFIG_DIR` to store them under another config root.

The local MCP client normally sends OAuth `Authorization` through the proxy.
`--auth-header` (or `$MCP_RUNTIME_AUTH_HEADER`) supplies a static value such as
`Bearer <token>` for clients that cannot attach one. It does not set adapter
identity. Certificate identity requires an `https` runtime URL.

`adapter proxy --auth-mode header` is for upstream servers that own credential
authentication. It requires verified HTTPS and does not enroll a certificate or
create a platform session. Inject local credentials with
`--credential-header-env Header-Name=ENV_NAME` (repeatable) or `--config`.

See [Agent adapters](connect-clients.md#enterprise-mtls-and-spiffe) for gateway and Traefik certificate setup.

The companion app provides profile and lifecycle controls for the daemon. Signed
and notarized release distribution and real desktop lifecycle acceptance still
need release evidence; the package script produces unsigned preview archives
unless `CODESIGN_IDENTITY` and `NOTARY_KEYCHAIN_PROFILE` are both set. See the
[macOS service guide](connect-clients.md#macos-background-adapter-and-companion)
for profile authorization, client configuration and credential handling.

## agent

Create and manage immutable, team-scoped agent identities used by access grants
and sessions. Deactivation retains history and revokes active sessions.

```bash
mcp-runtime agent create acme --name "Build assistant"
mcp-runtime agent list acme --status active --limit 50
mcp-runtime agent list acme --output json
mcp-runtime agent get agt_01arz3ndektsv4rrffq69g5fav
mcp-runtime agent rename agt_01arz3ndektsv4rrffq69g5fav --name "Release assistant"
mcp-runtime agent deactivate agt_01arz3ndektsv4rrffq69g5fav --yes
mcp-runtime agent reactivate agt_01arz3ndektsv4rrffq69g5fav
```

Agent IDs are platform-generated and immutable. Names are unique per team;
inactive agents remain in the directory for history but cannot be selected for
new grants or sessions. Deactivation revokes active sessions. Admins can
manage all teams; team owners manage their own agents; team members can list
and view active agents covered by an applicable grant or their own active
session. The administration workspace includes an
**Agents** directory page.
`agent list --output json` prints `{"agents": [{id, name, status, team}], "next_cursor": ...}`;
`next_cursor` is present only when more pages exist. `server list`, `team list`
and `team user list` accept `--output json` and print an array of the columns
the table shows (`server list --output json` is not available with `--use-kube`).
Agent subjects must be selected from the active directory for the subject's
team. The API rejects unknown, malformed, inactive, and wrong-team agent IDs.

## team

For account-wide cleanup, `mcp-runtime user deactivate <user-id> --yes --json`
permanently disables a platform account and returns non-secret committed cleanup
counts. This administrator-only command removes memberships and revokes stored
API keys, registry credentials, refresh tokens and human MCP sessions, retaining
audit history and the identity tombstone. Repeating cleanup is idempotent.
The signed-in administrator, last active administrator and sole active team
owners are protected; transfer authority first. This differs from membership-only
`team user remove`. See [Teams and access](teams-and-access.md) for the disposable
test-identity workflow and gateway sync/registry bearer expiry limits.

Platform admins create teams. A team owner can add users to their own team
or update their team role.
`team create --json` prints `{id, slug, name, namespace}` and `team user remove --json`
prints `{team, user_id, removed}`.

`mcp-runtime team delete <team-slug> --yes` deletes a team. The team, its
memberships and its namespace record are removed from the platform, so the team
leaves every list and its members lose access to it. You must be a platform
administrator. This cannot be undone here, so `--yes` is required; without it
the command stops and says what will be removed. `--json` prints
`{team, deleted}`. The team's Kubernetes namespace stays, with the MCP servers,
grants and sessions in it, and the team's agents are not deactivated. Delete the
servers and deactivate the agents first if they should stop. The platform does
not refuse to delete a team that still has servers, agents or members. An
unknown slug reports that the team was not found, and a non-administrator is
told that only platform administrators can delete teams.

> Full guide: [Multi-team isolation](teams-and-access.md)

```bash
MCP_PLATFORM_API_PROFILE=admin mcp-runtime team list

MCP_PLATFORM_API_PROFILE=admin mcp-runtime team create acme --name "Acme Corp"

MCP_PLATFORM_API_PROFILE=admin mcp-runtime team user create acme \
  --email alice@acme.com --role owner

# Add an existing platform user to a team or update their team role. Use their
# immutable user ID; their password stays unchanged.
MCP_PLATFORM_API_PROFILE=admin mcp-runtime team user add acme <user-id> --role member

MCP_PLATFORM_API_PROFILE=admin mcp-runtime team user remove acme <user-id>

MCP_PLATFORM_API_PROFILE=admin mcp-runtime team user list acme

# Delete a team's platform record. Its Kubernetes namespace and servers stay.
MCP_PLATFORM_API_PROFILE=admin mcp-runtime team delete acme --yes
```

`team user create` prompts twice for a hidden password. For automation, pass it
through stdin with `--password-stdin`; the command line does not accept a
password value. Removing a team's only owner requires `--confirm-last-owner`.
Membership removal does not delete the platform account or revoke account-wide
API keys and sessions.

After validating a saved login token, the APIs resolve current account and
membership state. Role and membership changes take effect on the next request;
directory outages deny access rather than relying on stale token claims.

Team users log in with the command below. The password is asked for with hidden
input; `--password` would expose it in shell history and the process list.

```bash
# you are asked for the password (hidden input)
mcp-runtime auth login \
  --api-url https://platform.example.com \
  --email alice@acme.com \
  --profile alice
```

`team user create` creates a new password-login account. If the email already
exists, use `team user add` with the existing user's ID. Team owners can manage
users in their own teams. `team init` is deprecated; use `team create`.

## ops

**[Operator]** Requires `KUBECONFIG` with cluster-admin RBAC.

> Full guide: [Platform services](platform-services.md)

```bash
KUBECONFIG=~/.kube/config mcp-runtime ops status
KUBECONFIG=~/.kube/config mcp-runtime ops events

# Logs support --follow, --tail, --since, and --previous
KUBECONFIG=~/.kube/config mcp-runtime ops logs platform-api --since 15m --follow
KUBECONFIG=~/.kube/config mcp-runtime ops logs ingest --tail 200

# Restart
KUBECONFIG=~/.kube/config mcp-runtime ops restart gateway
KUBECONFIG=~/.kube/config mcp-runtime ops restart --all

# Grafana admin credential drift: read-only check, then deliberate recovery
KUBECONFIG=~/.kube/config mcp-runtime ops grafana check
KUBECONFIG=~/.kube/config mcp-runtime ops grafana reset-admin-password --yes

# Port-forward a component locally
KUBECONFIG=~/.kube/config mcp-runtime ops port-forward ui
KUBECONFIG=~/.kube/config mcp-runtime ops port-forward grafana
```

`ops events` lists Kubernetes events in the platform namespaces, oldest first.
It changes nothing; use it when a workload will not start.

Component names for `logs` and `restart`: `analytics-api`, `clickhouse`,
`gateway`, `grafana`, `ingest`, `kafka`, `loki`, `mcp-central-gateway`,
`otel-collector`, `platform-api`, `processor`, `prometheus`, `promtail`, `runtime-api`, `tempo`,
`ui`.

`ops restart` acts immediately, without a confirmation prompt. Check
`kubectl config current-context` first. `--all` restarts every component above,
including the gateway, ClickHouse and Kafka, so expect interruption; Postgres,
the operator, the registry and the ingress controller are not restarted.

`ops port-forward <target>` takes `analytics-api`, `grafana`, `platform-api`,
`prometheus`, `runtime-api` or `ui`, and `--port` and `--address`. The default
local port is the target's service port (`ui` 8082, `grafana` 3000,
`platform-api` 8080, `runtime-api` 8084, `analytics-api` 8085, `prometheus`
9090) and the default address is `127.0.0.1`.

## bootstrap

**[Operator]** Run before `setup` on a fresh cluster.

> Full guide: [Cluster Requirements](cluster-readiness.md)

```bash
mcp-runtime bootstrap
mcp-runtime bootstrap --provider k3s
mcp-runtime bootstrap --apply --provider k3s    # automated fix on k3s
```

## setup

**[Operator]** Runs pre-flight checks before installing anything.

`setup` changes the cluster in your current kube context and does not ask for
confirmation. Check `kubectl config current-context` first. Run it from the
repository root.

```bash
# Recommended: drive all flags from an env file
mcp-runtime setup --env-file config/deployments/mcpruntime-org.env

# Common explicit flags
mcp-runtime setup \
  --with-tls \
  --tls-cluster-issuer letsencrypt-prod \
  --registry-mode bundled-https \
  --platform-mode org \
  --ingress none

mcp-runtime setup --with-tls --acme-email ops@example.com   # Let's Encrypt
mcp-runtime setup --without-platform-stack                         # skip analytics
mcp-runtime setup --test-mode                                # local Kind dev
mcp-runtime setup --test-mode --test-multi-replica             # normal replica layout for tests that need it
```

### Defaults worth knowing

| Flag | Default | Notes |
|---|---|---|
| `--ingress` | `traefik` | `none` leaves an existing ingress controller alone |
| `--ingress-manifest` | `config/ingress/overlays/http` | Use the HTTP overlay for local Kind installs |
| `--registry-mode` | `auto` | Uses a provisioned registry config when present, otherwise the bundled registry |
| `--registry-type` | `docker` | Harbor is not available yet |
| `--registry-storage` | `20Gi` | Bundled registry PVC request, set before first creation. Must be positive. Reruns reject shrinking an existing claim before applying registry resources |
| `--platform-mode` | `org` | Modes: `org` or `public`. Org supports org/team publishing; public is the hosted, internet-facing profile with the same catalogs and scopes, and requires browser login configuration on TLS installs |
| `--pod-egress-cidrs` | empty | Comma-separated destinations team servers may reach on TCP 443. Empty adds no rule. `0.0.0.0/0` is rejected |
| `--pod-egress-except-cidrs` | empty | Pod and service CIDRs kept out of `--pod-egress-cidrs`. Required for a private destination |
| `--storage-mode` | `dynamic` | Use `hostpath` for single-node k3s/minikube/kind with no provisioner |

### Production guardrails

```bash
# Require production-style registry and TLS validation
mcp-runtime setup --registry-mode bundled-https --with-tls --strict-prod

# Enterprise mTLS for gateway and adapter client certificates (requires --with-tls)
mcp-runtime setup \
  --with-tls \
  --tls-cluster-issuer letsencrypt-prod \
  --mtls-cluster-issuer company-workload-ca
```

`--strict-prod` requires TLS, rejects dev-only registry assumptions such as
`registry.local`, and forces a stable production-style registry endpoint.
`--mtls-cluster-issuer` names the cert-manager `ClusterIssuer` for workload
certificates. Production requires a dedicated enterprise-managed workload issuer
with an independent signing root, and `MCP_TRUST_DOMAIN` set. The shared bundled `mcp-runtime-ca` is accepted
for workload identity only in `--test-mode`, which also generates a missing CA.
Full
flow: [Agent adapters](connect-clients.md#enterprise-mtls-and-spiffe).

#### Bundled workload CA lifecycle

**Production:** setup rejects `--mtls-cluster-issuer=mcp-runtime-ca` before TLS
provisioning. Renaming the issuer or copying its root to another Secret does not
make it independent: CA-backed issuers must use a separate signing key from the
bundled registry/internal-TLS CA. A workload issuer also cannot be the issuer
selected for internal registry TLS. This release supports enterprise-owned
workload PKI; it does not offer a production bundled-workload-CA lifecycle.

Before setup, the PKI administrator must provision a dedicated workload
`ClusterIssuer` and retain ownership of its signing keys. Setup requires its
current generation to be Ready. For a CA-backed issuer, the certificate/key must
match, the certificate must have CA constraints and `keyCertSign`, be currently
valid, and have at least 180 days remaining. Missing, unreadable and invalid
Secrets fail closed. The public CA chain must be complete, ordered from the
signing CA to its self-signed root, and verifiable: an intermediate signed by
the registry root is still shared trust and is rejected. The final root also
needs at least 180 days remaining. No CA signing key anywhere in the workload
chain may be reused in the registry chain, including an intermediate key
reissued under a different root. Vault/Venafi-backed issuers retain their provider's health,
backup and key-custody responsibilities. ACME and self-signed issuers are not
workload signing roots. Setup never prints private material.

To migrate an existing shared-root installation, preserve the registry CA,
registry leaf and node registry trust. Have the PKI administrator provision the
independent workload issuer, distribute its public trust to the adapter clients,
and select it with `--with-tls --mtls-cluster-issuer=<dedicated-issuer>`. Do not
delete or replace the registry CA to initialize workload identity. Existing
workload identities need the overlap procedure below before issuer migration.

**Test mode:** the bundled root may still serve both local registry and workload
certificates. Setup generates it only when absent, rejects invalid/expired
material, and warns below 180 days remaining. A failed API read is not treated
as an absent Secret and never triggers root generation.

The production PKI owner must maintain an encrypted, access-controlled off-host
backup of signing material, issuer configuration and public trust, or the external
provider's equivalent disaster-recovery mechanism. Restrict Secret/key access to
that owner and the signer. Practice restore on a disposable target: recover the
same root/key, validate its fingerprint and certificate/key match, restore issuer
readiness and public trust, then re-run setup and the read-only identity health
command. A new root is a rotation, not recovery of a lost root. Never place
plaintext key exports in logs, shell history or support artifacts.

For an enterprise-managed rollover, record the old root fingerprint and expiry,
verify the encrypted backup, publish old+new public trust to every adapter and
gateway/Traefik trust consumer **before** issuer cutover, and verify both chains.
The PKI owner then changes the issuer, explicitly renews gateway/Traefik leaves
and renews/re-enrolls adapters through supported adapter workflows. cert-manager
does not automatically reissue leaves when a CA Secret changes. Keep overlapping
trust until all old leaves and maximum adapter certificate lifetimes have drained;
only then remove old trust. Registry/public-TLS issuers and certificates stay
outside this workload rotation. During rollback, restore the old issuer but retain
both roots until any newly issued leaves have also migrated or expired. Confirm
root and leaf expiry with `cluster identity status` and monitor signer readiness;
a successful setup is not continuous expiry monitoring.

Gateways reload their mounted client-CA bundle every minute, independently of
serving-certificate changes. Publish old and new public CAs during the overlap;
after leaf migration, removing the retired root takes effect for new TLS
handshakes, including TLS session resumption, once the updated mount is observed.
An unreadable, malformed, private-key-bearing or oversized replacement is rejected
and the last validated trust remains active. Reload failures appear in gateway
logs without file contents or key material. Existing TLS connections retain their
connection lifetime; root retirement does not revoke an existing agent session.
Use the supported session-revocation workflow when immediate access revocation
is required. The enterprise PKI owner performs root creation, trust distribution,
issuer cutover, backup/recovery and leaf reissuance; the gateway trust reload
handles a valid updated mount without requiring a gateway restart.

### Local and single-node clusters

```bash
# Single-node cluster without a dynamic provisioner
mcp-runtime setup --test-mode --storage-mode hostpath \
  --ingress-manifest config/ingress/overlays/http

# Build and publish the setup images in parallel
mcp-runtime setup --test-mode --parallel-builds
```

`--parallel-builds` only parallelizes image build and publish; cluster,
registry, TLS, and rollout sequencing are unchanged.

### Optional mcp-auth authorization server

The bundled OAuth authorization server is opt-in. Check the provider first with
`auth provider-check`, then enable it:

```bash
mcp-runtime setup \
  --with-tls \
  --with-mcp-auth-server \
  --mcp-auth-connectors-file connectors.json \
  --mcp-auth-connector keycloak \
  --mcp-auth-signing-key-secret mcp-auth-signing-key
```

Outside `--test-mode`, setup derives the issuer from `MCP_PLATFORM_DOMAIN`; the
issuer and each server's `auth.issuerURL` can be overridden explicitly. The
operator reconciles accepted resources from OAuth MCPServer audiences, so
`--mcp-auth-resource-url` is only an optional bootstrap value. The signing-key
Secret remains required. With managed TLS, setup provisions the issuer
certificate. Full walkthrough:
[MCP authorization](mcp-oauth.md).

Key env vars for `--env-file` (see `config/deployments/mcpruntime-org.env.example`):

| Env var | Flag |
|---|---|
| `MCP_PLATFORM_DOMAIN=example.com` | derives all three ingress hostnames |
| `MCP_SETUP_WITH_TLS=1` | `--with-tls` |
| `MCP_SETUP_TLS_CLUSTER_ISSUER=letsencrypt-prod` | `--tls-cluster-issuer` |
| `MCP_SETUP_MTLS_CLUSTER_ISSUER=company-workload-ca` | `--mtls-cluster-issuer` |
| `MCP_ACME_EMAIL=ops@example.com` | `--acme-email` |
| `MCP_SETUP_REGISTRY_MODE=bundled-https` | `--registry-mode` |
| `MCP_SETUP_PLATFORM_MODE=org` | `--platform-mode` |
| `MCP_SETUP_INGRESS=none` | `--ingress` |
| `MCP_SETUP_SKIP_CERT_MANAGER_INSTALL=1` | `--skip-cert-manager-install` |

Deeper guides: [Cluster Requirements](cluster-readiness.md),
[Deployment targets](deployment-targets.md), and
[Getting started](self-hosting.md#4-production-style-install).

## update

**[Operator]** Update an installed MCP Runtime platform to a release.

```bash
mcp-runtime update --to v0.5.0 --dry-run
mcp-runtime update --release-manifest ./platform-manifest.json
mcp-runtime update --to v0.5.0 --only ui,platform-api --yes
mcp-runtime update --release-manifest ./platform-manifest.json --crds ./platform-crds.yaml --yes
mcp-runtime update --to v0.3.1 --release-manifest ./platform-manifest.json --build --source . --yes
```

The target comes from a release component manifest (service -> image
repository, tag, optional digest), selected with `--to` (fetches the manifest
attached to that GitHub release) or `--release-manifest` (local path or https
URL). update compares it with the images running in the cluster and patches
only the Deployments whose images changed, one at a time, waiting for each
rollout. Every component the release changes is included; unchanged components
are left alone.

When a release sets `crdChange`, the published `platform-manifest.json` embeds
CustomResourceDefinition YAML in the `crds` field (and the release also ships
`platform-crds.yaml`). update applies only CRD objects whose live spec differs
from the release, waits until each written CRD is Established, then rolls
images. Pass `--crds` only when a local manifest omits the embedded bundle.
With `--only`, CRD apply is skipped so a scoped image update cannot mutate
cluster schemas; re-run without `--only` to apply schema changes. `--dry-run`
prints the plan only and does not apply CRDs or roll images.

A release can also declare the ServiceAccounts, RBAC and supported platform
NetworkPolicies its workloads need
(`platformObjects`) and per-component Deployment wiring (ServiceAccount, token
mount and required env). update creates or corrects only those declared objects
and fields before rolling images, so a release such as v0.7.2 (gateway-to-ingest
ServiceAccount token auth) needs no full setup. Declared RBAC is validated: no
wildcard or `escalate`/`bind`/`impersonate` rules, platform-owned names and
namespaces, and bindings only to roles in the same bundle for platform
ServiceAccounts. Wiring adds or corrects only the declared fields and keeps
other env; it applies on its own when an image is unchanged, and previous
wiring is restored if a rollout fails. Objects are additive and are not rolled
back. With `--only`, platform objects are skipped, and a workload whose wiring
needs a ServiceAccount that does not exist is blocked until you re-run without
`--only`. The plan lists each object (`create`, `update` or `skipped`) and the
wiring change per component.

The resource-history kubelet policy derives exact node host CIDRs on TCP 10250
from setup-provisioned serving trust and current node UID/InternalIP pairs,
both during planning and when applying. Missing trust permits no destinations;
invalid or unreadable trust stops the operation. Update preserves the trust
ConfigMap and never copies arbitrary live egress rules. Rerun supported setup
after replacing nodes or changing serving trust; `--dry-run` is read-only.

Release-declared ConfigMap keys are applied while preserving unrelated keys;
dependent workloads restart and failed rollouts restore the previous keys.
`--platform-mode org|public` also sets `PLATFORM_MODE` in existing shared
ConfigMaps, prepares the required catalog namespaces, and restarts runtime-api,
platform-api and UI. Missing mode-dependent manifest entries become config-only
entries, preserving their images. Namespace selection comes from the target
cluster's shared configuration, never the workstation environment. Existing
namespaces must already be managed catalogs with the requested scope; update
refuses to adopt an existing namespace that is not a managed org catalog. The
former `mcp-servers-public` namespace is no longer managed and can be deleted by
the operator. Catalog namespaces are additive and retained on rollback or a later mode change. `--only` skips
ConfigMaps and catalog preparation and cannot be combined with `--platform-mode`.

When a platform-api, runtime-api or analytics-api rollout is planned, update first
makes sure the platform token key pair exists. It keeps an existing
`JWT_SIGNING_KEY` and `JWT_VERIFY_KEY`, generates a signing key when none exists,
adds its public key to the verification set, and writes `JWT_SIGNING_KEY` only to
platform-api's credentials Secret and `JWT_VERIFY_KEY` to the platform-api,
runtime-api and analytics-api Secrets, verifiers before platform-api. Existing
verification keys and other Secret keys, including a legacy `JWT_SECRET`, are
never removed, and a signing key that cannot be parsed stops the update before
any change. platform-api rolls after runtime-api and analytics-api. `--dry-run`
reports the provisioning without writing and never prints key material.

The same rollouts wire the key env from those Secrets, as the release declares in
`config/release/wiring.yaml`: platform-api gets `JWT_SIGNING_KEY` and runtime-api
and analytics-api get `JWT_VERIFY_KEY`, each a `secretKeyRef` to the service's own
credentials Secret, and the retired `JWT_SECRET` env is removed from the three
Deployments. Setup renders the same references from `k8s/`, and a test keeps the
two in step. A failed rollout restores the previous env, including `JWT_SECRET`,
so the prior release still starts. Other env is untouched. Release wiring may
declare `secretEnv` (Secret references) and `removeEnv` (retired variables);
`--dry-run` lists these as wiring drift.

Apart from those two keys, update never modifies Secrets, PVCs, cert-manager
Issuers/Certificates, Services, or Ingresses, other RBAC, or Deployment
settings other than the wiring a release declares, and never deletes or recreates
workloads. mcp-auth and cert-manager are skipped unless selected with `--include-auth`, `--include-cert-manager`, or
`--only`.

With `--build`, update builds and pushes Built-component images from the release
plan that are missing from the registry (from `--source`, default `.`), then
rolls Deployments that still run an older tag. Builds run sequentially by
default (`--build-parallelism 1`); raise carefully. Failed builds retry once
and cancel sibling builds. Existing tags are reused except for commit-tagged
release images: these are rebuilt from a clean checkout of the exact source
commit even if the tag exists. Without `--build`, images must already be
published.
Source verification ignores inherited `GIT_*` variables, so a Git hook or
another repository's environment cannot redirect the commit and cleanliness
checks away from the selected `--source` checkout.
Registry probes for external Docker targets run before builds, including commit-tagged images, so invalid
Docker registry credentials fail before an expensive build. `--dry-run` skips
registry access and does not require Docker. Bundled `.svc.cluster.local`
registries use the selected cluster's publishing transport rather than a
workstation Docker probe.
Published release manifests tag Runtime-built images with the full source
commit (`vX.Y.Z-g<commit>`), so images from another release commit have a
different registry tag. update compares their release version without treating
the commit suffix as a prerelease downgrade. A registry that permits overwrites
can still change the contents of an existing tag; use immutable tags or digest
pins when that guarantee is needed.

The plan always shows the kube context and cluster ID. Without `--dry-run`,
update asks for confirmation (or requires `--yes` when not interactive).
Relative repositories resolve against the registry of the running image.

| Flag | Default | Notes |
|---|---|---|
| `--to` | none | Target release version (for example v0.5.0); fetches that release's platform-manifest.json unless `--release-manifest` is set |
| `--release-manifest` | none | Release component manifest path or https URL; its version must match `--to` when both are set |
| `--crds` | none | CRD multi-document YAML path or https URL when the manifest omits embedded `crds` (optional; `--to` also tries `platform-crds.yaml`) |
| `--dry-run` | `false` | Print the update plan and exit without changing the cluster |
| `--yes` | `false` | Apply without the interactive confirmation prompt |
| `--only` | all non-opt-in components | Comma-separated components to consider |
| `--include-auth` | `false` | Include the mcp-auth authorization server |
| `--include-cert-manager` | `false` | Include cert-manager images (patch releases only; CRDs are not upgraded) |
| `--allow-downgrade` | `false` | Allow a target version lower than the installed version |
| `--rollback-on-failure` | `true` | Restore previous images of workloads changed in this run if a rollout fails |
| `--timeout` | `5m0s` | Rollout wait timeout per workload |
| `--output` | `text` | Output format: text or json |
| `--build` | `false` | Build and push Built-component images from `--source` before rolling; release commit images are always rebuilt |
| `--source` | `.` | Repository root used with `--build` (must contain `go.mod`, `services/` and `k8s/`) |
| `--image-platform` | `MCP_IMAGE_PLATFORM` or `linux/amd64` | Docker `--platform` for `--build` |
| `--build-parallelism` | `1` | Max concurrent image builds with `--build` |
| `--platform-mode` | unchanged | `org` or `public`; prepares catalogs and restarts mode-dependent services; incompatible with `--only` |
| `--kubeconfig`, `--context` | current kubeconfig context | Target cluster |
| `--expect-cluster-id` | none | Refuse to run unless the target cluster ID (`kube-system` namespace UID, shown in the plan) matches; guards against a renamed or wrong context |

Components: `operator`, `gateway-proxy`, `platform-api`, `runtime-api`,
`analytics-api`, `ingest`, `processor`, `ui`, `doctor-smoke` (image only, no
workload), plus the opt-in `mcp-auth`, `cert-manager-controller`,
`cert-manager-webhook`, and `cert-manager-cainjector`. Changing
`gateway-proxy` makes the operator re-render MCPServer gateway sidecars, so
tenant MCP server pods restart.

Manifest shape (`platform-manifest.json`, attached to each GitHub release):

```json
{
  "apiVersion": "mcpruntime.org/v1alpha1",
  "kind": "PlatformRelease",
  "version": "v0.5.0",
  "registry": "",
  "crdChange": true,
  "crds": "apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\n...",
  "components": [
    {"name": "platform-api", "repository": "mcp-platform-api", "tag": "v0.5.0-g0123456789abcdef0123456789abcdef01234567", "digest": "sha256:..."}
  ]
}
```

A component is updated when its repository or tag differs, or when the manifest
digest differs from the digest in the spec or the digest the pods are running.
A digest in the manifest pins the workload to `repo:tag@digest`, so reruns are
exact no-ops. A downgrade is refused unless you pass `--allow-downgrade`. If a
rollout fails, update stops, restores the previous images by default, and
prints `kubectl rollout undo` / `kubectl set image` recovery commands. ConfigMap
keys written by the update are restored before the workloads roll back. A
ConfigMap that cannot be restored is listed as `rollback-failed` with the keys
to restore or remove and the `kubectl` command to use (`configMapRollbackErrors`
with `--json`). Required
RBAC: `get`/`list` on namespaces, deployments, and pods; `patch` on
deployments; and when `crdChange` is set, cluster-scoped
`get`/`create`/`update` on `customresourcedefinitions.apiextensions.k8s.io`
plus API discovery.

## cluster

**[Operator]**

> Full guide: [Deployment targets](deployment-targets.md)

```bash
mcp-runtime cluster status
mcp-runtime cluster init
mcp-runtime cluster config --ingress traefik
mcp-runtime cluster provision --provider kind --nodes 3
mcp-runtime cluster provision --provider eks --name prod-mcp

# Pin a kubeconfig and context for --use-kube commands only
mcp-runtime cluster bind --kubeconfig ~/.kube/config --context kind-mcp-runtime
mcp-runtime cluster binding
mcp-runtime cluster unbind

mcp-runtime cluster cert status
mcp-runtime cluster cert apply
mcp-runtime cluster cert wait --timeout 10m

mcp-runtime cluster doctor                                   # pre-setup readiness
mcp-runtime cluster identity status --server mcp-servers-org/example-server # workload issuer/route mTLS health
mcp-runtime cluster diagnostics --kubeconfig ~/.kube/config --context <context> # post-setup diagnostic

# Repair operator RBAC from this release after an image-only update.
mcp-runtime cluster operator-rbac apply --kubeconfig /path/to/kubeconfig --context prod --dry-run
mcp-runtime cluster operator-rbac apply --kubeconfig /path/to/kubeconfig --context prod --yes
```

`operator-rbac apply` reconciles the product-owned operator ClusterRole. Run it
from inside the repository checkout; preview with `--dry-run`, then pass `--yes`. If
bundled MCP Auth is installed, it also grants the operator `patch` on only the
`mcp-platform/mcp-auth-server` Deployment. It does not change workload images,
Secrets, or tenant namespace bindings.

`cluster identity status` is a read-only check for a selected MCPServer. It
compares the operator deployment's adapter-certificate, issuer, and trust-domain
settings with the runtime API's configured values; checks workload
`ClusterIssuer` readiness; and reports the selected route's client-certificate
TLSOption, public CA subject, issuer, SHA-256 fingerprint, expiry, and trusted
bundle fingerprint. Both deployments resolve the selected container's literal
environment, ConfigMap key references and declared `envFrom` sources using
Kubernetes precedence. Unreadable or Secret-backed configuration is a failed
check; it is never reported as disabled. The check follows the route's actual
TLSOption, including explicit overrides, and rejects plaintext routes or options
that do not verify client certificates. Adapter certificates disabled in the operator are reported
as off by choice. The command reads only the public `ca.crt`/`tls.ca` fields and
never reads or prints Secret private keys or credentials.

## Command and flag reference

Taken from `--help`. Every command also accepts `-h, --help` and `--debug`
(enable debug mode with structured error logging). The root command accepts
`-v, --version`. Run `mcp-runtime <command> --help` for the full text and
examples.

### auth commands

Sign in to the platform and manage saved profiles.

```text
# Sign in to the platform and save a profile
mcp-runtime auth login [flags]
      --api-url string         Platform URL, required (scheme and host, no /api path)
      --email string           Platform account email for password login
      --password string        Platform account password (visible in shell history and the process list; omit with --email to be asked with hidden input)
      --profile string         Profile name to save as (defaults to admin, the email local part, or default)
      --registry-host string   Image registry host:port to use with docker (optional)
      --skip-verify            Save the API key without checking it with the platform
      --token string           API key (visible in shell history and the process list; prefer --token-stdin or the prompt)
      --token-stdin            Read the API key from stdin (non-interactive)
      --username string        Alias for --email

# Delete all saved platform profiles on this machine
mcp-runtime auth logout [flags]

# Check an OIDC provider before mcp-auth setup
mcp-runtime auth provider-check [flags]
      --issuer-url string   OIDC issuer URL (HTTPS; discovery is fetched from /.well-known/openid-configuration)

# Show saved sign-in details without contacting the platform
mcp-runtime auth status [flags]

# Check saved profiles' API keys with their platforms
mcp-runtime auth check [profile...] [flags]

# Delete one saved platform profile
mcp-runtime auth remove <profile> [flags]

# Switch to another saved platform profile
mcp-runtime auth use <profile> [flags]
      --check   Verify the profile's API key with the platform before switching
```

### status commands

Check your sign-in and that the platform API is reachable.

```text
# Check your sign-in and that the platform API is reachable
mcp-runtime status [flags]
```

### access commands

Control who may use which server and tools.

All `access` commands accept:

```text
      --use-kube   Admin only: change Kubernetes directly with kubectl instead of the platform API (admin/dev/test)
```

```text
# Check whether a tool call would be allowed
mcp-runtime access explain [flags]
      --agent-id string      Agent ID (agt_...; see mcp-runtime agent list <team-slug>)
      --human-id string      Human ID: platform user ID or the sub claim from your identity provider
      --json                 Print a JSON decision for scripting
      --namespace string     Namespace of the server; team servers use mcp-team-<team-slug> (default "mcp-servers-org")
      --policy-file string   Local rendered policy JSON file (skips live policy lookup)
      --rpc-method string    MCP JSON-RPC method to evaluate (default "tools/call")
      --server string        Server name (required)
      --session string       Agent session ID to evaluate
      --team string          Team ID, not the slug (see mcp-runtime agent get <agent-id>)
      --token-env string     Environment variable containing a JWT; its sub claim is used as the human identity
      --token-file string    File containing a JWT; its sub claim is used as the human identity
      --tool string          Tool name to evaluate

# Apply a grant file
mcp-runtime access grant apply [flags]
      --file string   YAML file to apply (required)

# Delete an access grant
mcp-runtime access grant delete <name> [flags]
      --namespace string   Namespace of the grant; team resources use mcp-team-<team-slug> (see the NAMESPACE column of list) (default "mcp-servers-org")

# Disable a grant
mcp-runtime access grant disable <name> [flags]
      --namespace string   Namespace of the grant; team resources use mcp-team-<team-slug> (see the NAMESPACE column of list) (default "mcp-servers-org")

# Enable a grant
mcp-runtime access grant enable <name> [flags]
      --namespace string   Namespace of the grant; team resources use mcp-team-<team-slug> (see the NAMESPACE column of list) (default "mcp-servers-org")

# Get an access grant
mcp-runtime access grant get <name> [flags]
      --namespace string   Namespace of the grant; team resources use mcp-team-<team-slug> (see the NAMESPACE column of list) (default "mcp-servers-org")

# Write a grant file to review and apply
mcp-runtime access grant init <name> [flags]
      --agent-id string                  Agent ID (agt_...; see mcp-runtime agent list <team-slug>)
      --expires-at string                Optional RFC3339 expiry timestamp
      --expires-in string                Optional relative expiry duration, for example 1h or 30m
      --force                            Replace output file if it already exists
      --human-id string                  Human ID: platform user ID (see mcp-runtime team user list <team-slug>) or the sub claim from your identity provider
      --mode string                      Grant policy mode: enforce or monitor (default "enforce")
      --namespace string                 Namespace to create the grant in, and the server's namespace unless --server-namespace is set (default "mcp-servers-org")
      --output string                    Output manifest path (default "grant.yaml")
      --policy-version string            Policy version (default "v1")
      --server string                    Server name (required)
      --server-namespace string          Namespace of the server (default: the value of --namespace)
      --side-effect stringArray          Allowed side effect class: read, write, or destructive; repeat for multiple (default [read])
      --subject-from-token-file string   File containing a JWT; its sub claim becomes the human subject (grant to the identity a client will present; cannot be combined with --human-id)
      --team-id string                   Team ID, not the slug; looked up from --agent-id when you are signed in (see mcp-runtime agent get <agent-id>)
      --tool stringArray                 Tool name to allow; repeat for multiple tools
      --tool-rule stringArray            Tool rule as name:allow|deny:low|medium|high; repeat for mixed trust or deny rules
      --trust string                     Maximum trust level: low, medium, or high (default "low")

# List access grants
mcp-runtime access grant list [flags]
      --all-namespaces     List every namespace unless --namespace is set; use --all-namespaces=false to list only the default namespace (mcp-servers-org) (default true)
      --namespace string   List only this namespace (team resources use mcp-team-<team-slug>)

# Revoke every session issued from a grant
mcp-runtime access grant revoke-sessions <grant-name> [flags]
      --namespace string   Namespace of the grant; team resources use mcp-team-<team-slug> (see the NAMESPACE column of list) (default "mcp-servers-org")

# Apply a session file
mcp-runtime access session apply [flags]
      --file string   YAML file to apply (required)

# Delete an access session
mcp-runtime access session delete <name> [flags]
      --namespace string   Namespace of the session; team resources use mcp-team-<team-slug> (see the NAMESPACE column of list) (default "mcp-servers-org")

# Get an access session
mcp-runtime access session get <name> [flags]
      --namespace string   Namespace of the session; team resources use mcp-team-<team-slug> (see the NAMESPACE column of list) (default "mcp-servers-org")

# Write a session file for an administrator to apply
mcp-runtime access session init <name> [flags]
      --agent-id string                Agent ID (agt_...; see mcp-runtime agent list <team-slug>)
      --expires-at string              Optional RFC3339 expiry timestamp
      --expires-in string              Optional relative expiry duration, for example 1h or 30m
      --force                          Replace output file if it already exists
      --human-id string                Human ID: platform user ID (see mcp-runtime team user list <team-slug>) or the sub claim from your identity provider
      --namespace string               Namespace to create the session in, and the server's namespace unless --server-namespace is set (default "mcp-servers-org")
      --output string                  Output manifest path (default "session.yaml")
      --policy-version string          Policy version (default "v1")
      --revoked                        Initialize the session as revoked
      --server string                  Server name (required)
      --server-namespace string        Namespace of the server (default: the value of --namespace)
      --team-id string                 Team ID, not the slug (see mcp-runtime agent get <agent-id>)
      --trust string                   Consented trust level: low, medium, or high (default "low")
      --upstream-token-key string      Secret key for --upstream-token-secret (default "token")
      --upstream-token-secret string   Optional Secret name containing an upstream token

# List access sessions
mcp-runtime access session list [flags]
      --all-namespaces     List every namespace unless --namespace is set; use --all-namespaces=false to list only the default namespace (mcp-servers-org) (default true)
      --namespace string   List only this namespace (team resources use mcp-team-<team-slug>)

# Revoke an agent session
mcp-runtime access session revoke <name> [flags]
      --namespace string   Namespace of the session; team resources use mcp-team-<team-slug> (see the NAMESPACE column of list) (default "mcp-servers-org")

# Restore a revoked session
mcp-runtime access session unrevoke <name> [flags]
      --namespace string   Namespace of the session; team resources use mcp-team-<team-slug> (see the NAMESPACE column of list) (default "mcp-servers-org")
```

### adapter commands

Connect an MCP client through a local proxy.

```text
# Create and save a client certificate for your own adapter
mcp-runtime adapter enroll [flags]
      --agent string             Agent ID (agt_...; see mcp-runtime agent list <team-slug>) (default: $MCP_RUNTIME_ADAPTER_AGENT)
      --namespace string         Namespace of the server; defaults to your primary namespace (default: $MCP_RUNTIME_ADAPTER_NAMESPACE)
      --platform-url string      Platform API base URL; overrides the URL stored by mcp-runtime auth login (default: $MCP_PLATFORM_API_URL)
      --requested-trust string   Explicit session trust request: low, medium, or high; capped by the grant (default: low or $MCP_RUNTIME_ADAPTER_REQUESTED_TRUST)
      --server string            Server name; creates a session and client certificate for it (default: $MCP_RUNTIME_ADAPTER_SERVER)
      --trust-domain string      Optional platform SPIFFE trust domain override; defaults to the domain returned by the platform

# Run a local proxy that connects an MCP client to a server
mcp-runtime adapter proxy [flags]
      --agent string                        Agent ID (agt_...; see mcp-runtime agent list <team-slug>) (default: $MCP_RUNTIME_ADAPTER_AGENT)
      --auth-header string                  Static OAuth Authorization value when the local MCP client does not send one, e.g. "Bearer <token>" (default: $MCP_RUNTIME_AUTH_HEADER)
      --auth-mode string                    Adapter authentication mode: certificate (default) or header for upstream-owned credential authentication (env MCP_RUNTIME_AUTH_MODE)
      --auto-refresh                        Renew the in-memory adapter certificate a few minutes before expiry (default: $MCP_RUNTIME_ADAPTER_AUTO_REFRESH)
      --config string                       Adapter YAML file containing authMode, runtimeURL, and credentialHeaders source references
      --credential-header-env stringArray   Inject a credential from a local environment variable: Header-Name=ENV_NAME (repeatable; overrides that header's config source)
      --host-header string                  Override the Host header sent to the runtime (default: $MCP_RUNTIME_HOST_HEADER)
      --listen string                       Local listen address (default: $MCP_RUNTIME_LISTEN_ADDR or 127.0.0.1:8099)
      --log-level string                    Adapter log level: info logs runtime denials (default: $MCP_RUNTIME_LOG_LEVEL)
      --max-inbound-bytes int               Maximum inbound JSON-RPC body bytes the proxy buffers before responding with 413 (default: $MCP_RUNTIME_MAX_INBOUND_BYTES or 16777216)
      --namespace string                    Namespace of the server; defaults to your primary namespace (default: $MCP_RUNTIME_ADAPTER_NAMESPACE)
      --no-xforwarded                       Do not set X-Forwarded-* headers when forwarding to the runtime
      --platform-url string                 Platform API base URL; overrides the URL stored by mcp-runtime auth login (default: $MCP_PLATFORM_API_URL)
      --protocol-version string             Default MCP protocol version; the HTTP proxy forwards the client's own header (default: $MCP_RUNTIME_PROTOCOL_VERSION or 2025-06-18)
      --request-timeout string              HTTP request timeout for adapter→runtime calls, e.g. 30s (default: $MCP_RUNTIME_REQUEST_TIMEOUT)
      --requested-trust string              Explicit session trust request: low, medium, or high; capped by the grant (default: low or $MCP_RUNTIME_ADAPTER_REQUESTED_TRUST)
      --runtime-url string                  Server URL, https://<mcp-host>/<server>/mcp, shown in the server details in the console (default: $MCP_RUNTIME_URL)
      --server string                       Server name; creates a session and client certificate for it (default: $MCP_RUNTIME_ADAPTER_SERVER)
      --tls-ca-bundle string                Path to PEM CA bundle to verify the runtime's TLS certificate (default: $MCP_RUNTIME_TLS_CA_BUNDLE)
      --tls-client-cert string              Path to PEM client certificate for mTLS to the runtime (default: $MCP_RUNTIME_TLS_CLIENT_CERT)
      --tls-client-key string               Path to PEM client key for mTLS to the runtime (default: $MCP_RUNTIME_TLS_CLIENT_KEY)
      --tls-insecure-skip-verify            Skip verification of the runtime TLS certificate (Kind/Traefik local default cert; same as curl -k). Client certificates are still presented when configured (default: $MCP_RUNTIME_TLS_INSECURE_SKIP_VERIFY)
      --trust-domain string                 Optional platform SPIFFE trust domain override for adapter certificate enrollment; default: $MCP_TRUST_DOMAIN

# Install and start the background service (macOS)
mcp-runtime adapter service install [flags]

# Show recent redacted daemon logs
mcp-runtime adapter service logs [flags]

# Add a profile and print its local MCP URL once
mcp-runtime adapter service profile add [flags]
      --agent string          Agent ID (agt_...; see mcp-runtime agent list <team-slug>)
      --namespace string      Namespace of the server
      --platform-url string   Platform URL (default: your sign-in)
      --runtime-url string    Server URL, https://<mcp-host>/<server>/mcp (required)
      --server string         Server name (required)
      --team string           Team label shown in status

# Write an MCP client configuration with this profile's local credential
mcp-runtime adapter service profile client-config <id> [flags]
      --output string   New owner-only file for the secret client configuration (refuses overwrite)

# Remove a profile
mcp-runtime adapter service profile remove <id> [flags]
      --purge   Delete stored credentials for the profile

# Restart the adapter daemon
mcp-runtime adapter service restart [flags]

# Start the adapter daemon
mcp-runtime adapter service start [flags]

# Show daemon and profile status
mcp-runtime adapter service status [flags]
      --output string   Output format: text or json (default "text")

# Stop the adapter daemon
mcp-runtime adapter service stop [flags]

# Stop and remove the background service
mcp-runtime adapter service uninstall [flags]
      --purge   Delete saved profiles and local credentials
```

### agent commands

Manage agent identities used in grants.

```text
# Create an agent in a team
mcp-runtime agent create <team-slug> [flags]
      --name string   Display name, 1-64 characters (required)

# Deactivate an agent
mcp-runtime agent deactivate <agent-id> [flags]
      --yes   Confirm deactivation and session revocation

# Show an agent's details
mcp-runtime agent get <agent-id> [flags]

# List agents in a team
mcp-runtime agent list <team-slug> [flags]
      --cursor string   Continue from the token printed after a previous list ("More agents are available; pass --cursor ...")
      --limit int       Maximum records (1-200) (default 50)
  -o, --output string   Output format: text or json (default "text")
      --query string    Show only agents whose name contains this text (case-insensitive)
      --status string   Show only agents with this status: active or inactive

# Reactivate an agent
mcp-runtime agent reactivate <agent-id> [flags]

# Rename an agent without changing its ID
mcp-runtime agent rename <agent-id> [flags]
      --name string   New display name, 1-64 characters (required)
```

### catalog commands

Find tools across the servers you can see.

```text
# Show one tool by name
mcp-runtime catalog tool <name> [flags]
      --drift string         Drift filter: declared, ungoverned, missing
      --hint-review string   Server annotation filter: suggest, raise, downgrade_blocked, match
      --namespace string     Namespace filter
  -o, --output string        Output format: table, json, yaml (default "table")
  -q, --query string         Search text
      --risk string          Informational risk level filter: low, medium, high
      --server string        Server name filter
      --side-effect string   Side effect filter: read, write, destructive
      --team string          Filter to a team slug (for example, acme); a team ID is also accepted
      --trust string         Required trust filter: low, medium, high

# List tools across the servers you can see
mcp-runtime catalog tools [flags]
      --drift string         Drift filter: declared, ungoverned, missing
      --hint-review string   Server annotation filter: suggest, raise, downgrade_blocked, match
      --namespace string     Namespace filter
  -o, --output string        Output format: table, json, yaml (default "table")
  -q, --query string         Search text
      --risk string          Informational risk level filter: low, medium, high
      --server string        Server name filter
      --side-effect string   Side effect filter: read, write, destructive
      --team string          Filter to a team slug (for example, acme); a team ID is also accepted
      --trust string         Required trust filter: low, medium, high
```

### server commands

Publish, deploy and inspect MCP servers.

All `server` commands accept:

```text
      --use-kube   Use direct Kubernetes mode with kubectl; requires admin/operator cluster access (admin/dev/test only)
```

```text
# Build a server image and record it in .mcp metadata
mcp-runtime server build image <server-name> [flags]
      --context string         Build context directory (default ".")
      --dockerfile string      Path to Dockerfile (default "Dockerfile")
      --metadata-dir string    Directory containing metadata files (default ".mcp")
      --metadata-file string   Path to metadata file
      --platform string        Docker build platform (overrides MCP_DOCKER_PLATFORM) (default "linux/amd64")
      --registry string        Registry URL (defaults to platform registry)
      --tag string             Image tag (defaults to git SHA or 'latest')

# Run a server on the platform
mcp-runtime server deploy <name> [flags]
      --image string           Container image repository (optional when .mcp metadata provides image)
      --metadata-dir string    Directory containing .mcp metadata files (default ".mcp")
      --metadata-file string   Path to .mcp metadata file
      --namespace string       Target namespace (optional when --team is provided)
      --port int32             Container port (default 8088)
      --replicas int32         Replica count (default 1)
      --scope string           Publish scope: tenant or org
      --service-port int32     Service port (default 80)
      --tag string             Container image tag (default "latest")
      --team string            Team slug to resolve target namespace
      --update                 Update an existing server instead of failing when the name already exists

# Write server YAML files from .mcp metadata
mcp-runtime server generate [flags]
      --metadata-dir string    Directory containing .mcp metadata files (default ".mcp")
      --metadata-file string   Path to .mcp metadata file
      --output string          Output directory for generated MCPServer manifests (default "manifests")

# Describe a new server in .mcp/servers.yaml
mcp-runtime server init <name> [flags]
      --default-decision string   Default policy decision: allow or deny (default "deny")
      --egress-host stringArray   External DNS name the server must reach (for example www.googleapis.com); repeat for multiple. An administrator must approve it with 'server egress approve --use-kube'
      --egress-port int32Slice    TCP port for --egress-host (default 443); repeat for multiple (default [])
      --force                     Replace an existing metadata entry with the same server name
      --from-server string        Discover tools by calling tools/list on a running MCP server at this URL (e.g. http://localhost:8088); discovered names are merged with --tool flags, and a tool the server annotates as writing or destructive is seeded with that side effect
      --image string              Container image repository (default: server name)
      --metadata-dir string       Directory where servers.yaml will be written (default ".mcp")
      --policy-mode string        Policy mode: allow-list or observe (default "allow-list")
      --port int32                Container port (default 8088)
      --scope string              Publish scope: tenant or org (default "tenant")
      --session-required          Require adapter-issued agent sessions (default true)
      --tag string                Container image tag (default "latest")
      --tool stringArray          Tool name to add with read side-effect metadata; repeat for multiple tools
      --tool-risk string          Informational risk level for seeded tools: low, medium, or high
      --tool-spec stringArray     Tool metadata as name:low|medium|high:read|write|destructive; repeat for mixed trust or side effects

# Upload a server image to the platform
mcp-runtime server push [flags]
      --image string   Local image to push (required); use the ref printed by server build image <name>, also saved in .mcp/servers.yaml
      --name string    Override target repository/name
      --scope string   Publish scope: tenant or org

# Validate .mcp metadata and optional grant/session YAML files
mcp-runtime server validate [flags]
      --from-server string         Verify tool names against a locally running MCP server at this URL
      --grant-file stringArray     MCPAccessGrant YAML to validate against the server metadata; repeat for multiple files
      --metadata-dir string        Directory containing servers.yaml (default ".mcp")
      --metadata-file string       Explicit path to a servers.yaml file (overrides --metadata-dir)
      --session-file stringArray   MCPAgentSession YAML to validate against the server metadata; repeat for multiple files

# Print client connection config for an MCP server
mcp-runtime server connect-config <name> [flags]
      --client string      Client config shape: claude, cursor and json print mcpServers; vscode prints servers (default "json")
      --namespace string   Namespace (team servers: mcp-team-<slug>; see server list) (default "mcp-servers-org")
  -o, --output string      Output encoding (not the client): text prints the same JSON as json; yaml prints YAML. Use --client to pick the client shape (default "text")

# Delete an MCP server
mcp-runtime server delete <name> [flags]
      --namespace string   Namespace (team servers: mcp-team-<slug>; see server list) (default "mcp-servers-org")

# Show the details of one server
mcp-runtime server get <name> [flags]
      --namespace string   Namespace (team servers: mcp-team-<slug>; see server list) (default "mcp-servers-org")

# List MCP servers
mcp-runtime server list [flags]
      --namespace string   Catalog or personal namespace filter; Kubernetes namespace with --use-kube
  -o, --output string      Output format: text or json (platform API only) (default "text")
      --team string        Filter to an authorized team slug (for example, acme; platform API only)

# View server logs
mcp-runtime server logs <name> [flags]
      --end string         Platform API: window end as RFC3339 with timezone
      --follow             Follow log output (direct Kubernetes mode only)
      --limit int          Platform API: maximum log lines to return (1-500) (default 100)
      --namespace string   Namespace (team servers: mcp-team-<slug>; see server list) (default "mcp-servers-org")
      --output string      Platform API: output format (text|json) (default "text")
      --previous           Show logs from the previous container instance (direct Kubernetes mode only)
      --since string       Only return logs newer than a relative duration like 5m or 1h
      --start string       Platform API: window start as RFC3339 with timezone
      --tail int           Recent log lines. Default 200 applies only with --use-kube (-1 for all); the platform API uses --limit (default 100), and a positive --tail there is treated as --limit (default 200)

# Show traffic metrics and dashboard links for a server
mcp-runtime server metrics <name> [flags]
      --links-only         Print authorized observability links without metric values
      --namespace string   Namespace (team servers: mcp-team-<slug>; see server list) (default "mcp-servers-org")
      --output string      Output format: text or json (default "text")

# Show the access policy the gateway enforces for a server
mcp-runtime server policy inspect <name> [flags]
      --namespace string   Namespace (team servers: mcp-team-<slug>; see server list) (default "mcp-servers-org")

# Show whether servers are ready
mcp-runtime server status [name] [flags]
      --namespace string   Namespace (team servers: mcp-team-<slug>; see server list) (default "mcp-servers-org")

# Apply a server YAML file to Kubernetes
mcp-runtime server apply [flags]
      --file string   YAML file with MCPServer manifest

# Create a server directly in Kubernetes
mcp-runtime server create <name> [flags]
      --file string        YAML file with server spec
      --image string       Container image
      --namespace string   Namespace (default "mcp-servers-org")
      --tag string         Image tag (default "latest")

# Approve the declared external egress of an MCP server
mcp-runtime server egress approve <name> [flags]
      --namespace string   Namespace (default "mcp-servers-org")

# Revoke the external egress approval of an MCP server
mcp-runtime server egress revoke <name> [flags]
      --namespace string   Namespace (default "mcp-servers-org")

# Export a server as YAML from Kubernetes
mcp-runtime server export <name> [flags]
      --file string        Write the manifest to a file instead of stdout
      --namespace string   Namespace (default "mcp-servers-org")

# Patch a server directly in Kubernetes
mcp-runtime server patch <name> [flags]
      --namespace string    Namespace (default "mcp-servers-org")
      --patch string        Inline JSON/YAML patch document
      --patch-file string   Path to a JSON/YAML patch document
      --type string         Patch type (merge|json|strategic) (default "merge")
```

`server apply`, `create`, `export` and `patch` are admin-only: each requires
`--use-kube` and cluster access, and the ones that write change the cluster
directly. To publish a server the normal way, use `server deploy`. See
[Direct Kubernetes operations](#direct-kubernetes-operations-use-kube-admin).

### credential commands

Manage credential sources and bindings for servers.

```text
# Create or update metadata from a JSON file
mcp-runtime credential binding apply [flags]
      --file string   JSON file, or - for stdin; never secret values (required)

# Delete metadata at its current revision
mcp-runtime credential binding delete <name> [flags]
      --namespace string   Managed namespace (required)
      --revision int       Exact revision returned by get
      --yes                Confirm metadata deletion

# Get redacted metadata by name
mcp-runtime credential binding get <name> [flags]
      --namespace string   Managed namespace (required)

# List metadata visible in a namespace
mcp-runtime credential binding list [flags]
      --namespace string   Managed namespace (required)

# Configure the operator's verified HTTPS broker origin
mcp-runtime credential configure [flags]
      --broker-url string   Public HTTPS platform origin trusted by gateway system roots
      --context string      Explicit Kubernetes context
      --kubeconfig string   Explicit kubeconfig path
      --yes                 Confirm the operator configuration change

# Create or update metadata from a JSON file
mcp-runtime credential source apply [flags]
      --file string   JSON file, or - for stdin; never secret values (required)

# Grant or revoke broker GET permission for one approved Secret
mcp-runtime credential source authorize-kubernetes NAME [flags]
      --context string      Explicit Kubernetes context
      --kubeconfig string   Explicit kubeconfig path
      --namespace string    Approved source namespace (required)
      --revoke              Revoke this source's exact Secret read permission
      --yes                 Confirm the provider permission change

# Delete metadata at its current revision
mcp-runtime credential source delete <name> [flags]
      --namespace string   Managed namespace (required)
      --revision int       Exact revision returned by get
      --yes                Confirm metadata deletion

# Get redacted metadata by name
mcp-runtime credential source get <name> [flags]
      --namespace string   Managed namespace (required)

# List metadata visible in a namespace
mcp-runtime credential source list [flags]
      --namespace string   Managed namespace (required)
```

### team commands

Manage teams and their members.

```text
# Create a team and its namespace
mcp-runtime team create <team-slug> [flags]
      --json          Print the created team as JSON
      --name string   Display name for the team (defaults to slug)

# Delete a team from the platform
mcp-runtime team delete <team-slug> [flags]
      --json   Print the deletion result as JSON
      --yes    Confirm deleting the team

# List teams
mcp-runtime team list [flags]
  -o, --output string   Output format: text or json (default "text")

# Add an existing user to a team or change their role
mcp-runtime team user add <team-slug> <user-id> [flags]
      --role string   Team role for the user: member or owner (default "member")

# Create a password account and add it to a team
mcp-runtime team user create <team-slug> [flags]
      --email string      Platform account email
      --password-stdin    Read the platform account password from stdin instead of prompting
      --role string       Team role for the user: member or owner (default "member")
      --username string   Alias for --email

# List the members of a team
mcp-runtime team user list <team-slug> [flags]
  -o, --output string   Output format: text or json (default "text")

# Remove a member from a team
mcp-runtime team user remove <team-slug> <user-id> [flags]
      --confirm-last-owner   Allow removing the team's only owner
      --json                 Print the removal result as JSON
```

### user commands

Deactivate platform accounts.

```text
# Permanently deactivate an account and revoke its access
mcp-runtime user deactivate <user-id> [flags]
      --json   Print the non-secret cleanup result as JSON
      --yes    Confirm permanent account deactivation
```

### bootstrap commands

Check cluster prerequisites before setup (admin).

```text
# Check cluster prerequisites before setup (admin)
mcp-runtime bootstrap [flags]
      --apply             Apply safe bootstrap fixes when possible (k3s only today; run on the k3s server node)
      --provider string   Cluster provider hint (auto|k3s|rke2|kubeadm|generic) (default "auto")
```

### cluster commands

Prepare and diagnose the Kubernetes cluster (admin).

```text
# Save the target for direct Kubernetes (--use-kube) commands
mcp-runtime cluster bind [flags]
      --context string      Context to pin in that file (required)
      --kubeconfig string   Kubeconfig file to bind (required)

# Show the saved --use-kube target
mcp-runtime cluster binding [flags]

# Apply the certificate issuer and registry certificate
mcp-runtime cluster cert apply [flags]
      --dry-run   Run preflight checks and print the resources that would be applied without modifying the cluster

# Check the registry certificate setup
mcp-runtime cluster cert status [flags]

# Wait until the registry certificate is ready
mcp-runtime cluster cert wait [flags]
      --timeout duration   Timeout for certificate readiness (default from MCP_CERT_TIMEOUT)

# Install the ingress controller and select a kube context
mcp-runtime cluster config [flags]
      --context string            Kubernetes context to use
      --force-ingress-install     Force repo-managed ingress install when only an IngressClass exists; refuses active external Traefik
      --ingress string            Ingress controller to install (traefik|none) (default "traefik")
      --ingress-manifest string   Manifest to apply when installing the ingress controller (default "config/ingress/overlays/prod")
      --kubeconfig string         Path to kubeconfig file (default: single-file $KUBECONFIG, else ~/.kube/config; auto-detects /etc/rancher/k3s/k3s.yaml on k3s hosts)
      --name string               Cluster name for cloud provider kubeconfig (default "mcp-runtime")
      --project string            Project ID (GKE, planned)
      --provider string           Cloud provider for kubeconfig (eks; aks/gke planned)
      --region string             Region for cloud provider kubeconfig (default "us-west-1")
      --resource-group string     Resource group (AKS, planned)
      --zone string               Zone (GKE, planned)

# Diagnose an installed MCP Runtime cluster
mcp-runtime cluster diagnostics [flags]
      --context string      Kubernetes context to use
      --kubeconfig string   Path to kubeconfig file (default: ~/.kube/config; auto-detects /etc/rancher/k3s/k3s.yaml on k3s hosts)

# Check whether a cluster is ready for MCP Runtime setup
mcp-runtime cluster doctor [flags]
      --context string      Kubernetes context to use
      --kubeconfig string   Path to kubeconfig file (default: ~/.kube/config; auto-detects /etc/rancher/k3s/k3s.yaml on k3s hosts)

# Check workload issuer and trust-domain health
mcp-runtime cluster identity status [flags]
      --server string   Selected MCPServer as <namespace>/<name>

# Install the MCPServer definition and runtime namespace
mcp-runtime cluster init [flags]
      --context string      Kubernetes context to use
      --kubeconfig string   Path to kubeconfig file (default: single-file $KUBECONFIG, else ~/.kube/config; auto-detects /etc/rancher/k3s/k3s.yaml on k3s hosts)

# Update the existing MCP Auth connector configuration
mcp-runtime cluster mcp-auth connector apply [flags]
      --connector string    Connector name used by the MCP Auth deployment
      --context string      Explicit Kubernetes context
      --dry-run             Show whether the connector ConfigMap would change
      --file string         Connector JSON file without credentials
      --kubeconfig string   Explicit kubeconfig path
      --yes                 Apply the change without an interactive prompt

# Add or update one resource's login, client and connector
mcp-runtime cluster mcp-auth resource apply [flags]
      --context string      Explicit Kubernetes context
      --dry-run             Validate and show whether MCP Auth would change, without writing
      --file string         Resource file, YAML or JSON (no secrets: the connector names its client secret variable)
      --kubeconfig string   Explicit kubeconfig path
      --yes                 Apply the change without an interactive prompt

# Apply the shipped operator ClusterRole and optional MCP Auth binding
mcp-runtime cluster operator-rbac apply [flags]
      --context string      Explicit Kubernetes context
      --dry-run             Show changes without writing them
      --kubeconfig string   Explicit kubeconfig path
      --yes                 Apply the changes without an interactive prompt

# Create a new cluster (local kind by default)
mcp-runtime cluster provision [flags]
      --dry-run           Print the cluster config and command that would run without creating any cluster
      --name string       Cluster name (used by supported providers) (default "mcp-runtime")
      --nodes int         Number of nodes (default 3)
      --provider string   Cloud provider (kind, gke, eks, aks) (default "kind")
      --region string     Region for cluster (default "us-west-1")

# Show a quick cluster overview
mcp-runtime cluster status [flags]

# Remove the saved --use-kube target
mcp-runtime cluster unbind [flags]
```

### gateway commands

Manage the shared credential gateway (admin).

```text
# Install the credential gateway for the servers that declare auth.credentialGateway
mcp-runtime gateway apply [flags]
      --context string             Explicit Kubernetes context
      --dry-run                    Validate inputs and show the plan without writing
      --expect-cluster-id string   Expected kube-system namespace UID
      --file string                Gateway JSON file; file references must use /etc/mcp-gateway-credential/<key>
      --gateway-image string       mcp-gateway image to run in credential mode; defaults to the installed gateway's image, then the operator's MCP_GATEWAY_PROXY_IMAGE
      --kubeconfig string          Explicit kubeconfig path
      --mcp-host string            Public MCP host for servers that set no ingressHost
      --secret-file stringArray    Mount a private KEY=FILE input (the session binding key and the resource-client key)
      --tls-secret string          Existing TLS Secret covering the auth hostname; no certificate is issued
      --wait-timeout duration      How long to wait for the gateway to become ready before wiring mcp-auth to it (0 skips the wait) (default 3m0s)
      --yes                        Apply the reviewed configuration without another prompt

# Show the credential gateway workload and the services it serves
mcp-runtime gateway status [flags]
      --context string             Explicit Kubernetes context
      --expect-cluster-id string   Expected kube-system namespace UID
      --kubeconfig string          Explicit kubeconfig path
```

### ops commands

Operate the bundled platform services (admin).

```text
# Show recent Kubernetes events for the platform namespaces
mcp-runtime ops events [flags]

# Check that Grafana accepts the configured admin credentials (read-only)
mcp-runtime ops grafana check [flags]

# Back up Grafana and reset the persisted admin password to the configured value
mcp-runtime ops grafana reset-admin-password [flags]
      --yes    Confirm the backup and reset

# View logs for a platform component
mcp-runtime ops logs <component> [flags]
      --follow         Follow log output
      --previous       Show logs from the previous container instance
      --since string   Only return logs newer than a relative duration like 5m or 1h
      --tail int       Number of recent log lines to show (-1 for all) (default 200)

# Open a platform service on your machine
mcp-runtime ops port-forward <target> [flags]
      --address string   Addresses to listen on (default "127.0.0.1")
      --port int         Local port to bind (defaults to the target service port)

# Restart one or all platform workloads
mcp-runtime ops restart [component] [flags]
      --all    Restart every platform workload

# Show platform service status
mcp-runtime ops status [flags]
```

### registry commands

Manage the container image registry (admin).

```text
# Manage the container image registry (admin)
mcp-runtime registry [flags]

# Enable repository-scoped authentication on the bundled registry
mcp-runtime registry enable-auth [flags]
      --allow-bundled-broker     Accept a platform-api image served by this registry (new broker pulls then need a running broker)
      --dry-run                  Inspect targets without changing resources or creating credentials
      --pull-namespace strings   Runtime namespaces to provision (default: all existing managed namespaces)
      --realm string             Public HTTPS platform token URL ending /api/v1/registry/token
      --test-mode                Allow a local HTTP token realm for disposable tests

# Show the registry address and how to connect
mcp-runtime registry info [flags]

# Configure an external registry
mcp-runtime registry provision [flags]
      --dry-run                 Print what would be done without saving config, logging in, or pushing images
      --operator-image string   Optional: build and push operator image to this external registry (e.g., <registry>/mcp-runtime-operator:latest)
      --password string         Registry password (optional)
      --url string              External registry URL (e.g., registry.mcpruntime.com)
      --username string         Registry username (optional)

# Check whether the registry is running
mcp-runtime registry status [flags]
      --namespace string   Registry namespace (default "registry")
```

### setup commands

Install MCP Runtime on a Kubernetes cluster (admin).

```text
# Install MCP Runtime on a Kubernetes cluster (admin)
mcp-runtime setup [flags]
      --acme-email string                    Contact email for Let's Encrypt (HTTP-01 via cert-manager). Mutually exclusive with --tls-cluster-issuer. Overrides env MCP_ACME_EMAIL
      --acme-staging                         Use Let's Encrypt staging CA (also set MCP_ACME_STAGING=1)
      --context string                       Kubernetes context to use
      --docs-path string                     Public path that redirects to the configured documentation URL (default "/docs")
      --docs-url string                      HTTPS documentation destination used by the docs route and dashboard links (default "https://mcpruntime.org/docs/")
      --env-file string                      Path to an env file to source before setup (e.g. config/deployments/mcpruntime-org.env); variables already in the environment are not overridden
      --expect-cluster-id string             Refuse to run unless the target cluster's ID (kube-system namespace UID) matches; guards against a renamed or wrong context (also MCP_SETUP_EXPECT_CLUSTER_ID)
      --external-registry-password string    External/provisioned registry password for --registry-mode external (prefer PROVISIONED_REGISTRY_PASSWORD for shells)
      --external-registry-url string         External/provisioned registry URL for --registry-mode external (overrides PROVISIONED_REGISTRY_URL and registry provision config)
      --external-registry-username string    External/provisioned registry username for --registry-mode external
      --force-ingress-install                Force repo-managed ingress install when only an IngressClass exists; refuses active external Traefik
      --grafana-path-prefix string           Public admin-only Grafana path prefix (default "/grafana")
      --ingress string                       Ingress controller to install automatically during setup (traefik|none) (default "traefik")
      --ingress-manifest string              Manifest to apply when installing the ingress controller (default "config/ingress/overlays/http")
      --kubeconfig string                    Path to kubeconfig file (default: ~/.kube/config; auto-detects /etc/rancher/k3s/k3s.yaml on k3s hosts)
      --mcp-auth-connector string            Provider connector name to activate (requires --mcp-auth-connectors-file)
      --mcp-auth-connectors-file string      Provider connector JSON file for the bundled mcp-auth authorization server
      --mcp-auth-issuer-url string           Public HTTPS issuer URL for the bundled mcp-auth authorization server (defaults to https://auth.<MCP_PLATFORM_DOMAIN>/mcp-auth)
      --mcp-auth-resource-url strings        Optional initial resource URI for the bundled mcp-auth server; the operator reconciles this list from OAuth MCPServer audiences
      --mcp-auth-server-image string         Container image for the optional bundled mcp-auth authorization server (default: the release pin in config/release/mcp-auth/Dockerfile)
      --mcp-auth-signing-key-secret string   Secret holding the mcp-auth RSA signing key as private-key.pem (required outside --test-mode)
      --mcp-auth-tls-secret string           Override the managed TLS Secret for the bundled mcp-auth ingress (default: mcp-auth-server-tls)
      --mtls-cluster-issuer string           Enable adapter client-certificate authentication on gateway server routes using this workload ClusterIssuer (requires --with-tls). Production requires a ready enterprise issuer with a signing root separate from registry TLS, and MCP_TRUST_DOMAIN. Test mode defaults to the bundled mcp-runtime-ca. Overrides env MCP_SETUP_MTLS_CLUSTER_ISSUER
      --operator-leader-elect                Override operator leader election when set
      --operator-metrics-addr string         Operator metrics bind address (default: :8080 from manager.yaml)
      --operator-probe-addr string           Operator health probe bind address (default: :8081 from manager.yaml)
      --parallel-builds                      Build and publish setup images in parallel; keeps cluster, registry, TLS, and rollout sequencing unchanged
      --platform-mode string                 Platform access model (org|public). org supports organization and team publishing; public is the hosted, internet-facing profile with the same catalogs and scopes and stricter login configuration. (default "org")
      --platform-path-prefix string          Public dashboard path prefix (e.g. /platform); session and asset routes use this prefix (default "/")
      --pod-egress-cidrs string              Comma-separated destination CIDRs that team MCP servers may reach on TCP 443. Empty installs nothing. 0.0.0.0/0 is rejected. Private ranges also require --pod-egress-except-cidrs. Overrides env MCP_POD_EGRESS_CIDRS
      --pod-egress-except-cidrs string       Cluster pod and service CIDRs to keep out of --pod-egress-cidrs. Required when a destination is private. Overrides env MCP_POD_EGRESS_EXCEPT_CIDRS
      --provided-tls-secrets                 Use operator-created Kubernetes TLS Secrets instead of issuing certificates. Requires --with-tls; do not combine with --acme-email or --tls-cluster-issuer
      --registry-mode string                 Registry setup mode (auto|bundled-http|bundled-https|external). auto uses a provisioned registry config when present, otherwise the bundled registry (default "auto")
      --registry-path string                 Public registry browser entry path; Docker and Kubernetes clients still use /v2/ (default "/registry")
      --registry-storage string              Registry storage size (default: 20Gi) (default "20Gi")
      --registry-type string                 Registry type (docker; harbor coming soon) (default "docker")
      --skip-cert-manager-install            Do not install cert-manager; require CRDs to already exist
      --storage-mode string                  Storage mode for local/dev clusters (dynamic|hostpath). Use hostpath for single-node k3s/minikube/kind without a provisioner. (default "dynamic")
      --strict-prod                          Require production-style registry and TLS validation for non-test setup
      --test-mode                            Test mode for local Kind/dev installs; builds and pushes latest-tag runtime images, provisions a local workload mTLS issuer, and relaxes production guardrails
      --test-multi-replica                   Use normal platform replica counts with --test-mode for features that need multiple replicas (default test mode uses one replica)
      --tls-cluster-issuer string            Use an existing cert-manager ClusterIssuer (e.g. internal CA; setup does not create it). Mutually exclusive with --acme-email. Overrides env MCP_SETUP_TLS_CLUSTER_ISSUER
      --with-mcp-auth-server                 Deploy the optional bundled mcp-auth authorization server; production requires a platform domain, connector, and TLS-enabled ingress
      --with-tls                             Enable TLS overlays (ingress/registry). Use --acme-email for public Let's Encrypt, --tls-cluster-issuer for an org ClusterIssuer, or the bundled mcp-runtime-ca private CA (no ACME) when neither is set
      --without-platform-stack               Skip deploying the bundled platform stack
```

### update commands

Update installed platform services to a release.

```text
# Update installed platform services to a release
mcp-runtime update [flags]
      --allow-downgrade            Allow a target version lower than the installed version
      --build                      Build and push Built-component images from --source before rolling Deployments; release commit images are always rebuilt
      --build-parallelism int      Max concurrent image builds with --build (default 1; raise carefully) (default 1)
      --context string             Kubernetes context to use (default: current context)
      --crds string                CRD multi-document YAML path or https URL when the manifest omits embedded crds (optional; --to also tries platform-crds.yaml)
      --dry-run                    Print the update plan and exit without changing the cluster
      --expect-cluster-id string   Refuse to run unless the target cluster's ID (kube-system namespace UID, shown in the plan) matches; guards against a renamed or wrong context
      --image-platform string      Docker --platform for --build (default: MCP_IMAGE_PLATFORM or linux/amd64)
      --include-auth               Include the mcp-auth authorization server
      --include-cert-manager       Include cert-manager images (patch releases only; CRDs are not upgraded)
      --kubeconfig string          Path to kubeconfig file (default: KUBECONFIG or ~/.kube/config)
      --only strings               Comma-separated components to consider (default: all non-opt-in components)
      --output string              Output format: text or json (default "text")
      --platform-mode string       Set platform mode (org or public), prepare catalog namespaces, and restart mode-dependent services (incompatible with --only)
      --release-manifest string    Release component manifest path or https URL; its version must match --to when both are set
      --rollback-on-failure        Restore previous images of workloads changed in this run if a rollout fails (default true)
      --source string              Repository root used with --build (must contain go.mod, services/, k8s/) (default ".")
      --timeout duration           Rollout wait timeout per workload (default 5m0s)
      --to string                  Target release version (for example v0.5.0); fetches that release's platform-manifest.json unless --release-manifest is set
      --yes                        Apply without the interactive confirmation prompt
```

### completion commands

Generate the autocompletion script for the specified shell.

```text
mcp-runtime completion bash
mcp-runtime completion fish
mcp-runtime completion powershell
mcp-runtime completion zsh
```

## Further reading

| Topic | Link |
|---|---|
| Build, push, deploy flow | [Publish an MCP Server](publish-mcp-server.md) |
| MCPServer, MCPAccessGrant, MCPAgentSession fields | [API reference](api-reference.md) |
| Certificate-authenticated HTTP adapter | [Agent adapter](connect-clients.md) |
| Multi-team namespaces and RBAC | [Multi-team isolation](teams-and-access.md) |
| Platform service logs, events, restart | [Platform services](platform-services.md) |
| Distro-specific cluster prerequisites | [Cluster Requirements](cluster-readiness.md) |
| Kind, EKS, k3s deployment | [Deployment targets](deployment-targets.md) |

Production-shaped `setup` runs (`--with-tls`, a public platform host, the
bundled registry, not `--test-mode`) enable native backend registry
authentication automatically. On an existing install, activate it with
`mcp-runtime registry enable-auth --realm https://api.example.com/api/v1/registry/token`.
See [registry authentication](internals/registry-auth.md) for prerequisites,
read-only node credential rotation, and recovery after a partial activation.

## Optional MCP Auth credential gateway

**Audience:** platform administrators. **Prerequisites:** an installed MCP Auth
(`setup --with-mcp-auth-server`), an existing TLS Secret covering the auth host,
and an explicit kubeconfig, context and cluster ID (`kube-system` namespace UID).

This section covers `gateway apply` and `gateway status`, for servers whose
callers sign in by entering header values. For a server that signs people in
with OAuth and calls a provider as them, use
`mcp-runtime cluster mcp-auth resource apply` instead; see
[Give one resource its own provider login and token](mcp-oauth.md#give-one-resource-its-own-provider-login-and-token).
The two coexist in the same MCP Auth wiring, and re-applying either keeps the
other's entries.

`gateway apply`, `cluster mcp-auth resource apply` and `cluster mcp-auth connector apply`
refuse, before writing anything (also under `--dry-run`), a change that would leave a
login method naming a connector the connectors ConfigMap does not define, because MCP
Auth exits at startup in that state. The error names the method and the connector.

`mcp-runtime gateway apply` installs the credential gateway as its
own workload next to MCP Auth, and wires MCP Auth to it. The workload is one shared
Deployment of Runtime's existing `mcp-gateway` image run in credential mode
(`MCP_GATEWAY_MODE=credential`); there is no separate image to build or pull.
`--gateway-image` defaults to the installed gateway's image, then to the
operator's `MCP_GATEWAY_PROXY_IMAGE`. `--file` (a base gateway JSON: listener,
issuer and session key; the services are derived from the pushed servers),
`--tls-secret`, `--kubeconfig`, `--context` and `--expect-cluster-id` are
required. `--mcp-host` is the only upstream host, and repeated
`--secret-file KEY=FILE` inputs supply the session binding key and each service's
resource-client key. Review `--dry-run`, then repeat with `--yes`. All config
file references use `/etc/mcp-gateway-credential/<key>`. `gateway status`
requires `--kubeconfig`, `--context` and `--expect-cluster-id`.

```bash
mcp-runtime gateway apply --file gateway.json --secret-file client.pem=client.pem \
  --tls-secret <secret> --kubeconfig <path> --context <context> \
  --expect-cluster-id <id> --dry-run
mcp-runtime gateway status --kubeconfig <path> --context <context> --expect-cluster-id <id>
```

It does this, in order, and stops at the first failure:

1. Checks the installed MCP Auth: one container, the same issuer, a single
   connector (`MCP_AUTH_CONNECTOR`), and no foreign external-credentials file. It
   refuses an MCP Auth installed in login methods mode, where the gateway's
   resource logins belong in its login methods file.
2. Creates or updates the gateway's Secret (config and keys), Deployment (non-root,
   read-only root filesystem, no capabilities, probes), Service, NetworkPolicy and
   an Ingress that routes each service path, its `/login/*` sign-in sub-paths and
   its protected-resource metadata on the auth host. It reuses the existing TLS
   Secret and issues no certificate. Objects Runtime does not own are never
   overwritten.
3. Waits for the gateway to be ready (`--wait-timeout`). If it never is, MCP Auth is
   left untouched.
4. Wires MCP Auth: merges one plain OAuth connector per service into the connectors
   ConfigMap (entries named `gateway-login-<id>`; every other connector is kept as
   written), publishes a wiring ConfigMap (the resource logins and the gateway's
   assertion-client public keys), and patches the MCP Auth Deployment (mount,
   environment, allowed resources). MCP Auth restarts only if that wiring changed.

The gateway's sign-in endpoints are what MCP Auth redirects the browser to for a
gateway resource, so the person's header values go from the browser to the gateway
and never reach MCP Auth. Secret contents are omitted from command output. The OAuth
image, identity connector, signing key and PVC are untouched, and every other
resource keeps its login. The operator retains the administrator-owned gateway
audience/scope registration across MCPServer events. Header values are never stored
by Runtime: the gateway keeps them in memory (see below for restart behavior). Use
[the example](https://github.com/tavric-labs/mcp-runtime/blob/main/examples/credential-form-demo/README.md) for a deployable upstream.
The raw header upstream and gateway OAuth URL remain different endpoints; Runtime does
not rewrite catalog URLs.

The credential gateway preserves `Mcp-Protocol-Version`, `Mcp-Method`, `Mcp-Name`
and `Mcp-Param-*` request headers and the MCP body for the upstream server.
Protocol metadata stays separate from stored credential injection; it does not
establish caller identity or replace upstream validation of the request body.
Stateful session IDs remain bound to the signed-in caller and service. Caller
cookies, identity headers and hop-by-hop headers are not forwarded.

### Servers that need only a URL in the client

A header-mode server can declare that the gateway collects its headers at
sign-in. In `.mcp/servers.yaml`:

```yaml
servers:
  - name: gitlab
    route: /gitlab/mcp
    auth:
      mode: header
      headers: [X-GitLab-Username, X-GitLab-PAT-Token]
      credentialGateway:
        validationPath: /auth/check   # GET with the headers; 2xx only if accepted
        secretHeaders: [X-GitLab-PAT-Token]   # optional; default masks token/password/key names
```

The MCP client configuration is then `{"url": "https://<auth host>/gitlab/mcp"}`
with no headers. `mcp-runtime gateway apply` reads the base
gateway JSON (`--file`: listener, issuer and session key; no `services`
needed) and adds one form-source service for every pushed server with this
block: resource `https://<auth host><route>`, upstream and validation URLs on
`--mcp-host` only. A server `ingressHost` must be empty or that same host; a
different host is rejected, so a publisher cannot choose where the form sends
values. The sign-in page names the server, its namespace and that host, and
says this is not a platform account. One sign-in input is created
per declared header. It needs no vault provider or mappings file, takes
`--secret-file client.pem=<file>` for the gateway's resource-client key, and
otherwise behaves like `apply` (`--dry-run`, then `--yes`).

Header values a person submits are validated at the upstream before any OAuth
code is issued, then held in the gateway's memory only, and only after that
sign-in wins its pending request. The resulting session subject is an opaque
`form-<id>:` value, not a platform user: deactivating an account does not end
it, and header-mode grants do not apply. Restarting the gateway
clears the values, so people sign in again; restarting mcp-auth does not. Servers with the same name in two
namespaces conflict. The block is accepted only with `auth.mode: header`, and
every declared header becomes a required input, labeled with its own name.
Any valid HTTP header name works, including `Authorization` and names such as
`X_Api_Key`; inputs are numbered internally, not named after the header. The
person supplies the complete header value (for example `Bearer abc`). Only
reserved transport and identity headers, and the few the gateway owns (`Via`,
`Accept-Encoding`, `Last-Event-Id`, `Sec-*`), are refused when the server is pushed.
