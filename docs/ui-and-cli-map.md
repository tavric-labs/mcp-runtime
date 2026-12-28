# Console and CLI map

Find the console screen and the `mcp-runtime` command for a task. Words in
**bold** are on-screen labels. **>** means "then select". Read the first
section of this page for the conventions, then jump to the table for your task;
each row links to the guide with the full steps. Run
`mcp-runtime <command> --help` for flags.

- **Console only** or **CLI only** means the other side has no equivalent.
- *Admin* is a platform administrator. *Owner* is a team owner.
- The sidebar groups pages under **Runtime**, **Workspace** and
  **Administration** (admins only).
- `<ns>` is a namespace. A team's namespace is `mcp-team-<team-slug>`.
- Commands that contact the platform need a sign-in first.

## Sign in and get around

| I want to... | Console | CLI | Guide |
|---|---|---|---|
| Sign in | **Sign in > Email and password** | `mcp-runtime auth login --api-url <platform-url>` | [Log in](hosted-quickstart.md#2-log-in) |
| Switch between saved sign-ins | CLI only | `mcp-runtime auth use <profile>` | [Profiles](cli-reference.md#profiles) |
| Check my sign-in | Account menu (**Signed in as**) | `mcp-runtime status`, `mcp-runtime auth status` | [CLI reference](cli-reference.md#status) |
| See my teams, servers and access | **My workspace** | `mcp-runtime team list`, `server list`, `access grant list` | [Console navigation](platform-services.md#console-navigation) |
| Create or revoke an API key | **API keys > Create key**, **Revoke** | Console only | [Console navigation](platform-services.md#console-navigation) |

## Publish and inspect servers

| I want to... | Console | CLI | Guide |
|---|---|---|---|
| Publish a server | CLI only | `mcp-runtime server init <server> --tool <tool>`<br>`mcp-runtime server validate`<br>`mcp-runtime server build image <server>`<br>`mcp-runtime server push --image <image>:<tag>`<br>`mcp-runtime server deploy <server> --scope tenant --team <team-slug>` | [Publish a server](publish-mcp-server.md#recommended-workflow-initialize-or-edit-mcp-metadata) |
| List servers | **Servers** | `mcp-runtime server list` | [Verify from the CLI](publish-mcp-server.md#verify-from-the-cli) |
| Check readiness and details | **Servers > View details** | `mcp-runtime server status <server> --namespace <ns>`<br>`mcp-runtime server get <server> --namespace <ns>` | [Verify from the CLI](publish-mcp-server.md#verify-from-the-cli) |
| Find tools | **Servers**, **Tools** table | `mcp-runtime catalog tools`<br>`mcp-runtime catalog tool <name>` | [Catalog](cli-reference.md#catalog) |
| Read server logs | **Servers > View details**, **Recent server logs** | `mcp-runtime server logs <server> --namespace <ns>` | [Status, logs and metrics](cli-reference.md#server-status-logs-and-metrics-user) |
| See server metrics | **Servers > View details**, **Metrics and logs** | `mcp-runtime server metrics <server> --namespace <ns>` | [Status, logs and metrics](cli-reference.md#server-status-logs-and-metrics-user) |
| See the policy the gateway enforces | CLI only | `mcp-runtime server policy inspect <server> --namespace <ns>` | [Publish a server](publish-mcp-server.md#what-happens-after-deploy) |
| Retire a server | **Servers > Retire** (you need permission to manage the server) | `mcp-runtime server delete <server> --namespace <ns>` | [Retire a server](publish-mcp-server.md#retire-a-server) |
| Approve external egress (admin, cluster access) | CLI only | `mcp-runtime server egress approve <server> --namespace <ns> --use-kube` | [External egress](publish-mcp-server.md#external-egress-for-mcp-servers) |
| Give a tool an upstream credential | CLI only | `mcp-runtime credential source apply --file <file>`<br>`mcp-runtime credential binding apply --file <file>` | [Credential broker](credential-broker.md) |

## Agents and client connections

| I want to... | Console | CLI | Guide |
|---|---|---|---|
| List agents and copy an agent ID | **Agents** | `mcp-runtime agent list <team-slug>` | [Find your agent ID](connect-clients.md#find-your-agent-id) |
| Create an agent (owner, admin) | **Agents > Create agent identity > Create agent** | `mcp-runtime agent create <team-slug> --name <name>` | [Create an agent](teams-and-access.md#create-an-agent-identity-in-the-console) |
| Rename, deactivate or reactivate an agent (owner, admin) | **Agents**: **Rename**, **Deactivate**, **Reactivate** | `mcp-runtime agent rename <agent-id> --name <name>`<br>`mcp-runtime agent deactivate <agent-id> --yes`<br>`mcp-runtime agent reactivate <agent-id>` | [Agent commands](cli-reference.md#agent) |
| Get connection steps for an agent | **Agents >** agent **> Connect agent** (**Connect** tab) | `mcp-runtime adapter proxy --runtime-url <url> --server <server> --namespace <ns> --agent <agent-id> --auto-refresh` | [Connect in three steps](connect-clients.md#connect-in-three-steps) |
| Get client config for a server | **Servers > Copy connect config**, or **View details** (**Claude Desktop**, **Cursor**, **VS Code**, **Raw JSON**) | `mcp-runtime server connect-config <server> --namespace <ns> --client claude` (also `cursor`, `vscode`, `json`) | [Client connections](connect-clients.md) |
| Save a session certificate | CLI only | `mcp-runtime adapter enroll --server <server> --namespace <ns> --agent <agent-id>` | [Save a certificate](connect-clients.md#save-a-certificate) |
| Keep the adapter running on macOS | CLI only | `mcp-runtime adapter service install`<br>`mcp-runtime adapter service profile add --server <server> --namespace <ns> --agent <agent-id>` | [macOS adapter](connect-clients.md#macos-background-adapter-and-companion) |
| Review an agent's calls and certificates | **Agents >** agent **>** **Activity** or **Certificates** tab | Console only | [Agent ownership and activity](teams-and-access.md#inspect-an-agents-ownership-and-activity) |

## Grants and sessions

Everyone signed in can open **Access control**. Changes need an owner of the
namespace's team, or an admin.

| I want to... | Console | CLI | Guide |
|---|---|---|---|
| List grants and sessions | **Access control** (**Access grants**, **Agent sessions**) | `mcp-runtime access grant list`<br>`mcp-runtime access session list` | [Manage grants and sessions](teams-and-access.md#manage-grants-and-sessions-in-the-console) |
| Create a grant | **Access control > Create grant**, or **Agents >** agent **> Access & sessions** | `mcp-runtime access grant init <grant> --namespace <ns> --server <server> --agent-id <agent-id> --tool <tool>`<br>`mcp-runtime access grant apply --file grant.yaml` | [Grant access and connect](publish-mcp-server.md#grant-access-and-connect) |
| Turn a grant off or on | **Disable**, **Enable** | `mcp-runtime access grant disable <grant> --namespace <ns>`<br>`mcp-runtime access grant enable <grant> --namespace <ns>` | [Manage grants and sessions](teams-and-access.md#manage-grants-and-sessions-in-the-console) |
| Change a grant between monitor and enforce | **Switch to monitor mode**, **Switch to enforce mode** | `mcp-runtime access grant init ... --mode monitor`, then `grant apply` | [Grants](cli-reference.md#grants) |
| Revoke every session under a grant | **Revoke sessions** | Console only (the CLI revokes one session at a time) | [Manage grants and sessions](teams-and-access.md#manage-grants-and-sessions-in-the-console) |
| Delete a grant or session | CLI only | `mcp-runtime access grant delete <grant> --namespace <ns>`<br>`mcp-runtime access session delete <session> --namespace <ns>` | [Grants](cli-reference.md#grants) |
| Create a session by hand | **Access control > Create session** | `mcp-runtime access session init <session> ...`<br>`mcp-runtime access session apply --file session.yaml` (admin) | [Sessions](cli-reference.md#sessions) |
| Revoke or restore a session | **Revoke**, **Restore** | `mcp-runtime access session revoke <session> --namespace <ns>`<br>`mcp-runtime access session unrevoke <session> --namespace <ns>` | [Sessions](cli-reference.md#sessions) |
| Predict allow or deny without making a call | CLI only | `mcp-runtime access explain --server <server> --namespace <ns> --agent <agent-id> --session <session> --tool <tool>` | [Explain a denied call](request-debugging.md#quickest-path-explain-a-denied-call) |

## Activity and troubleshooting

| I want to... | Console | CLI | Guide |
|---|---|---|---|
| See allowed and denied calls for my teams (non-admins) | **Activity** | Console only | [Console navigation](platform-services.md#console-navigation) |
| See requests, totals and decisions (admin) | **Administration > Requests** (**Recent requests**, **Summary**, **Gateway decisions**) | Console only | [Follow a request](request-debugging.md) |
| Find a request by trace ID (admin) | **Requests**, **Trace ID > Apply** | Console only. `--debug` prints the ID for a command | [Find by trace ID](request-debugging.md#finding-a-request-by-trace-id-in-the-console) |
| See decisions under one grant or session | **Access control >** name **> Gateway decisions** (needs permission to view decisions) | Console only | [Inspect authorization](connect-clients.md#inspect-authorization-in-the-console) |

## Teams and users

| I want to... | Console | CLI | Guide |
|---|---|---|---|
| Create a team (admin) | **Administration > Teams > New team > Create team** | `mcp-runtime team create <team-slug> --name <name>` | [Team namespaces](teams-and-access.md#provisioning-a-team-namespace) |
| Delete a team (admin) | **Administration > Teams**, select the team, **Delete team** | `mcp-runtime team delete <team-slug> --yes` | [Deleting a team](teams-and-access.md#deleting-a-team) |
| List members (owner, admin) | **Teams > View team**; owners start at **My workspace > Manage members** | `mcp-runtime team user list <team-slug>` | [Team commands](cli-reference.md#team) |
| Create an account in a team (owner, admin) | **Create account in this team** | `mcp-runtime team user create <team-slug> --email <email> --password-stdin` | [Team commands](cli-reference.md#team) |
| Add an existing user (owner, admin) | **Add existing user** | `mcp-runtime team user add <team-slug> <user-id> --role member` | [Team commands](cli-reference.md#team) |
| Change a role or remove a member (owner, admin) | **Make owner**, **Set member**, **Remove** | `mcp-runtime team user add <team-slug> <user-id> --role owner`<br>`mcp-runtime team user remove <team-slug> <user-id>` | [Team commands](cli-reference.md#team) |
| Deactivate an account (admin) | CLI only | `mcp-runtime user deactivate <user-id> --yes` | [Team commands](cli-reference.md#team) |

## Platform administration

The console pages need an admin. The `ops`, `cluster` and `update` commands also
need direct cluster access.

| I want to... | Console | CLI | Guide |
|---|---|---|---|
| See platform counts and deployment issues | **Administration > Platform overview** | Console only | [Console navigation](platform-services.md#console-navigation) |
| Check platform health | **Platform overview**, **Platform health** | `mcp-runtime ops status`<br>`mcp-runtime cluster diagnostics` | [Troubleshooting](troubleshooting.md#platform-and-cluster-health) |
| Restart platform components | **Platform health > Restart**, or **Platform maintenance > Restart all** | `mcp-runtime ops restart <component>`<br>`mcp-runtime ops restart --all` | [Operating the stack](platform-services.md#operating-the-stack) |
| Read platform component logs or events | CLI only | `mcp-runtime ops logs <component>`<br>`mcp-runtime ops events` | [Operating the stack](platform-services.md#operating-the-stack) |
| Open Grafana | **Platform health > Grafana**, or **Requests > Explore in Grafana** | `mcp-runtime ops grafana check` (only checks the admin login) | [Grafana access](platform-services.md#grafana-access) |
| Review users, audit log and image activity | **Administration > Operations** (**Users**, **Audit trail**, **Image activity**) | Console only | [Console navigation](platform-services.md#console-navigation) |
| Install or update the platform | CLI only | `mcp-runtime setup`<br>`mcp-runtime update --to <release>` | [Platform installation](self-hosting.md) |
