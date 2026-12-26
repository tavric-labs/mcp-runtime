# Explore the public reference platform

<span id="hosted-quickstart"></span>

[platform.mcpruntime.org](https://platform.mcpruntime.org) is MCP Runtime's
public reference deployment. With a user account and team access, you can
publish and deploy a sample MCP server, create grants, connect a client, and
explore the user and team views. You do not need your own Kubernetes cluster.
**Audience:** a user or team member who wants to try the workflows.

**Reading order:** follow steps 1 to 5 in order.

**Prerequisites**

- A user account on the platform and membership of a team
- Your team slug (step 2 shows where to find it)
- An agent ID in your team; ask a team owner to create one if you have none
- Permission to apply grants (team owner or platform administrator)
- Git
- Go `1.27+` (step 3 builds the example server)
- Docker, with its daemon running

This platform is for getting a feel for the user and team workflows. To try
platform setup and administration, install MCP Runtime in your own cloud or
on-premises environment; see [Platform Installation](self-hosting.md).

One limit: the public platform cannot verify which agent makes the example
tool calls, so it denies them. On the public platform, a **Denied** call with
reason `missing_identity` (`401`) is the expected end state; see
[401 missing_identity](troubleshooting.md#401-missing_identity). You can still
try the deployment, grant, connection, and console workflows below.

## 1. Install the CLI

=== "macOS"

    ```bash
    curl -fsSL https://raw.githubusercontent.com/mcp-runtime/mcp-runtime/main/install.sh | sh
    ```

    The installer detects your OS and CPU and installs the binary to
    `~/.local/bin`. Set `MCP_RUNTIME_OS` (`darwin` or `linux`) only to override
    detection in an unusual environment.

    On macOS 13+, add `--with-desktop` to install the universal Adapter app in
    `~/Applications` too:

    ```sh
    curl -fsSL https://raw.githubusercontent.com/mcp-runtime/mcp-runtime/main/install.sh | sh -s -- --with-desktop
    ```

    This is an unsigned desktop preview; if macOS blocks it, follow the
    [unsigned-app note](connect-clients.md#allow-the-unsigned-app). Open the app,
    choose **Install and start**, then run `~/.local/bin/mcp-runtime auth login --api-url <platform-url>` (by default the CLI goes to `~/.local/bin`; set `MCP_RUNTIME_INSTALL_DIR` to change it) and choose
    **Add your first profile**. Downloads are checksum-verified
    and existing app bundles are preserved. See the
    [macOS adapter guide](connect-clients.md#macos-background-adapter-and-companion).

=== "Linux"

    ```bash
    curl -fsSL https://raw.githubusercontent.com/mcp-runtime/mcp-runtime/main/install.sh | sh
    ```

    The installer detects your OS and CPU and installs the binary to
    `~/.local/bin`. Set `MCP_RUNTIME_OS` only to override detection in an
    unusual environment.

=== "Windows (amd64)"

    ```powershell
    irm https://raw.githubusercontent.com/mcp-runtime/mcp-runtime/main/install.ps1 | iex
    ```

    The installer uses a user-local directory and adds it to your user `PATH`.
    Open a new terminal after installation.

Pin a specific release by setting `MCP_RUNTIME_VERSION` to its tag before
running the installer.

The macOS/Linux installer logs detection, download, and installation steps,
shows download progress, and retries failed transfers. Color is automatic in a
terminal; set `NO_COLOR=1` to disable it.

Browse all binaries on the
[latest GitHub release](https://github.com/mcp-runtime/mcp-runtime/releases/latest).
If macOS or Linux cannot find `mcp-runtime`, add `~/.local/bin` to your shell's
`PATH`, for example with `export PATH="$HOME/.local/bin:$PATH"`.

Verify:

```bash
mcp-runtime --version
```

To upgrade the CLI, run the installer again and verify `mcp-runtime --version`.
The CLI binary and the public reference platform are
separate release tracks: the CLI changes only when a new release is published;
the UI at `platform.mcpruntime.org` is updated by its operator and
does not need a local install.

## 2. Log in

Use an account on the [public reference platform](https://platform.mcpruntime.org).
You need team access to deploy the sample server. Ask for a user account and
team membership if you do not have them; this walkthrough does not require a
platform administrator account.

```bash
mcp-runtime auth login \
  --api-url https://platform.mcpruntime.org \
  --email you@example.com \
  --profile me

mcp-runtime auth status    # confirm the profile is active
```

You are prompted for your password (hidden input).

Your team slug is your team's short ID. Open **My workspace**: the namespace
under your team name is `mcp-team-<team-slug>`. From the CLI, run
`mcp-runtime team list` to see team slugs.

## 3. Deploy an example server

This example needs Git, Go `1.27+`, and Docker with its daemon running.
These are example build prerequisites; installing the release CLI does not
require Go.

Clone the repo to get the example server source:

```bash
git clone https://github.com/mcp-runtime/mcp-runtime
cd mcp-runtime/examples/oauth-example-go-2025-11-25
```

Describe the server and its tools. This writes to `.mcp/servers.yaml` and does
not need the server to be running:

```bash
mcp-runtime server init workspace-demo \
  --tool aaa-ping --tool add --tool create_task --tool draft_release_note \
  --tool echo --tool lower --tool slugify --tool upper --tool whoami
```

`--tool` declares each tool as read, low trust; edit `.mcp/servers.yaml` to
change that. The folder's `.mcp/servers.yaml` already describes this example as
`oauth-example-go-2025-11-25-gateway`; that entry is untouched. This command
adds `workspace-demo` as a second, simple entry, built from the Dockerfile in
the current folder.

Validate the metadata, build the image, push it, and deploy:

```bash
mcp-runtime server validate --metadata-dir .mcp

mcp-runtime server build image workspace-demo --tag v1
# Use the image ref this command prints; it is also saved in .mcp/servers.yaml.

mcp-runtime server push --image <image-ref-from-build> --scope tenant

mcp-runtime server deploy workspace-demo \
  --scope tenant --team <team-slug> --metadata-dir .mcp
```

`server push` publishes the local image through the authenticated platform API.

Confirm it is running:

```bash
mcp-runtime server list
mcp-runtime server status workspace-demo --namespace mcp-team-<team-slug>
```

## 4. Grant access and connect

First choose an active agent ID from your team's directory. Replace
`<team-slug>` with your team slug:

```bash
mcp-runtime agent list <team-slug> --status active
# If your team has no suitable agent, ask a team owner to create one.
AGENT_ID=<agent-id>   # an Agent ID from the list
```

Agent display names such as `Cursor` are not IDs. Use the Agent ID returned
by `mcp-runtime agent create` or shown by `mcp-runtime agent list`. Members see
only agents covered by an applicable grant or their own active session; ask a
team owner for an ID if the list is empty.

Create a grant that allows that agent to call `echo` and `add`. Only a team
owner or a platform administrator may run `access grant apply`; if you are a
member, ask one of them to apply the grant file.

```bash
mcp-runtime access grant init workspace-cursor \
  --server workspace-demo \
  --namespace mcp-team-<team-slug> \
  --agent-id "$AGENT_ID" \
  --tool echo \
  --tool add \
  --output grant.yaml

mcp-runtime server validate --metadata-dir .mcp --grant-file grant.yaml
mcp-runtime access grant apply --file grant.yaml
mcp-runtime access grant list --namespace mcp-team-<team-slug>
```

With the grant applied, start the adapter proxy to connect an MCP client to
your server. The grant must exist before the platform can issue the agent's
session:

```bash
mcp-runtime adapter proxy \
  --runtime-url https://mcp.mcpruntime.org/workspace-demo/mcp \
  --server workspace-demo \
  --namespace mcp-team-<team-slug> \
  --agent "$AGENT_ID" \
  --auto-refresh \
  --listen 127.0.0.1:8099
```

Leave this terminal running. It prints
`mcp-runtime adapter proxy listening on ...` when it is ready.

Point your MCP client at `http://127.0.0.1:8099`. For Cursor, add this to
`~/.cursor/mcp.json`:

```json
{
  "mcpServers": {
    "workspace-demo": {
      "url": "http://127.0.0.1:8099"
    }
  }
}
```

The client can connect on the public platform. If it calls `echo` or `add`,
the platform denies the call because it cannot verify which agent made it. The
error is `401 missing_identity`. See [Client Connections](connect-clients.md)
for the identity setup needed to allow these calls on your own installation.

<span id="5-see-it-in-the-analytics"></span>

## 5. See it in the console

Open [platform.mcpruntime.org](https://platform.mcpruntime.org). Team users open
**Activity** to see recorded tool calls and decisions. Platform administrators
open **Administration → Requests** (Activity is not shown to administrators).
The calls denied because the platform could not verify the agent appear as
**Denied**.

Open **Servers**, find `workspace-demo`, and select **View details** to review
the endpoint and connect config. The console shows the same deployment and policy
state as the CLI. The `Gateway` badge marks servers that run the Runtime
gateway; readiness and OAuth/header authentication have their own badges.

Platform administrators can use **Administration → Requests** to go further:

- **Recent requests** lists tool calls and platform actions, each with its trace.
- **Summary** shows totals, denials, HTTP errors and speed. Filter by time range,
  who the server is published to (organization or teams), team, server, policy
  decision, MCP method, tool, policy version and HTTP outcome. Its **Server
  requests** table shows the busiest groups, with p95 latency and a link to the
  latest trace; totals and the chart cover all matching requests.
- **Gateway decisions** shows which grant and session allowed or denied each call.

These figures come from recorded gateway requests; servers without a gateway are
not counted.

The console sidebar groups pages under **Runtime**, **Workspace**, and, for
platform administrators, **Administration**. Use **Filter navigation** to find a
page and the account control to view your account or sign out. On compact
screens, open the navigation menu in the header. The theme button switches
between dark and light mode.

## What's next

- [Console and CLI](reference-overview.md#console-and-cli): find the command that matches each console page
- [Concepts](core-concepts.md): understand grants, sessions, trust levels, and side effects
- [Publish an MCP Server](publish-mcp-server.md): full build, push, deploy guide
- [Platform Installation](self-hosting.md): install MCP Runtime in your own cloud or on-premises environment
- [CLI reference](cli-reference.md): every command with flags and examples
