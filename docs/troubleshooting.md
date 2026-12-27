# Troubleshooting

Common errors in sign-in, deployment, gateway policy, registry, analytics and
connectivity, with fixes. A "server" here is a Model Context Protocol (MCP)
server, and `<team-slug>` is your team's short ID. A team's namespace is
`mcp-team-<team-slug>`.

**Audience:** developers and team owners (sign-in, deployment and access
sections) and platform administrators (registry, analytics and cluster
sections). **Prerequisites:** the `mcp-runtime` CLI and, for most commands, a
saved sign-in (`mcp-runtime auth login`). Start with
[Find your symptom](#find-your-symptom).

Use the saved platform login for server and access management. The `kubectl`
commands, `--use-kube` flags and `ops` and `cluster` commands below are
administrator diagnostics that act on the current kube context; select it
explicitly first. For production, pass `KUBECONFIG=<production-file>` per command;
keep production out of the default context. Reuse the installation’s saved
configuration for any setup repair.

## Find your symptom

| What you see | Likely cause | Go to |
|---|---|---|
| `not logged in`, `platform API credentials are required` or `Status: LOGIN REQUIRED` | The CLI has no saved sign-in, or the platform rejected it | [Not logged in](#not-logged-in) |
| 401 `missing_identity` | The call carried no verified identity | [401 missing_identity](#401-missing_identity) |
| 401 `session_not_found` or `session_expired` | The agent session is missing or has expired | [Session expired](#session-expired-or-session_not_found) |
| 403 `no_matching_grant` | No grant covers this caller on this server | [no_matching_grant](#no_matching_grant) |
| 403 `tool_not_granted` or `tool_denied` | No rule allows the tool, or a rule denies it | [tool_not_granted](#tool_not_granted) |
| 403 `trust_too_low` | The tool needs more trust than the call has | [trust_too_low](#trust_too_low) |
| 403 `side_effect_not_allowed` | The grant does not allow this side effect | [side_effect_not_allowed](#side_effect_not_allowed) |
| 403 `tool_side_effect_unknown` | The server does not declare the tool or its side effect | [tool_side_effect_unknown](#tool_side_effect_unknown) |
| 403 `grant_expired` | Every matching grant has expired | [grant_expired](#grant_expired) |
| 503 from a tool call | The gateway cannot load its policy or sign-in settings | [503 from the gateway](#503-from-the-gateway) |
| A response with the header `X-MCP-Central-Gateway: 1`: 404 `route_not_found`, 429 `tenant_limit_exceeded`, 503 `target_unavailable`, 502 `target_unreachable` or 403 `untrusted_proxy` | The central gateway answered before the request reached the server | [Central gateway responses](#central-gateway-responses) |
| `update` stops with `central MCP gateway setup required` | The install does not have the central gateway yet | [Update refuses: central MCP gateway](#update-refuses-central-mcp-gateway-setup-required) |
| `server deploy` fails or a server stays `Pending` | The operator rejected the spec, or the pod cannot start | [Deploy error](#server-deploy-reports-an-operator-error), [Pending](#server-stuck-in-pending-or-notready) |
| `server push` returns 401 | The saved sign-in was rejected | [server push returns 401](#server-push-returns-401) |
| `ImagePullBackOff` | The cluster cannot pull the server image | [Image pull credentials](#no-basic-auth-credentials-on-image-pull) |
| `x509: certificate signed by unknown authority` | A node or service does not trust a certificate | [x509 errors](#x509-certificate-signed-by-unknown-authority) |
| Tool calls missing from **Activity** or **Requests** | The analytics path is not delivering events | [Missing tool calls](#tool-calls-missing-from-activity-or-requests) |
| `address already in use`, or the adapter refuses to start or issue a session or certificate | The adapter port is taken, no grant matches, or `--runtime-url` is not https | [Adapter will not start or client cannot connect](#adapter-will-not-start-or-client-cannot-connect) |
| `server deploy` times out or prints an operator error | The operator rejected the server spec, or the rollout is still pending | [server deploy reports an operator error](#server-deploy-reports-an-operator-error) |
| Server `Pending`, `NotReady` or `CrashLoopBackOff` | The pod cannot schedule, pull its image or start | [Server stuck in Pending or NotReady](#server-stuck-in-pending-or-notready) |
| Setup pre-flight check blocked by a Certificate | A stale Certificate resource remains from an earlier setup | [Stale Certificate](#setup-pre-flight-check-blocked-by-stale-certificate) |
| Split platform API returns 401 | A component holds a stale or wrong-audience credential | [Split platform API 401](#split-platform-api-returns-401) |
| 401 `session_revoked` | The session was revoked | [Session expired](#session-expired-or-session_not_found); [error reference](mcp-implementation/error-reference.md) |
| 401 `missing_bearer_token` or `invalid_token` | The OAuth route needs a valid bearer token | [error reference](mcp-implementation/error-reference.md); [MCP OAuth](mcp-oauth.md) |
| 401 `missing_client_certificate` | The call carried no adapter certificate | [error reference](mcp-implementation/error-reference.md); [adapter section](#adapter-will-not-start-or-client-cannot-connect) |
| 403 `grant_without_trust` or `tool_not_allowed` | The grant sets no trust level, or (`tool_not_allowed`) a delegated tool rule does not allow the tool | [error reference](mcp-implementation/error-reference.md) |

## Sign-in

### Not logged in

The CLI reports `not logged in` or `platform API credentials are required` when
it has no saved sign-in. Sign in, then check which profile and API key it will use:

```bash
mcp-runtime auth login --api-url <platform-url>
mcp-runtime auth status
```

`auth status` reads local settings only. To check that the platform still
accepts them, run `mcp-runtime status`. You do not need `--use-kube` for normal
platform work; it is for administrators with direct cluster access.

## Server deployment

### `server deploy` reports an operator error

`server deploy` prints the operator's status message and false condition reason
as soon as the server enters `Error`. Fix the named field or resource in
`.mcp/servers.yaml`, run `mcp-runtime server validate --metadata-dir .mcp`,
then redeploy with `mcp-runtime server deploy <server-name> --scope tenant
--metadata-dir .mcp --update`. A pending deployment still waits up to five
minutes and reports its last observed condition on timeout. Use
`mcp-runtime server status --namespace mcp-team-<team-slug>` to inspect progress;
an administrator can use Kubernetes events and pod details if it stays pending.

### `tool_side_effect_unknown`

The gateway returned this error on a tool call.

**Cause:** The requested tool is absent from the rendered tool inventory, or
has no declared side effect. The gateway cannot determine the tool’s
side-effect class, so it denies the call. Sessions identify the caller and
consent; they do not contain tool inventories.

**Fix:**

1. Compare the tools your server lists (for example in your MCP client) with
   the `tools:` entries in `.mcp/servers.yaml`.
2. Add each missing tool with `requiredTrust` (`low`, `medium` or `high`) and
   `sideEffect` (`read`, `write` or `destructive`).
3. Validate, redeploy and apply the reviewed grant:

```bash
mcp-runtime server validate --metadata-dir .mcp --grant-file grant.yaml
mcp-runtime server deploy <server-name> --scope tenant --metadata-dir .mcp --update
mcp-runtime access grant apply --file grant.yaml
```

### `tool_not_granted`

The agent tried to call a tool that no `allow` rule in the active grant covers.
With `tool_denied`, a `deny` rule in a matching grant blocks the tool, even if
another grant allows it.

**Fix:** Review the grant’s `toolRules` and `allowedSideEffects`. Remove an
unwanted `deny` rule, or add an allow
rule for the intended tool and its side-effect class, validate the manifest
with `server validate --grant-file grant.yaml`, then re-apply it. `--tool` is
a flag on `access grant init`, not on `access grant apply`.

### `grant_expired`

Every grant that matches the caller has passed its `spec.expiresAt`.

**Fix:** Re-apply the grant with a later `expiresAt`, or remove the field to make it
open-ended for a same-team delegation. Cross-team grants must retain an expiry
within `MCP_CROSS_TEAM_GRANT_MAX_TTL` (default seven days). Existing session
expiries do not extend when the grant changes; an adapter using `--auto-refresh`
requests renewed access, subject to the current grant.

### Server stuck in `Pending` or `NotReady`

The `kubectl` commands below (describe, events) are administrator-only. Members
start with `mcp-runtime server status` and ask an administrator for the rest.

```bash
mcp-runtime server status --namespace mcp-team-<team-slug>
kubectl describe pod -n mcp-team-<team-slug> -l app=<server-name>
kubectl get events -n mcp-team-<team-slug> --sort-by='.lastTimestamp'
```

Common causes:

| Symptom | Cause | Fix |
|---|---|---|
| `ImagePullBackOff` | Registry credentials stale | See [image pull credentials](#no-basic-auth-credentials-on-image-pull); redeploy with `server deploy --update` |
| `Pending` (no node) | Cluster resource exhaustion | Scale nodes or reduce replicas |
| `CrashLoopBackOff` | Server crashes on start | Admin only: `mcp-runtime server logs <name> --namespace mcp-team-<team-slug> --use-kube --previous` |

### `server push` returns 401

```bash
# A push uses saved platform/registry credentials, not a pod pull secret.
# Re-login and retry.
mcp-runtime auth login --api-url <platform-url>
mcp-runtime server push --image <image> --scope tenant
```

## Access control

Look up any reason code in the [Error reference](mcp-implementation/error-reference.md).
To trace one call from client to server, use [Follow an MCP request](request-debugging.md).

### `401 missing_identity`

The platform could not verify who made the tool call, so it blocked the call
before checking the grant. Adding another grant will not fix missing identity.

This is the expected result for the example tool calls on the public reference
platform. You can still try its deployment, grant, and connection workflows.
On your own installation, ask the platform administrator to check the
[adapter identity setup](connect-clients.md#enterprise-mtls-and-spiffe).

### `no_matching_grant`

No grant for this server matches the caller. Compare the grant's server and
subject (person, agent and team ID) with the identity making the call. Every
subject field the grant sets must match. List grants with
`mcp-runtime access grant list --namespace mcp-team-<team-slug>`, or open
**Access control** in the console. If there is none, create one, or ask a team
owner or administrator.

### `trust_too_low`

The tool requires a higher trust level than the call has. The call gets the
lower of the grant's maximum trust and the session's consented trust. The
adapter requests `low` trust unless you set `--requested-trust`, so a grant with
a `high` maximum can still give a `low` session.

**Fix:** If the grant already allows the level the tool needs, restart your
`mcp-runtime adapter proxy` command with `--requested-trust medium` or
`--requested-trust high`. Otherwise, ask the grant owner to review its maximum
trust.

### `side_effect_not_allowed`

The tool is allowed, but its side effect (`read`, `write` or `destructive`) is
not in the grant's `allowedSideEffects`. If the agent needs it, add the side
effect to the grant and re-apply it with
`mcp-runtime access grant apply --file grant.yaml`.

### 503 from the gateway

The response body names the reason:

- `policy_unavailable`: the gateway cannot load its policy or session state.
  Retry after it recovers. If it continues, ask the platform administrator to
  check the gateway logs.
- `oauth_config_missing`, `oauth_issuer_missing` or `oauth_audience_missing`: the
  server's OAuth settings are incomplete. An operator must fix them.
- `oauth_provider_unavailable`: the gateway cannot reach or verify the identity
  provider. Ask the platform administrator to check the identity provider
  and its certificate chain (see the
  [Error reference](mcp-implementation/error-reference.md)).

### Central gateway responses

Requests to a server pass through the central gateway before they reach the
server's own gateway sidecar. A response that carries the header
`X-MCP-Central-Gateway: 1` was produced by the central gateway; the request
did not reach the server, and the sidecar's policy and audit trail do not
show it. A response without that header came from the sidecar or the server.

- `404 route_not_found`: no server is published at this host and path. Check
  the URL first. A platform administrator can check the server's
  `CentralRouteReady` condition.
- `429 tenant_limit_exceeded`: the team's servers together are over the
  platform's in-flight or rate limit. The body field `limit` says which one.
  Wait for the number of seconds in `Retry-After`. Open streams count as
  in-flight; close the ones you no longer need.
- `503 target_unavailable`: the server failed several times in a row and is
  given a few seconds without traffic. Retry after `Retry-After`. If it
  continues, the server's Pods are unhealthy.
- `502 target_unreachable`: the server could not be reached or did not answer
  in time. The request was sent at most once and is not retried. It may still
  have started work on the server, so check the outcome before repeating a
  call that changes something.
- `403 untrusted_proxy`: the request did not arrive through the platform's
  ingress. This is an installation fault, not a client error.

Administrators: the meaning of each code, the metrics, the route table and
the tenant limits are in
[Central MCP gateway](platform-services.md#central-gateway-responses).

### Grant applied but calls still denied

Read the error reason in the response body and jump to its section in
[Find your symptom](#find-your-symptom). The steps below apply when the
reason does not point to a specific fix.

1. Confirm the grant exists:
   ```bash
   mcp-runtime access grant list --namespace mcp-team-<team-slug>
   ```

2. Confirm the session exists and is not expired or revoked:
   ```bash
   mcp-runtime access session list --namespace mcp-team-<team-slug>
   ```

3. Check the server logs for the denial reason (administrator; direct
   Kubernetes mode):
   ```bash
   mcp-runtime server logs <server-name> --namespace mcp-team-<team-slug> \
     --use-kube 2>&1 | grep -E "deny|allow|session|grant"
   ```

4. Inspect the effective policy:
   ```bash
   mcp-runtime server policy inspect <server-name> \
     --namespace mcp-team-<team-slug>
   ```

### Session expired or `session_not_found`

Restart the adapter with `mcp-runtime adapter proxy ... --auto-refresh`, which
renews the in-memory adapter certificate a few minutes before expiry. If you see
`session_revoked`, the session was revoked; ask a team owner or platform
administrator to restore access.

The manual flow below is administrator-only. It uses manual sessions:

Use the active agent ID and team ID for this server. The sample ID
below only shows the format; replace it with an ID from the team's agent
directory.

```bash
# Create a new session
mcp-runtime access session init new-session \
  --server <name> --namespace mcp-team-<team-slug> \
  --human-id <user-id> --team-id <team-id> \
  --agent-id agt_01arz3ndektsv4rrffq69g5fav --trust low --expires-in 4h \
  --output session.yaml

# Administrator only; "admin" is a saved profile name (see auth use)
MCP_PLATFORM_API_PROFILE=admin \
  mcp-runtime access session apply --file session.yaml
```

## Adapter will not start or client cannot connect

- `address already in use` on `127.0.0.1:8099`: another process holds the
  default port. Start the adapter on another port with
  `--listen 127.0.0.1:<port>` (or set `MCP_RUNTIME_LISTEN_ADDR`), then update
  the URL in your MCP client to match.
- The platform refuses session or certificate issuance: no enabled grant
  matches the server and agent. Create one; see
  [Required grant](connect-clients.md#required-grant).
- `requires an https --runtime-url`: use the URL from the server's details in
  the console, `https://<mcp-host>/<server>/mcp`.

## Registry and images

### `x509: certificate signed by unknown authority`

The cluster node does not trust the registry's TLS certificate.

For `bundled-https` mode, the registry uses the internal `mcp-runtime-ca`. Nodes
must trust this CA. See [Cluster Requirements](cluster-readiness.md) for distribution-
specific node trust configuration.

### `no basic auth credentials` on image pull

The image's registry host must match a pull secret attached to the workload
ServiceAccount. A missing or stale secret, the wrong host, or a credential
without repository access can cause this error. Setup preserves existing
credential values on ordinary reruns; it does not rotate all API keys.

```bash
# Admin diagnostics: inspect secret metadata and ServiceAccount references.
kubectl get secret mcp-runtime-registry-pull -n mcp-team-<team-slug>
kubectl get serviceaccount mcp-workload -n mcp-team-<team-slug> -o yaml
kubectl describe pod -n mcp-team-<team-slug> <pod-name>

# Repair managed server pull wiring through the platform deployment path.
mcp-runtime auth login --api-url <platform-url>
mcp-runtime server deploy <server-name> --scope tenant --metadata-dir .mcp --update
```

If that workflow fails, retain its error and diagnose the registry/platform API
failure. Do not copy a platform service key into a hand-written tenant Secret.

## Analytics and observability

<span id="tool-calls-not-showing-in-the-analytics-dashboard"></span>

### Tool calls missing from Activity or Requests

These checks need cluster admin access.

1. Check the ingest service is receiving events:
   ```bash
   mcp-runtime ops logs ingest --since 5m
   ```
   `401` errors mean the analytics API key in the gateway sidecar is stale.
   Check the server’s analytics Secret reference and ingest logs. Repair using
   the saved setup configuration; restarting alone does not fix a wrong key.

2. Check the processor is consuming from Kafka:
   ```bash
   mcp-runtime ops logs processor --since 5m
   ```

3. Check Kafka has the `mcp.events` topic:
   ```bash
   kubectl exec -n mcp-observability kafka-0 -- \
     kafka-topics --list --bootstrap-server localhost:9092
   ```
   If `mcp.events` is missing, inspect `job/kafka-topic-init` and rerun `setup`.

4. Check the three-broker KRaft quorum and replicas:
   ```bash
   kubectl get pods -n mcp-observability -l app=kafka -o wide
   kubectl exec -n mcp-observability kafka-0 -- \
     kafka-metadata-quorum --bootstrap-server localhost:9092 describe --status
   kubectl exec -n mcp-observability kafka-0 -- \
     kafka-topics --bootstrap-server localhost:9092 --describe --topic mcp.events
   ```
   Healthy output shows three Kafka pods, three `mcp.events` partitions, replica
   factor `3`, and all assigned replicas in ISR.

5. If Kafka reports `InconsistentClusterIdException`, inspect its configured
   cluster ID and persisted broker metadata. Restore matching metadata or use
   the documented disaster-recovery process. Deleting broker PVCs discards
   queued audit events and is not a routine troubleshooting step.

### Split platform API returns 401

The split API pods (`mcp-platform-api`, `mcp-runtime-api`, `mcp-analytics-api`) may have started with stale API keys from a previous
setup run.

```bash
# After correcting configuration through the supported setup path,
# restart only a component that still needs to reload its credentials.
mcp-runtime ops restart runtime-api
mcp-runtime ops status
```

A `401` alone does not establish key drift. Check the saved login with
`mcp-runtime auth status`, identify the rejecting service, and distinguish an
expired user credential from service-to-service authentication failure.

## Platform and cluster health

### `cluster diagnostics` reports failures

```bash
mcp-runtime cluster diagnostics
```

Diagnostics runs the post-setup check suite and prints a remedy for each
failure. Follow the printed instructions. Most failures are missing ingress,
stale certificates, or image pull errors, and the remedy includes the `kubectl`
commands to fix them.

Before setup, run `mcp-runtime cluster doctor`.

### Setup pre-flight check blocked by stale Certificate

```text
ERROR  Stale Certificate "registry-cert" has DNS names [registry.local]
       but the expected registry host is "registry.example.com"
```

Inspect the installed Certificate and Ingress without deleting them:

```bash
kubectl get certificate registry-cert -n registry -o yaml
kubectl get ingress -n registry -o yaml
mcp-runtime cluster cert --help
```

Compare their hostnames with the saved install profile. Use the supported
certificate/configuration workflow to repair that mismatch, preserve existing
TLS Secrets, then rerun the configured setup command. Deleting every
CertificateRequest can affect unrelated issuance and is not a targeted fix.

### Platform stack stuck after node pressure or eviction

After `DiskPressure`, memory pressure, or a node restart, platform and telemetry pods can
be evicted and recreated. The stack is built to converge on its own once the
node recovers:

- Stateful stores (Kafka, ClickHouse, Postgres) run with the
  `mcp-shared-data` PriorityClass and request-serving services with
  `mcp-shared-services`, so data stores are evicted last.
- Kafka runs in KRaft mode with a fixed cluster ID and a persistent volume per
  broker, so a broker restart reuses its own metadata. StatefulSet PVCs are
  retained on delete and scale-down.
- Slow-starting stores and the ingest/processor pods have startup probes, so
  liveness does not restart them while a dependency recovers. Ingest and
  processor pods become ready again on their own once Kafka is healthy.
- `ingest` and `processor` use `imagePullPolicy: IfNotPresent` for pinned
  images, so a restart during a registry outage reuses the node's cached image.

Recovery check and repair:

```bash
mcp-runtime cluster doctor          # reports "platform stale pods", Kafka, and ingest readiness
mcp-runtime setup --env-file <saved-install-profile>  # retain registry, TLS, and issuer settings
```

`cluster doctor` flags `Failed` (Evicted, Error, ContainerStatusUnknown) pods
and orphaned `Completed` pods in `mcp-platform` and `mcp-observability`; `mcp-runtime setup` removes
them before re-applying the stack. Pods owned by a Job are left alone.

If Kafka logs `InconsistentClusterIdException`, setup refuses to delete the
broker volume automatically because that discards queued events. Restore the
metadata that matches the volume, or, if losing queued events is acceptable,
reset the Kafka PVCs explicitly and rerun `mcp-runtime setup`.

### Namespace stuck in Terminating

```bash
kubectl describe namespace <namespace>
kubectl get namespace <namespace> -o yaml
```

Check the namespace conditions for unavailable API services, remaining
resources, or finalizers. Repair the responsible controller or delete resources
through their owning management workflow. Removing finalizers blindly can
orphan workloads and does not repair a discovery failure.

## Getting more help

- Look up reason codes in the [Error reference](mcp-implementation/error-reference.md)
- Trace one tool call with [Follow an MCP request](request-debugging.md)
- Run `mcp-runtime <command> --help` for flag reference
- Run `mcp-runtime cluster diagnostics` for the full post-setup cluster diagnostic
- Check [GitHub Issues](https://github.com/tavric-labs/mcp-runtime/issues)
- [Contributor Troubleshooting](contributor/troubleshooting.md) for development-environment specific issues

## Update and rollback

### Update refuses: token audience setup migration required

`mcp-runtime update` stops before any cluster write with
`token audience setup migration required (...)` when a split API route lacks
its final token-exchange middleware. Image-only updates never migrate Ingress
rules. Run the steps in this order:

1. From the target release, run `mcp-runtime setup` with the installation's
   existing TLS, host, storage and mcp-auth options (the same flags or
   `--env-file` used to install; see `mcp-runtime setup --help`). Confirm the
   cluster and preserve certificates and the mcp-auth choice.
2. Re-run `mcp-runtime update`.

The same order applies to the scoped Grafana guard. Users sign in again after
the migration.

### Update refuses: central MCP gateway setup required

`mcp-runtime update` stops before any cluster write with
`central MCP gateway setup required (...)` when the release routes MCP servers
through the central gateway and the install does not have the
`mcp-central-gateway` Deployment. `update` maintains an installed central
gateway but never creates it, its route table or its certificates. Run the
steps in this order:

1. From the target release, run `mcp-runtime setup` with the installation's
   existing TLS, host, storage and mcp-auth options (the same flags or
   `--env-file` used to install; see `mcp-runtime setup --help`). Confirm the
   cluster and preserve certificates and the mcp-auth choice.
2. Re-run `mcp-runtime update`.

After setup, each server moves to the central route on its own once the
central gateway serves it; watch the `CentralRouteReady` condition. To go back
to direct routing, see
[Turning the central route off](platform-services.md#turning-the-central-route-off).

### Roll back a hand-imported image

If you imported an image by hand (for example with `k3s ctr images import`) and
set it on the operator or a platform Deployment, save the current object
before changing anything, then undo with the Deployment history:

```bash
kubectl get deploy mcp-runtime-operator-controller-manager -n mcp-runtime -o yaml > operator-deploy.before.yaml
# ... change and verify ...
kubectl rollout undo deploy/mcp-runtime-operator-controller-manager -n mcp-runtime
kubectl rollout status deploy/mcp-runtime-operator-controller-manager -n mcp-runtime
```

`kubectl rollout undo` returns to the previous ReplicaSet; the saved YAML is
the fallback if the history was pruned. Prefer `mcp-runtime update` over hand
imports so rollout and rollback stay on the supported path.
