# Changelog

Notable changes are curated here for users and operators. The format follows
[Keep a Changelog 1.1.0](https://keepachangelog.com/en/1.1.0/); versions use
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).
Earlier release notes remain available in [GitHub Releases](https://github.com/mcp-runtime/mcp-runtime/releases).

## [Unreleased]

### Fixed

- `mcp-runtime server get` and the server API no longer present a recovered
  server's old error as current
  ([#1118](https://github.com/tavric-labs/mcp-runtime/issues/1118)).
  `runtime_status.last_error` is still kept after recovery, but once the server
  is ready again it carries `resolved: true` and, when the recovery time is
  recorded, `resolved_at`. An error without `resolved` is a current failure.
- Server list/get responses and `mcp-runtime server get` report why a live
  inventory is missing as a stable `live_inventory_reason` beside the existing
  `live_inventory_error` text
  ([#1118](https://github.com/tavric-labs/mcp-runtime/issues/1118)): `pending`,
  `unauthorized`, `unreachable`, `timeout`, `protocol_error`, `invalid_server`
  or `unavailable`. The probe sends no credentials, so an OAuth or
  adapter-certificate server that is serving traffic now reads `unauthorized`
  instead of a bare `HTTP 401` or transport error string.
- runtime-api logs and counts a failed live inventory probe
  ([#1118](https://github.com/tavric-labs/mcp-runtime/issues/1118)). Each
  failure writes one `live inventory probe failed` line with the server
  namespace, name and reason, and increments
  `mcp_runtime_api_live_inventory_probe_failures_total{reason}`, once per server
  per cache cycle. Before, the only trace was a string in one API response.
- Live inventory can be read on an install where the public MCP host resolves
  in-cluster to the ingress controller
  ([#1118](https://github.com/tavric-labs/mcp-runtime/issues/1118)). There the
  probe was dropped by runtime-api's own egress policy, which allowed public
  addresses on 443 but not the Traefik pod's TLS listener that a CNI sees after
  Service DNAT, so every server reported `connection refused`. The new
  `NetworkPolicy/mcp-runtime-api-ingress-egress` allows runtime-api to reach
  Traefik pods in the `traefik` and `kube-system` namespaces on TCP 8443 and is
  delivered by `mcp-runtime update`. For a Traefik elsewhere, with other labels
  or another TLS port, rerun `mcp-runtime setup` with the install's existing
  options: it reads the live Traefik Deployment and maintains
  `mcp-runtime-api-ingress-controller-egress` for that identity.
  `mcp-runtime cluster doctor` gains a `runtime API ingress controller egress`
  check. OAuth and adapter-certificate servers still answer the
  unauthenticated probe with `401`; they now report `unauthorized` instead of
  `unreachable`.

## [0.26.1] - 2026-12-28

Fixes and hardening found while moving the reference platform to v0.26.0 and
auditing it afterwards. Deliver it with `mcp-runtime update`; no reset or
restore is needed. The first `mcp-runtime setup` or `update` run replaces the
operator and platform namespace pull credentials once (see the registry entry
below). The approval policy change needs the operator action described under
Security; an install with a hand-maintained policy must make that change itself.

### Added

- `mcp-runtime team delete <team-slug> --yes [--json]` and a **Delete team** action on the console's Teams screen let a platform administrator delete a team. Deletion removes the team, its memberships and its namespace record from the platform; the team's Kubernetes namespace, the MCP servers, grants and sessions in it, and the team's agents stay, so remove or deactivate those first. ([#1109](https://github.com/tavric-labs/mcp-runtime/issues/1109))

### Fixed

- `mcp-runtime setup` and `mcp-runtime update` can roll out a release that adds
  a platform image repository on an install whose bundled registry already
  requires repository-scoped pull credentials
  ([#1098](https://github.com/tavric-labs/mcp-runtime/issues/1098)). Moving to
  v0.26.0, setup created the `mcp-central-gateway` Deployment and then failed
  after the rollout timeout with `ImagePullBackOff`, because the `mcp-platform`
  pull credential did not cover the new repository. Before deploying or rolling
  images, both commands now issue a wider namespace credential when the recorded
  scope does not cover an image, using the administrator key the cluster already
  holds; registry authentication itself is not changed. If that is not possible
  they stop before changing any workload and print the
  `mcp-runtime registry enable-auth --realm ... --pull-namespace <namespace>`
  command to run. Pull Secrets now record their repositories in the
  `mcpruntime.org/registry-credential-repositories` annotation. A credential
  issued by an earlier release has no record, so the first setup run after this
  change replaces the operator and platform namespace credentials once; the
  replaced credentials stay valid until they expire. No reset or restore is
  needed. See
  [Release image repositories](docs/internals/registry-auth.md#release-image-repositories).
- The console's server inspector loads server details for a signed-in user. It read them outside the session proxy and got `401`, showing "Could not load some runtime details" ([#1100](https://github.com/tavric-labs/mcp-runtime/issues/1100)).
- An `MCPServer` whose stored object cannot be decoded is no longer dropped
  from server listings without a trace. It is listed with the new status
  `Invalid`, object metadata only and a message saying its spec could not be
  read, it counts toward its owner's active-server publish limit like any other
  server, and the runtime API logs its namespace, name and the decode error.
  The administrator overview reports it as a failure and `server deploy` stops
  waiting on it. Clients that match on server status should treat `Invalid` as
  not ready
  ([#1088](https://github.com/tavric-labs/mcp-runtime/issues/1088)).
- Bundled Grafana now runs with Grafana Live disabled
  (`GF_LIVE_MAX_CONNECTIONS=0`), so dashboard pages no longer retry the
  `/grafana/api/live/ws` websocket and log `400` responses behind platform
  sign-in. `mcp-runtime update` applies the setting to an existing installation
  and restarts Grafana; streaming panels and live dashboard-change
  notifications are not available
  ([#1102](https://github.com/tavric-labs/mcp-runtime/issues/1102)).
- `mcp-runtime access grant init --agent-id <agent-id>` now writes the agent's team ID to `subject.teamID` when you are signed in, so the documented command no longer ends in `API 422: agent is unknown, inactive, or outside the subject team` on `access grant apply`. Without a sign-in the file is still written and a warning says how to get the team ID (`mcp-runtime agent get <agent-id>`). ([#1111](https://github.com/tavric-labs/mcp-runtime/issues/1111))
- `mcp-runtime access explain --session` now takes the human, agent and team you do not name from the session, as the gateway does, instead of answering `session_not_found` for an active adapter-issued session. When a named identity differs from the session's subject, the denial says so. ([#1111](https://github.com/tavric-labs/mcp-runtime/issues/1111))
- The console now says that a team slug already exists when team creation is rejected for a duplicate, instead of `create team: status 400`. ([#1111](https://github.com/tavric-labs/mcp-runtime/issues/1111))
- The gateway sidecar no longer logs `TLS handshake error ... EOF` for every kubelet probe on its mTLS port (about 18 lines a minute per server). Other handshake failures are still logged ([#1101](https://github.com/tavric-labs/mcp-runtime/issues/1101)).

### Security

- Proxy identities are approvable only from their own namespaces
  ([#1089](https://github.com/tavric-labs/mcp-runtime/issues/1089)). The
  workload approval policy pinned the Traefik and central MCP gateway SPIFFE
  URIs but selected by issuer and requester only, so a `Certificate` created in
  any namespace could obtain either identity. `mcp-workload-tls` now approves
  DNS-name certificates only; `mcp-workload-tls-platform-proxies` allows both
  proxy URIs in `mcp-platform`, and `mcp-workload-tls-server-ingress` allows
  Traefik's URI in namespaces labelled `platform.mcpruntime.org/managed=true`
  (the catalog and team namespaces Runtime manages), which keeps the
  `MCP_CENTRAL_GATEWAY=false` rollback working. Operator action: re-apply
  `config/cert-manager/approval-policies.yaml` and confirm all five policies
  report `Ready=True`. An install with its own workload issuer and a
  hand-maintained policy must make the same change itself: remove the proxy
  URIs from the unscoped policy and add the two namespace-scoped policies, as
  described in
  [Connect clients](docs/connect-clients.md#enterprise-mtls-and-spiffe).
  An `MCPServer` applied by hand to a namespace without the label no longer
  gets a Traefik client certificate in rollback mode.
- A shared-catalog server with no recorded owner can now be redeployed or retired only by a platform administrator. Previously any user allowed to publish to the catalog could change, take ownership of, or retire it. ([#1110](https://github.com/tavric-labs/mcp-runtime/issues/1110))

## [0.26.0] - 2026-12-28

This release is breaking: MCP traffic now goes through a central gateway, and
an existing install must run `mcp-runtime setup` from this release before
`mcp-runtime update` will proceed. No data reset or restore is needed. The
reference platform follows the
[v0.26.0 central gateway note](hack/deploy/reference/central-gateway-v0.26.0.md).

### Added

- MCP tool annotation hints
  ([#952](https://github.com/tavric-labs/mcp-runtime/issues/952)): the platform
  now reads `readOnlyHint`, `destructiveHint`, `idempotentHint` and
  `openWorldHint` from a server's `tools/list` and shows what they suggest.
  `catalog tools` has a `HINT` column and a `--hint-review` filter, the tools
  API returns `hints` per tool, `server validate --from-server` warns when a
  declared side effect disagrees with the annotation, and `server init
  --from-server` seeds a tool the server marks as writing or destructive with
  that side effect instead of `read`. Annotations are the server's claims: they
  are never enforced, never grant access and never lower a declared side
  effect. To accept one, set the tool's `sideEffect` in `.mcp/servers.yaml` and
  deploy again.
- Central MCP gateway
  ([#1006](https://github.com/tavric-labs/mcp-runtime/issues/1006)): `setup`
  now deploys `mcp-central-gateway` (two replicas in `mcp-platform`), and every
  MCP server that has the gateway sidecar and a Traefik ingress class is
  reached through it: client → Traefik → central gateway → the server's
  sidecar. There is no per-server setting. Operators get an in-flight cap and
  a rate limit per tenant that are shared by all of that tenant's servers (the
  team, or the namespace when no team is set), and a circuit breaker per
  server so one failing server does not affect another. The central gateway
  never retries a request. Identity, tool authorization, session revocation,
  credential injection and audit stay in the sidecar; the central gateway has
  no Kubernetes API access and holds no credentials.
  - **Breaking, setup required:** `mcp-runtime update` to this release refuses
    an install that does not have the central gateway
    (`central MCP gateway setup required`). Run `mcp-runtime setup` from this
    release with the installation's existing options first, then `update`.
    No data reset or restore is needed. With adapter certificates, expect a
    short period of denied MCP requests per server while its Pods restart to
    accept the central gateway as their peer.
  - `spec.ingressAnnotations` no longer apply to servers routed through the
    central gateway: their public route is a Traefik `IngressRoute` in
    `mcp-platform`, not an Ingress in the server namespace. Servers on another
    ingress class or without the sidecar keep their direct route and their
    annotations.
  - MCP requests take one more network hop, and an outage of every central
    gateway replica stops MCP traffic to all routed servers (the console and
    APIs are not affected). The pilot has run on Kind in CI only, with one and
    two gateway replicas: there the hop added 0.3 to 1.3 ms at the median.
    Sustainable stream concurrency and how far the tenant limit drifts across
    replicas have not been measured, and nothing has run on staging-scale or
    production traffic. The tenant limit is approximate: each replica
    enforces its share of the configured value.
  - New client-visible responses, each with the header
    `X-MCP-Central-Gateway: 1`: `404 route_not_found`,
    `429 tenant_limit_exceeded`, `503 target_unavailable`,
    `502 target_unreachable` and `403 untrusted_proxy`. Each `MCPServer`
    reports a `CentralRouteReady` condition, `cluster doctor` checks the
    gateway, and `ops status`, `ops logs` and `ops restart` accept
    `mcp-central-gateway`.
  - Rollback: setting `MCP_CENTRAL_GATEWAY=false` on the operator Deployment
    restores direct Traefik-to-sidecar routing for every server. It is an
    install-wide switch for recovery, not a supported second mode.

  See [Central MCP gateway](docs/platform-services.md#central-mcp-gateway) for
  operation and the [design](docs/internals/central-gateway-design.md) for the
  decisions, the pilot results and what they do not show.

### Fixed

- Registry push: when the platform cannot confirm the push helper namespace
  (Kubernetes API outage, timeout, RBAC drift or a missing namespace), the push
  API now answers 503 `registry helper namespace unavailable` and logs the
  cause. It used to answer 400 with the raw Kubernetes error text, which made a
  transient platform failure look like a permanent client mistake.
  ([#1018](https://github.com/tavric-labs/mcp-runtime/issues/1018))
- Gateway sessions: a session revoked or removed moments after enrollment can
  no longer authorize a tool call that was already waiting on the gateway's
  one-off session lookup. The gateway now prefers what its change feed applied
  during that lookup and keeps a revocation seen by either source; if the feed
  advanced without a row for the session, the call is denied as temporarily
  unavailable and succeeds on retry.
  ([#1028](https://github.com/tavric-labs/mcp-runtime/issues/1028))
- A server refused its public route because an older server already serves it
  no longer keeps answering on that route when it uses adapter certificates.
  The operator now removes the refused server's Traefik route, not only its
  plain Ingress
  ([#1027](https://github.com/tavric-labs/mcp-runtime/issues/1027)).
- The operator no longer rewrites a server's Deployment on every reconcile. A
  `kubectl rollout restart` is no longer undone by a second rollout, and a
  paused Deployment or a changed `revisionHistoryLimit`,
  `progressDeadlineSeconds` or `minReadySeconds` is kept. The pod template's
  annotations are now left to other tools; everything else in the pod template
  is still reset to what the MCPServer asks for
  ([#1027](https://github.com/tavric-labs/mcp-runtime/issues/1027)).
- A failed `mcp-runtime update` now restores the previous ConfigMap keys
  before it rolls workloads back, so the restarted pods read the previous
  configuration instead of the values the failed update wrote
  ([#1019](https://github.com/tavric-labs/mcp-runtime/issues/1019)).
- `mcp-runtime update` now reports a ConfigMap it could not restore after a
  failed rollout instead of discarding the error. The result lists it as
  `rollback-failed` with the keys to restore or remove and a `kubectl`
  recovery command, and `--json` output gains `configMapRollbackErrors` in that
  case. A live ConfigMap without data no longer crashes the rollback
  ([#1019](https://github.com/tavric-labs/mcp-runtime/issues/1019)).
- The per-user active-server limit can no longer be bypassed while the
  Kubernetes API throttles, denies or fails `MCPServer` reads. Server listing
  used to answer such a failure from Deployments, which counted as zero servers
  and let the publish through; it now falls back to Deployments only when the
  `MCPServer` resource is not installed. During such a failure a publish that
  needs the limit check is refused and server lists return an error instead of
  Deployment-only data
  ([#1020](https://github.com/tavric-labs/mcp-runtime/issues/1020)).
- Applying a bundled StatefulSet whose immutable fields changed no longer
  fails with `already exists` and leaves the data service deleted. The
  recreate now waits (up to 5 minutes) for the old StatefulSet and its pods to
  finish terminating before creating the replacement, and reports a timeout
  that names the object if it never goes away
  ([#1020](https://github.com/tavric-labs/mcp-runtime/issues/1020)).

### Security

- Registry push: the image reference in a push request can no longer be
  interpreted by the shell in the in-cluster push helper pod. A member of any
  team could previously craft a target that ran commands in that pod, which
  mounts the platform registry publisher credential when the registry uses
  token authentication. The helper now runs a fixed script and receives the
  target, transfer URL and token as plain arguments, and the push API rejects
  any target that is not a well-formed image reference
  (`registry[:port]/repository[:tag][@digest]`, lowercase repository path) with
  400 before the image is uploaded. Deploy with an ordinary `mcp-runtime
  update`. ([#1015](https://github.com/tavric-labs/mcp-runtime/issues/1015))


## [0.25.0] - 2026-12-27

This release is breaking: API request and response bodies are now snake_case,
and so are the local adapter service's saved profiles and control API.
Manifests applied with `-f` keep their camelCase fields, and third-party
formats such as MCP tool schemas are unchanged.

Deploying it:

- **Platform:** an ordinary `mcp-runtime update` to this release is enough.
  There are no CRD, release wiring or database schema changes, so no fresh
  setup or data recovery is needed.
  One exception: an install set up with `setup --strict-prod` and scoped
  Grafana must rerun `setup` with this release to get the Grafana sign-in fix
  listed under Fixed; `update` does not re-render that manifest.
- **CLI and console:** move them together with the platform, and do not mix
  versions. This platform rejects a grant or session apply from an earlier CLI
  with a message naming the unknown field. The other direction is unsafe: an
  earlier platform ignores field names it does not know, so applying a grant
  or session with this CLI against it silently drops settings such as the
  expiry and trust limits.
- **Local adapter service and macOS app:** install the CLI and app from this
  release together. A profiles file saved by an earlier build is refused,
  unchanged; convert it with the
  [adapter profile format note](hack/deploy/reference/adapter-profile-format.md)
  before starting the service.
- **Your own API clients and scripts:** rename the fields listed under
  Changed.

### Added

- `auth check [profile...]` contacts each saved profile's platform and reports `ok`, `rejected` or `unreachable`, so stale profiles are easy to find; it fails when a key is rejected.
- `auth remove <profile>` deletes one saved platform profile; it refuses to remove the current profile while others exist, and removing the last one deletes the credentials file. `auth use <profile> --check` verifies the profile's API key with the platform before switching and leaves the current profile unchanged if it is rejected. `auth use` without `--check` is unchanged and stays offline.
- `MCP_HELPER_POD_TERMINATION_GRACE` (a duration such as `1s`) sets
  `terminationGracePeriodSeconds` on the in-cluster registry push helper used
  by `setup` and in-cluster pushes. It is unset by default, which leaves the
  helper pod and the Kubernetes default of 30 seconds unchanged; values round
  up to whole seconds and never produce a force delete.

### Changed

- **Breaking wire format** (no external clients yet; deploy API, CLI and console together): server, access-grant and access-session summaries now report their creation time as `created_at` instead of the misnamed `age`. `server list -o json`, `server get` and `access grant|session get` print the new name; the console and CLI are updated in the same change. A CLI built from this release reading an older platform API shows no creation time until the platform is updated.
- **Breaking wire format, server responses**: the server list/get response is now snake_case throughout: `image_tag`, `auth_mode`, `auth_headers`, `credential_presence`, `gateway_enabled`, `service_port`, `runtime_status` (with `connection_state`, `auth_source`, `last_error.observed_at`, `last_probe_time`, `last_session.used_at`/`tool_name`, `last_session_state`), `live_inventory` (`fetched_at`, `protocol_version`), `live_inventory_error`, tool entries (`required_trust`, `side_effect`, `risk_level`) and conditions (`last_transition_time`, `observed_generation`). `server get` and `server list -o json` print the same names. MCPServer manifests and the `spec` you send when creating a server keep their Kubernetes field names; MCP protocol objects inside `live_inventory` and the `access_json` client snippet are unchanged.
- **Breaking wire format, remaining responses**: the signed-in principal returns `allowed_namespaces`; team membership removal returns `user_id` and the membership body accepts `user_id`; revoking a grant's sessions returns `revoked_sessions`; server trace responses use `trace_id`, `span_id`, `parent_span_id`, `start_time_unix_nano`, `end_time_unix_nano` and `duration_ms` (span `attributes` and `status` remain OpenTelemetry objects).
- **Breaking wire format, adapter enrollment**: adapter session, preflight and certificate bodies are snake_case (`server_name`, `agent_id`, `requested_trust`, `requested_ttl`, `human_id`, `team_id`, `consented_trust`, `policy_version`, `expires_at`, `trust_domain`, `adapter_certificates_enabled`, `issuer_ready`, `route_eligible`, `route_ready`, `ca_bundle`, `spiffe_id`). An adapter from an earlier CLI cannot enroll or renew against an updated platform: update the CLI on every machine that runs `mcp-runtime adapter` in the same rollout as the platform. Local adapter profiles and service state on disk are unchanged.
- **Breaking wire format, grants and sessions**: grant and session API bodies and responses are snake_case: `server_ref`, `subject.human_id` / `agent_id` / `team_id`, `max_trust`, `allowed_side_effects`, `policy_version`, `expires_at`, `tool_rules[].required_trust`, `primitive_rules`, `consented_trust`, `grant_name`, `grant_namespace`, `server_uid`, `revoked_at`, `revocation_cause`. `access grant get`, `access session get` and the grant and session lists inside agent and workspace responses print the same names. Manifests applied with `-f` are unchanged (`serverRef`, `maxTrust`, ...); the CLI converts them. Grant and session apply bodies now reject unknown fields with `400` and name the field, so an earlier-style body fails instead of losing its expiry or trust limit. Scripts that turned `access session get` output into a manifest by copying keys must map the names.
- **Breaking local format, adapter service.** The adapter service's saved profiles file and its control API (used by `mcp-runtime adapter service` and the macOS Dock app) use snake_case fields (`runtime_url`, `local_url`, `auth_state`, `cert_expires` ...); the control protocol is 2. The CLI, service and Dock app must come from the same build. A profiles file saved by an earlier build is refused, unchanged, with a message naming the field; convert it with the steps in [the adapter profile format note](hack/deploy/reference/adapter-profile-format.md).
- Grant, session and adapter API error messages name the API's snake_case fields (`unknown server_ref`, `subject.team_id`, `expires_at is required for cross-team grants`). Validation that the CLI runs on a manifest before sending it still names manifest fields.
- `cluster diagnostics`, `cluster doctor` and the post-setup smoke in `setup`
  now show how long each check took: every result line ends with the elapsed
  time, for example `registry Service — … (0.3s)`, and a closing line
  `N checks took <total>; slowest: …` names the five slowest checks. Check
  names, order, pass/fail results and exit codes are unchanged. Scripts that
  match a whole result line must allow the ` (<seconds>s)` suffix; the check
  name before ` — ` is unchanged.
- `cluster diagnostics` creates its temporary probe pods (curl probes and the
  image pull smoke pod) with `terminationGracePeriodSeconds: 1`. Cleanup is
  still a blocking, graceful `kubectl delete pod`, but it no longer waits up to
  30 seconds after a check has its answer when the probed image ignores
  SIGTERM. No check result changes. `MCP_HELPER_POD_TERMINATION_GRACE=<duration>`
  overrides the value; `0s` restores the Kubernetes default.
- Documentation: [Teams and Access](docs/teams-and-access.md#bind-a-grant-to-an-agent)
  now explains how a grant is bound to an agent in the console and that the
  adapter creates the matching session.
- **Console usability pass.** Servers: calmer card metrics states, a recovered past error no longer reads as a current failure, readable runtime status. Access control: every inactive grant or session says why (disabled, expired, revoked), a status filter, a plain-language summary of what a grant permits, and sessions shown under the grant that issued them. Platform overview and Operations: a one-line verdict, failures first, "Updated" times next to Refresh, and counts that say Loading or Unavailable instead of a bare dash or a false zero. Teams and agents: active agents first with a hide-inactive control, copyable team and agent IDs, clearer create-account versus add-existing-user choice, explicit consequences when deactivating an agent or demoting the only owner. API keys: what a key is for and how to use it, a harder-to-miss one-time reveal, and a revoke confirmation that states the impact. Sign-in and navigation: clearer errors for a rejected admin console key, notices for no-access and unknown pages, and a mobile menu that opens under the top bar. Shared: form-control borders, focus rings and sort icons meet contrast requirements in both themes, status badges differ by shape as well as colour, 44px touch targets on mobile, and reduced-motion support. Behaviour changes: destructive confirmation dialogs open with focus on Cancel; closing a newly created key without copying asks once; percentages show `<1%` and `>99%` instead of rounding to 0% or 100%.
- **Console tables.** A table's Actions column stays pinned at the right edge when the table is wider than the page, so row controls no longer scroll out of view on a laptop. On phones each row is shown as a card with its column names instead of a sideways-scrolling table. The agents table on a team's page lists active agents first and shows inactive ones quietly.
- Console access forms: creating a grant now starts from an **Agent** picker, and the grant's team is taken from that agent, so a grant can no longer be saved unbound when an agent was intended. **Limit to one member** optionally narrows it to one member; grants for a member through any client or for a whole team moved under **Advanced: grant without an agent**. A manual session is now created from a **Grant**, which supplies its server and subject, so it cannot name a subject no grant covers. The form also rejects an unfinished subject choice instead of saving a broader one. No API, CLI or gateway change; existing grants and sessions are unaffected.
- Text tables for `server list` and `server status` show a short relative age (`5m`, `3h`, `45d`) instead of the raw creation timestamp; JSON output is unchanged. `server status <name>` prints `Connection:` and `Last session:` lines instead of tab-separated text.
- `credential source|binding list|get|delete` now fail with the standard "required flag(s) "namespace" not set" error when `--namespace` is missing, instead of "valid credential namespace, kind and name required".
- `access grant list` shows `STATE` (`active`, `disabled` or `expired`) and `EXPIRES` columns in place of `DISABLED`, so an expired grant no longer looks active. `access grant get` and the grant list API now include the policy version and tool rules (`policy_version` and `tool_rules` in the API), so you can see which tools a grant allows without exporting the manifest.
- Kind QA E2E `observability` scenario asserts trace content once, against
  Tempo directly, and gateway latency quantiles once, against Prometheus
  directly; the repeated search and p95 query through Grafana's datasource
  proxies are removed, and the summary no longer prints `traces.grafana_*` or
  `metrics.grafana.gateway.p95`. Grafana's Tempo and Prometheus datasources
  stay covered by the trace-by-ID and `up` proxy checks. Contributors reading
  the scenario summary should use the `traces.tempo_*` and
  `metrics.gateway.quantiles` rows
  ([#1050](https://github.com/tavric-labs/mcp-runtime/issues/1050),
  [#1051](https://github.com/tavric-labs/mcp-runtime/issues/1051)).
- Release gate: the four disposable-VM staging cells moved from Pre-release
  Regression into a separate `release-staging.yaml` (Release Staging) run, so a
  failed regression job can be re-run when that run completes instead of after
  about 100 minutes of serialized staging. Operators now start both runs with
  `python3 hack/release/dispatch_gate.py --repository tavric-labs/mcp-runtime --ref main`
  (or dispatch `pre-release-regression.yaml` and `release-staging.yaml` by hand)
  and re-run failures per run with `gh run rerun <run-id> --failed`. Release
  publication requires both runs: `hack/release/verify_gate.py` checks each is
  a successful `workflow_dispatch` run on the exact commit in this repository
  with every required job present once in its latest attempt. The required job
  set is unchanged apart from two added Release Staging jobs. Pre-release
  Regression alone no longer authorizes a release. See
  [Release Gate](docs/contributor/release-gate.md#run-and-publish).
- Staging E2E no longer idles about 31 seconds after each platform image is
  published. Setup deletes a `registry-pusher` helper pod per image, and that
  pod ignored SIGTERM for the full 30-second default grace period even when
  every image was a content-hash cache hit (about 4.5 minutes per
  cell, 18 minutes per four-cell release gate). The runner now sets the new
  opt-in `MCP_HELPER_POD_TERMINATION_GRACE=1s`; the same images are published
  the same way. The staging log also reports per-step and per-image setup
  timings (`setup-timing.tsv`) and per-command diagnostics timings.

### Fixed

- `setup --strict-prod` now switches Grafana to platform sign-in when it
  enables scoped Grafana. With internal analytics TLS the Grafana manifest was
  re-serialised before the sign-in settings were applied, so the `/grafana`
  route moved behind the platform session while Grafana itself kept its own
  login form and ignored the platform identity. Rerun `setup` with this
  release on an affected install; no data is changed.
- `MCPServer` `CanaryReady` condition now reads `False` / `CanaryNotConfigured` ("No canary rollout is configured for this server") when no canary rollout is configured, instead of repeating the server-wide `Ready` / "All resources reconciled" with a `False` status. Only the condition's reason and message change; its status and `status.canaryReady` are unchanged.
- `cluster diagnostics`: on a cluster with adapter certificates
  (`MCP_ADAPTER_CERTIFICATES=true`) the passing `MCPServer reconcile smoke`
  check waited its whole 150-second Ingress timeout before it looked at the
  Traefik IngressRoute the operator publishes there instead of an Ingress. It
  now reads both on every poll and passes as soon as either exists. The result,
  its detail text, the time allowed for each route kind and the failure message
  are unchanged.
- `server metrics` prints `unavailable` for a missing series instead of `unavailable seconds` or `unavailable per second`.
- Creation times in server, grant and session summaries are now reported in UTC. They were formatted in the API process's local time zone with a literal `Z`, which was wrong on any host not running in UTC.
- QA E2E and the Cilium scoped-observability fixture preload `postgres:16-alpine`
  through the local registry mirror like the other third-party images. Kind
  nodes previously pulled it from Docker Hub at run time, so a rate-limited
  runner (HTTP 429) failed setup after a 19-minute rollout wait. An offline
  check now fails when a `k8s/` image is missing from the mirror list.
- QA E2E stops `setup test mode` within about two minutes when a Kind pod
  cannot pull its image for a reason that does not recover: a registry rate
  limit (429), refused access (401/403) or a missing image. The failure names
  the pod, the image and the registry error instead of running out setup's
  rollout deadline (19m39s in the gate run that hit Docker Hub's limit). Pulls
  that recover, network errors and 5xx responses do not trip it;
  `E2E_IMAGE_PULL_FAIL_FAST=0` turns it off. Harness only: `mcp-runtime setup`
  is unchanged. See [Image pull fail-fast](docs/internals/testing.md#image-pull-fail-fast).
- The Cilium scoped-observability job (pull requests and Pre-release
  Regression) now reuses content-hash images. It already set
  `E2E_IMAGE_CACHE=1` but had neither `packages: read` nor a GHCR login, so
  every cache probe was denied and all nine platform images were rebuilt
  (about six minutes per run). The job stays pull-only: `E2E_GHCR_PUSH=0` with
  the ref guard, no `packages: write`, and a miss or failed pull still builds
  locally. The workflow policy test now requires that shape.

## [0.24.1] - 2026-12-27

### Security

- CI image cache: pull-request QA E2E runs can no longer push into the trusted GHCR cache namespace. Previously a same-repo PR could publish an image under the content hash of `main`'s sources, which `main`, the full QA run and the release-gate staging suites would then pull. PR runs are now pull-only and build on a miss; only the new `image-cache-warm` workflow (push to `main`, `packages: write` on that job only) writes trusted tags. A cached hit whose pull fails now falls back to a local build, cached images carry a provenance label, and the content hash gains a schema version and base-image freshness so old tags are not reused. Example server images and the server build context are cached by content hash too (`E2E_IMAGE_CACHE_CONTEXTS=1`). A workflow policy test keeps PR-reachable jobs from regaining push rights.

### Changed

- CI and test infrastructure only; no change to the platform, CLI behavior,
  APIs or CRDs. Hosted deployments can move from 0.24.0 with an ordinary
  `mcp-runtime update`; no fresh setup or recovery is needed.
- QA E2E is faster and more deterministic: bounded polling helpers replace
  fixed sleeps, port-forward reuse is verified, and checks that lower layers
  already guard were moved down into unit and integration tests.
- A shared envtest/Postgres integration harness and mutation-proven unit tests
  (credential broker, session sync, policy decisions, gateway fail-closed paths,
  CLI secret handling, registry authorization) were added. The platform API's
  authenticator is now built by a small constructor shared with the test
  harness; its behavior is unchanged.


## [0.24.0] - 2026-12-26

### Added

- Single-server `server status <name>`, platform-authenticated `server logs`
  with bounded time windows and line limits, and `server metrics` with scoped
  Prometheus/Grafana links. Authorized owners and team members can read
  standalone-server container logs without Kubernetes credentials; gateway
  metrics and Grafana authorization remain unchanged. Deploy the bounded-log
  Runtime API before using the new CLI log contract. Grafana SSO activation
  still requires the supported setup migration.
- `cluster bind`, `cluster binding`, and `cluster unbind` save, inspect, and
  remove an explicit kubeconfig/context target for `--use-kube` commands.
  Bound commands print their target and reject invalid bindings without falling
  back to another cluster; kubectl's current context stays unchanged.
- macOS adapter: edit a profile's Agent ID from the app without removing it (new control-socket `PATCH /v1/profiles/{id}`); run Reconnect afterwards to enroll the new agent.

### Changed

- Usability pass over the console, CLI and docs: clearer labels, empty, loading
  and error states, readable refusal reasons, CLI help examples and next-step
  hints on errors, an updated CLI reference and a new
  [console and CLI map](docs/ui-and-cli-map.md). No new commands, flags, pages,
  routes or API calls. Mistyped server names in `server build image` list the
  servers the metadata defines, a `server deploy` timeout explains a pending
  Ingress load-balancer address, unknown-flag errors suggest the nearest real
  flag, and the macOS adapter's copied sign-in command now includes the required
  `--api-url`.
- The OAuth Go example's SDK update returns unsupported-protocol rejections as
  structured JSON-RPC errors (`-32022`, with requested/supported versions) while
  retaining HTTP 400. QA checks these structured fields instead of SDK message
  wording.
- Go modules and builder images now use Go 1.27.5. Dependabot updates all Go
  modules together, including the OAuth and credential-form examples; CI verifies
  declared and selected shared OpenAPI and Kubernetes dependency versions for the
  root and service modules. CI builds, vets and tests every example module
  under `examples/`.
  [#1030](https://github.com/tavric-labs/mcp-runtime/issues/1030),
  [#1032](https://github.com/tavric-labs/mcp-runtime/issues/1032)

- Updated the OAuth Go example to mcp-auth Go SDK v0.4.0 and refreshed OAuth
  dependencies in the Go examples.
  [#1039](https://github.com/tavric-labs/mcp-runtime/pull/1039)
- Console: signed-out deep links keep their route and show its sign-in prompt instead of redirecting to Servers; sign-in and Cancel return to the route you came from (validated `next` parameter; sign-out also returns you there after signing back in).
- Console: the server inspector Copy button copies the config shown in the active client tab (it always copied raw JSON before); the Requests feed shows the denial reason when the gateway recorded one; the compact menu moves focus into itself and closes on an outside click; the agent Connect and Activity panels explain the expected `401 missing_identity` denial.
- CLI: `access grant list` and `access session list` end each row with `STATUS` (active, disabled, revoked, expired) and `EXPIRES`. `--agent-id`, `--human-id` and `--team-id` are now the documented names on `access explain` and the adapter commands; the short `--agent`, `--human` and `--team` still work as hidden aliases, but their error messages and `Did you mean` hints now name the `-id` form.
- CLI **(breaking for scripts)**: `agent deactivate` requires `--yes`, like `user deactivate`. `cluster status` exits non-zero when the MCP CRD or operator pods are missing. `catalog tools --team` and `catalog tool --team` take a team slug (an unknown or invisible team now fails instead of returning an empty list).
- CLI: `server list`, `team list`, `agent list` and `team user list` accept `--output json`; `team create` and `team user remove` accept `--json`; `cluster doctor` and `cluster diagnostics` accept `--kubeconfig` and `--context`; `registry` is marked `(admin)` and `registry provision` has a purpose line.

### Fixed

- Remove Runtime API's Kubernetes replacements so dependency bumps affect the
  compiled client libraries; align Kubernetes clients on 0.37.4 and OpenAPI on
  0.154.0. Preserve existing HTTP transport instrumentation with otelhttp 0.73.0.
  [#1033](https://github.com/tavric-labs/mcp-runtime/issues/1033)
- macOS adapter packaging (`hack/release/macos-adapter/package.sh`) failed on
  macOS 27 because its `lipo -verify_arch arm64 x86_64` check is rejected there;
  each architecture is now verified separately, which also works on older macOS.
- The console labels a grant's stored team value "Team ID", and the macOS adapter
  labels the signed-in user and agent values as IDs, instead of showing raw IDs
  under a name-like label.
- The Retire confirmation says only the server's owner or a platform administrator
  can retire it, since the server list cannot tell who owns each server.
- The agent page opens with one line that says where the agent stands (inactive, no
  usable grant, granted but not connected, or connected) and the next step. Warning
  notices, such as the cross-team grant banner, now have warning styling.

- The macOS adapter no longer shows a raw control-socket path on a fresh, not-yet-installed
  window, no longer repeats the sign-in instruction as a red error under a profile that
  only needs a sign-in, and no longer says the platform host did not answer when the
  profile simply is not signed in.
- Usability pass 2 (reviewed by an agent swarm, each commit re-checked against the code):
  clearer wording, states and next steps across the console (agents, teams, workspace,
  API keys, platform overview, access control, requests, servers, sign-in), the CLI
  (server publish/status/logs, access, agent, auth, cluster and adapter hints) and the
  macOS adapter, plus docs fixes. User-visible behavior changes beyond wording, all
  UI-side: the gateway-decision table sorts by time, server and decision; load errors
  there and on a linked access record show the specific reason; sign-in errors tell an
  unreachable platform from a rejected credential; the signed-out sidebar has a Sign in
  button; the compact menu shows page descriptions; touch targets are larger.
  CLI help, error and hint text changed; stdout formats scripts may parse, flags,
  defaults and exit codes did not.
- Documentation pass: 44 pages re-checked against the built `--help` and the code; every section opens with audience, prerequisites and reading order; docs and README links use the canonical `tavric-labs/mcp-runtime` repository; Go `1.27+` stated consistently.

### Security

- Update Go to 1.27.5 and golang.org/x/net to 0.65.0 to address the HTTP parsing,
  proxy and resource-exhaustion findings reported by the dependency PR scans.

## [0.23.0] - 2026-12-03

### Added

- The opt-in team intent journal supports durable acceptance operations with
  actor-scoped request replay, immutable accepted contents, and operation/job/revision
  correlation. Accepted operations, team records, and queue jobs commit atomically;
  execution results remain separate from namespace health. Public HTTP 202 route
  cutover remains tracked in [#873](https://github.com/tavric-labs/mcp-runtime/issues/873).
- Platform API can record team creation and deletion revisions and their River
  jobs in the same PostgreSQL transaction for isolated development testing, and
  exposes internal `/internal/team-intents` read, per-team fencing, receipt,
  observer lease, and observation endpoints. Enable the journal with
  `PLATFORM_TEAM_INTENT_JOURNAL=true`.
- Runtime API provides opt-in durable team namespace reconciliation
  (`RUNTIME_TEAM_INTENT_WORKER=true` with `RUNTIME_TEAM_INTENT_QUEUE_DATABASE_URL`)
  and independent Kubernetes status observation (`RUNTIME_TEAM_INTENT_OBSERVER=true`)
  using ownership-checked namespace provisioning, monotonic fencing/leases, and
  live prerequisite drift detection. Both are disabled by default; synchronous
  team provisioning remains unchanged.
  [#873](https://github.com/tavric-labs/mcp-runtime/issues/873)
- Grafana single sign-on now works on k3s. Setup accepts k3s's embedded network policy
  controller as a supported enforcing provider (alongside Cilium) when every node's
  `k3s.io/node-args` shows it enabled and flannel in place, so an administrator signs in once
  through the platform and no longer needs a separate Grafana login. Nodes without the
  annotation, with `--disable-network-policy`, or with `--flannel-backend=none` stay on the
  admin-only path. This is configured intent, not a traffic test: run the network boundary
  check on the cluster first.
- Tenants can read their own server's container logs in Grafana: the **MCP Server** dashboard
  has a **Container logs** panel that sends one fixed query,
  `{namespace,app,server_uid}`, built and enforced by runtime-api (500 lines at most). Any
  other LogQL, and every Tempo query, is still rejected.
- `GET /api/v1/runtime/observability/traces` returns a server's recent traces, or one trace
  with `trace_id`, filtered to spans that carry that server's UID, so one caller's trace
  never shows another server's spans. The console does not render it yet.

### Changed

- **Operational:** the operator now sets `mcp.server.uid` in `OTEL_RESOURCE_ATTRIBUTES` on the
  server and gateway containers. This changes their pod specs, so every managed MCP server
  restarts once when the operator is updated; traces for a server are empty until its pod has
  restarted. Scoped installs must also refresh setup to apply the updated telemetry network
  policies (runtime-api to Tempo on TCP 3200); `update` refuses scoped policy changes until the
  migration is complete.

### Fixed

- Setup and cluster doctor no longer reject a Ready platform container solely
  for old lifetime restart counts. Recent repeated restarts, unknown recovery,
  crash loops, and failed rollouts still fail the operational smoke check
  ([#989](https://github.com/tavric-labs/mcp-runtime/issues/989)).
- Kind QA E2E now stops image preparation on the original build, metadata,
  architecture, or tag failure, and imports the verified bootstrap registry
  image into Kind before setup. This prevents misleading later push failures
  and registry image-pull errors during local verification
  ([#986](https://github.com/tavric-labs/mcp-runtime/issues/986)).
- Setup waits for the current registry rollout to finish before publishing
  platform images and fails if that rollout cannot complete. An available old
  replica no longer allows pushes to race its shutdown
  ([#992](https://github.com/tavric-labs/mcp-runtime/issues/992)).
- Reused Kind QA no longer deletes every `mcp-team-*` namespace or arbitrary
  Pending Pods while preparing diagnostics. Cleanup stays limited to its named
  fixtures, preserving unrelated teams and their data
  ([#994](https://github.com/tavric-labs/mcp-runtime/issues/994)).
- Operator reconciliation now records the reconciled `MCPServer` generation in condition
  `observedGeneration` instead of a concurrently bumped generation, fences bundled `mcp-auth`
  Deployment patches with optimistic locking so concurrent container edits fail with a conflict
  instead of being overwritten, and checks for existence before deleting disabled
  adapter-certificate resources to eliminate steady-state `DELETE` calls
  ([#902](https://github.com/tavric-labs/mcp-runtime/issues/902)).
- Opt-in durable intent workers now enforce their startup timeout during River
  initialization, including stalled PostgreSQL connections, while keeping
  successfully started workers running after the startup deadline expires.
  ([#984](https://github.com/tavric-labs/mcp-runtime/pull/984)).

## [0.22.0] - 2026-11-25

### Added

- Grants accept `primitiveRules` to allow or deny MCP resources (by URI), prompts (by name)
  and skills (by URI), with an exact or trailing-`*` pattern. The policy schema moves to `v8`
  when they are used, so an older gateway rejects the document rather than ignoring the rules.
  [#544](https://github.com/tavric-labs/mcp-runtime/issues/544)
- A gateway extension registry (Skills, Tasks, MCP Apps) that drives metric labels and is
  tested against the policy's gated methods, with tests that `ui://` resources follow
  resource rules, app-originated tool calls are authorized like any tool call, and
  extension capabilities and `_meta` reach the server unchanged
  ([#977](https://github.com/tavric-labs/mcp-runtime/issues/977)).
- `examples/example-mcp-app-python`: a sample MCP App (dashboard UI, an app-callable tool, a
  write tool the sample grant denies) plus a skill served as resources, with metadata, a
  grant using `primitiveRules`, a session and offline tests. Rendering in an external MCP
  Apps host is not verified yet.
- Server inventory records the protocol extensions a server advertises:
  `liveInventory.extensions` maps each identifier (for example
  `io.modelcontextprotocol/skills`) to its settings. The console does not show it yet.
- The sample serves the Skills methods (`skills/list`, `skills/get`,
  `resources/directory/read`) with manifest digests and declares the extension; its dashboard
  speaks the MCP Apps view protocol.
- `server validate --grant-file` checks `primitiveRules` (kind, pattern, decision,
  duplicates), using the same validation as admission and platform apply.

### Changed

- **Upgrade:** no fresh setup, data migration or restore is needed; apply it with
  `mcp-runtime update --to v0.22.0`. Before updating, list the agents and teams that read
  resources, prompts or skills and confirm each has an active grant on that server, because
  after the update a caller with no active matching grant is denied those reads
  (`access explain` covers tool calls only for now). Roll back with the previous release's
  `mcp-runtime update`; a policy that uses `primitiveRules` is rejected by an older gateway
  (schema `v8`), so remove the rules from a grant before rolling back.
- **Breaking:** the gateway now evaluates `resources/*`, `prompts/*`, `skills/*`,
  `subscriptions/listen`, `tasks/*` and `events/*` requests against grants and sessions. Previously any
  authenticated caller could read any resource or prompt a server exposed. Callers with no
  active matching grant now get `no_matching_grant` (or `missing_identity` / `session_*`).
  Existing grants without `primitiveRules` keep allowing every resource, prompt and skill,
  so grants only need editing to restrict them. Servers with header-delegated auth are
  unchanged.
- **Breaking:** `completion/complete` is authorized as reading the prompt or resource it
  completes, so it needs a matching grant and cannot reveal an item the grant denies.
- The gateway rejects a request whose `Mcp-Method` header, or `Mcp-Name` header on
  `tools/call`, `resources/read` and `prompts/get`, disagrees with the body, with
  `400 header_mismatch`. Clients that send neither header are unaffected.
- Request metrics label `resources/templates/list`, `resources/directory/read`, `skills/list`,
  `skills/get`, `server/discover`, `subscriptions/listen`, `tasks/*`, `events/*`, `notifications/cancelled`
  and `notifications/progress` instead of counting them as `other`.

## [0.21.0] - 2026-11-23

### Added

- Website product overview video with captions, a transcript, and playback controls on the homepage.

### Fixed

- Public-path uploads (`auth.publicPaths`, 0.20.0) were still cut off by the gateway's
  15s server read timeout, so large uploads failed with `504 upstream_timeout`. The
  per-route deadline now reaches the connection. Servers on 0.20.0 pick this up with
  `mcp-runtime update`.

## [0.20.0] - 2026-11-22

### Added

- `MCPServer` `spec.auth.publicPaths` (`.mcp` `auth.publicPaths`) lets a server
  declare narrow, bearer-less `POST` routes, for single-use signed upload URLs
  where the server authenticates by a secret in the path. The gateway bounds each
  route by body size and duration (replacing the 15s read and 30s upstream limits
  for it), makes no retries, strips credentials and the verified-identity header,
  and audits the request with the path secret redacted. Off by default; every
  other path keeps full authentication. Rendered policies using it require schema
  version `v7`. Roll out with `mcp-runtime update` (CRD, operator and gateway);
  no fresh setup or data reset is needed, and servers that do not declare it
  behave exactly as before. See
  [API reference](docs/api-reference.md).

### Fixed

- `mcp-runtime setup` retries the post-setup smoke gate for up to about a minute
  before failing, so a bundled mcp-auth-server rollout that is still settling no
  longer fails a healthy install (seen in Pre-release Regression staging E2E).
  A persistent fault still fails setup.

## [0.19.0] - 2026-11-20

Feature release: MCP servers can now declare the external hosts they must reach,
and a platform administrator approves that access. It also carries the changes
prepared as 0.18.1, which was never tagged or released: explicit adapter session
trust, retirement of issued server TLS credentials, shared production-audit
tooling and the Go 1.27.4 security update.

Deploy existing installs with `mcp-runtime update`; it applies the new
`MCPServer` `spec.egress` field in the CRD and rolls the operator and gateway
images. No fresh setup, data reset or backup-and-restore is required. Servers
that do not declare `spec.egress` behave exactly as before and stay under the
default-deny egress policy. A server that needs an external API (for example
`youtube` calling Google) must declare its hosts, and an administrator must
approve them before the operator opens egress; see
[external egress](docs/publish-mcp-server.md#external-egress-for-mcp-servers).
Restart adapters with an explicit `--requested-trust medium` or
`--requested-trust high` when their tools require it; grant ceilings still
apply. The operator adds lifecycle ownership to existing issued per-server TLS
Secrets during reconciliation. Credentials already orphaned before this release
require separately reviewed ownership-verified cleanup. Verify login, server
deployment, adapter enrollment, an allowed and a denied tool call, and audit
after updating. Production deployment remains a separate operation.

### Added

- Easier grants for OAuth logins ([#956](https://github.com/tavric-labs/mcp-runtime/issues/956)).
  `access explain --token-file` and `--token-env` read only the `sub` claim of a
  token to show which identity a client presents, and
  `access grant init --subject-from-token-file` writes a grant for it. A
  `no_matching_grant` denial now logs a `gateway.no_matching_grant` line with the
  identity the gateway matched and the grants it considered. The HTTP response
  is unchanged. An older CLI that cannot read the platform policy schema now says
  to install the matching CLI release instead of failing with a bare schema error.
- External egress for MCP servers. `MCPServer` gains `spec.egress` with `hosts`
  (DNS names, no wildcards or IP literals) and `ports` (TCP, default `443`). The
  operator applies it only after an administrator approves it with
  `mcp-runtime server egress approve <name>` (the `mcpruntime.org/egress-approved`
  annotation); `server egress revoke` removes the approval. Approved egress
  becomes one owned `<server>-external-egress` NetworkPolicy that allows the
  declared ports to public addresses only, excluding private, loopback,
  link-local and cluster ranges. The `ExternalEgressReady` condition reports
  `Applied`, `PendingApproval`, `InvalidEgress` or `NotRequested`. Declare hosts in
  the `.mcp` metadata or with `server init --egress-host` and `--egress-port`;
  `server get` shows the declared hosts and approval. Approval currently needs
  `--use-kube`, and it is revoked when the declared hosts or ports change. Kubernetes NetworkPolicy
  cannot match hostnames, so this release enforces ports and public destinations
  and records the declared hosts for review; hostname enforcement is left for a
  follow-up ([#957](https://github.com/tavric-labs/mcp-runtime/issues/957)).
- Shared development audit tooling and a bounded prod-audit MCP fixture verify
  deployed release images, rollouts, auth metadata, governed tool results,
  synthetic writes, policy denial, session revocation and cleanup ([#938](https://github.com/tavric-labs/mcp-runtime/pull/938)).

### Changed

- Hosted post-deployment acceptance uses audit code pinned to the workflow
  revision, reuses prod-audit, and publishes a structured report. LinkedIn and
  Cully remain real services and receive no synthetic audit calls ([#938](https://github.com/tavric-labs/mcp-runtime/pull/938)).
- Update ClickHouse, OpenAPI, AWS SDK and Go support dependencies across the root
  and service modules; synchronize service module graphs so builds remain
  reproducible after root dependency updates ([#948](https://github.com/tavric-labs/mcp-runtime/pull/948), [#949](https://github.com/tavric-labs/mcp-runtime/pull/949), [#950](https://github.com/tavric-labs/mcp-runtime/pull/950), [#951](https://github.com/tavric-labs/mcp-runtime/pull/951)).
- Documentation: a new troubleshooting section in
  [teams and access](docs/teams-and-access.md#troubleshooting-no_matching_grant-for-oauth-logins)
  explains that a grant's `humanID` must equal the OAuth token's `sub`, why a
  platform user ID can pass `access explain` and still return `no_matching_grant`
  to an mcp-auth login, and that `access explain` needs a CLI that matches the
  platform's policy schema ([#956](https://github.com/tavric-labs/mcp-runtime/issues/956)).

### Fixed

- The production audit waits, within its existing 90 second bounded wait, when
  the gateway reports `no_matching_grant` for a grant created moments earlier, as
  it already did for `tool_not_granted` and `policy_unavailable`. A grant that
  never appears, expired or revoked sessions, `trust_too_low` and `tool_denied`
  still fail immediately. This removes a false failure of the hosted
  post-deployment check ([#955](https://github.com/tavric-labs/mcp-runtime/pull/955)).
- `adapter enroll` and enrolling `adapter proxy` commands forward explicit
  `--requested-trust low|medium|high` consent, including the environment default
  and renewal. Sessions retain a low default and platform-enforced grant ceilings
  ([#933](https://github.com/tavric-labs/mcp-runtime/pull/933)).
- Generated gateway and ingress-client TLS Secrets follow their MCPServer's
  lifecycle, removing issued private keys during retirement. Reconciliation
  preserves certificate material, cert-manager ownership, user-provided
  credentials and credentials belonging to another server ([#932](https://github.com/tavric-labs/mcp-runtime/pull/932)).
- Staging E2E transfers the matching Linux Go toolchain and verified public
  module archives from its GitHub runner, allowing dependency-aware image-cache
  lookup when the disposable VM cannot download module ZIPs. The bundle is
  validated before use, scoped to the run and removed during teardown. Cold
  Docker builds still require module access; all release acceptance checks
  remain required ([#954](https://github.com/tavric-labs/mcp-runtime/pull/954)).
- Staging E2E derives its content-hash image-cache namespace from the workflow
  repository owner, matching Kind after the organization move. Manual runs
  default to `tavric-labs`, while explicit cache-prefix overrides and cache
  disablement remain supported ([#954](https://github.com/tavric-labs/mcp-runtime/pull/954)).

### Security

- Build the CLI, platform components, developer tooling and Go examples with Go
  1.27.4. This fixes CVE-2026-97054 (GO-2026-6859), a `net/http` race that can
  panic an HTTP/1 server using request-body limits with concurrent
  response-header writes. Module declarations, builder images, embedded plugin
  modules and CI tool builds use the same Go baseline. Deploy the rebuilt
  release images and CLI through the normal update path ([Go advisory](https://pkg.go.dev/vuln/GO-2026-6859), [#954](https://github.com/tavric-labs/mcp-runtime/pull/954)).

### Security

- Build the CLI, platform components, developer tooling and Go examples with Go 1.27.4. This fixes CVE-2026-97054 (GO-2026-6859), a `net/http` race that can panic an HTTP/1 server using request-body limits with concurrent response-header writes. Module declarations, builder images, embedded plugin modules and CI tool builds use the same Go baseline. Deploy the rebuilt release images and CLI through the normal update path; no fresh setup or data reset is required. ([Go advisory](https://pkg.go.dev/vuln/GO-2026-6859), [#954](https://github.com/tavric-labs/mcp-runtime/pull/954))

## [0.18.0] - 2026-11-12

Breaking `0.x` release: the `public` publish scope and the `mcp-servers-public`
namespace are removed (`--platform-mode public` stays as the hosted profile),
and the legacy `mcp-servers` base namespace is retired. Servers now default to
`mcp-servers-org`, the operator trust bundle `mcp-adapter-client-ca` lives in
`mcp-platform` (set `MCP_DEFAULT_INGRESS_TLS_SECRET_NAMESPACE=mcp-platform`),
the doctor checks are renamed, and the namespace and principal APIs no longer
return `is_shared` or `sharedCatalogNamespace` (principals' `allowedNamespaces`
no longer includes the legacy namespace).

Existing installs, including the live preview, deploy with `mcp-runtime update`
and then follow the trust bundle migration in the
[base namespace retirement note](hack/deploy/reference/base-namespace-retirement.md):
create the new bundle in `mcp-platform`, verify, then clean up. No fresh setup,
backup-and-restore or data reset is required. Once the migration is verified, the
operator can delete the empty `mcp-servers-public` and `mcp-servers` namespaces.
Redeploy any server in the public catalog with `--scope org` first. For a rebuilt
platform, the existing backup, fresh setup and restore procedure applies. Verify
sign-in, server deployment, an allowed and a denied tool call, and audit after
updating.

### Removed

- Breaking: the `public` publish scope and the anonymous catalog are removed; publish scopes are now `tenant` and `org`. `--scope public` (and `scope: public` in `.mcp` metadata or the API) is rejected with an error listing `tenant` and `org`. The `public` registry alias, the anonymous `/api/public/v1` UI proxy, the signed-out catalog preview in the console, the `public` filter in the Requests view and the `PLATFORM_PUBLIC_NAMESPACE(S)` settings are gone. Setup and update no longer create or manage `mcp-servers-public`, and the bundled Traefik manifests no longer watch it. An existing `mcp-servers-public` namespace is left in place, unmanaged: once it holds no servers, the operator can delete it. The `--platform-mode public` profile is kept as the hosted, internet-facing profile with the same catalogs and scopes as `org`. No fresh setup or data reset is required; this applies to the hosted reference platform through `mcp-runtime update`, and a server deployed to the public catalog must be redeployed with `--scope org` first.

### Changed

- The legacy `mcp-servers` base namespace is retired and the platform no longer creates, defaults to or depends on it. Observable changes: omitted namespaces (`server`/`access` CLI `--namespace` defaults and their help text, blueprint and access-resource defaults) now resolve to `mcp-servers-org`; the doctor checks the organization catalog namespace and launches its smoke pods there, so the checks `mcp-servers DNS/network`, `mcp-servers imagePullSecrets` and `mcp-servers image pull smoke` are now `server namespace DNS/network`, `server namespace imagePullSecrets` and `server namespace image pull smoke`; setup, `cluster init` and the Traefik manifests no longer create `mcp-servers`, its operator RoleBindings or its `traefik-watch` Role, and Traefik no longer watches it; the release wiring no longer declares the two `mcp-servers` RoleBindings; the namespace and principal APIs no longer return `is_shared` or `sharedCatalogNamespace` and principals no longer get the legacy namespace in `allowedNamespaces`; the org catalog namespace name is now reserved for team namespaces. The operator trust bundle `mcp-adapter-client-ca` belongs in `mcp-platform`: set `MCP_DEFAULT_INGRESS_TLS_SECRET_NAMESPACE=mcp-platform` (docs, Kind QA and staging defaults now do). The live preview follows the [base namespace retirement note](hack/deploy/reference/base-namespace-retirement.md): create the new bundle, verify, then delete the old namespace.
- The bundled MCP Auth default image now lives in one file, `config/release/mcp-auth/Dockerfile`, which Dependabot bumps. The default moves from 0.9.0 to 0.9.1 (the release production runs: it fixes the client metadata document fetch for hosts that publish IPv6, and caches fetched documents); the flags are unchanged and it is never `latest`; the setup help, docs and deployment profile no longer repeat the version ([maintainer guide](docs/contributor/mcp-auth-pin.md)). No fresh setup is required.

### Fixed

- Retiring a server (`DELETE /api/v1/runtime/servers/{namespace}/{name}`) re-reads and retries when the operator updates the server while the retirement marker is written, instead of returning `500 failed to mark server retirement`; other marker failures are now logged.

## [0.17.0] - 2026-11-10

Breaking `0.x` release: the MCP Auth apply commands now refuse to leave a login
method without its connector, and setup keeps the connectors that gateway and
resource logins own. The bundled MCP Auth default is now 0.9.0, which disables
an invalid login method instead of crashing at startup. This release also adds an
article on how connectors plug into MCP Auth, updates test infrastructure and
bumps dependencies. The 0.16.1 fixes
(`update` provisions the JWT keys and wires their env) are unchanged.

Deploy with `mcp-runtime update` and, for the hosted deploy workflow, the
`mcp_auth_version` input. No fresh setup, backup-and-restore or data reset is
required: existing installs keep their current MCP Auth image until you update
it, and platform data, API keys, OIDC identities and sessions are unaffected.
Users sign in again only if they have not already done so since 0.16.1. For a
rebuilt platform, the existing backup, fresh setup and restore procedure
applies. Verify sign-in, an allowed and a denied tool call, and audit after
updating.

### Changed

- **Behavior change:** `cluster mcp-auth resource apply`, `gateway apply` and `cluster mcp-auth connector apply` now compute the final connectors and login methods first and refuse, naming the method and the missing connector and writing nothing (also under `--dry-run`), when a login method would name a connector the connectors ConfigMap does not define. Before, such an apply succeeded and the next MCP Auth pod exited at startup (seen on the reference platform after a connectors ConfigMap lost `gateway-login-*`). `connector apply` refuses only a change that newly leaves a method dangling, so it and `gateway apply` still repair the state; no setup change is needed.
- The bundled MCP Auth default image is now `docker.io/princekrroshan01/mcp-auth-server:0.9.0` (it was 0.8.0). Fresh `setup --with-mcp-auth-server` installs get 0.9.0, which disables a login method that is invalid instead of exiting at startup. Existing installs keep their current image until you run `mcp-runtime update --only mcp-auth` with a component manifest selecting 0.9.0, or pass the hosted deploy's `mcp_auth_version` input. No fresh setup is required.

### Fixed

- `setup` no longer drops the `gateway-login-*` and `resource-login-*` entries from the live `mcp-auth-connectors` ConfigMap when it re-renders the main connector (the same entries `cluster mcp-auth connector apply` already kept). A re-run used to remove a connector that a login method in the wiring ConfigMap still named, and the next MCP Auth pod exited at startup. A fresh install is unchanged. If a platform already lost an entry, restore it with `gateway apply` or `connector apply`.
- Staging E2E now stops stale k3s containerd shims (and unmounts leftover k3s mounts) after uninstalling k3s and before installing it, and a new `disk-guard` stage prunes suite-owned garbage and fails fast when the VM has under 15 GiB free or is over 80% used. A shim left running by one cell's uninstall made the next cell's k3s service fail to start, and a nearly full disk caused kubelet DiskPressure evictions. Docker containers and images used by other workloads on the VM are never touched. Contributors see the new stage and a richer `diagnostics/vm-resources.txt`; no setup change is needed.

## [0.16.1] - 2026-11-08

Patch release that fixes the failed 0.16.0 production update. `mcp-runtime update`
now provisions the platform token key pair and wires the `JWT_SIGNING_KEY` and
`JWT_VERIFY_KEY` env from Secrets before it rolls platform services (#913 and
#914). Do not deploy 0.16.0 with `update`; use 0.16.1. Update now writes the two
JWT keys into Secrets and rewrites the Deployment env wiring. Users sign in again
after the token cutover; API keys, OIDC identities and sessions are unaffected.

### Changed

- **Behavior change:** `mcp-runtime update` now applies `secretKeyRef` env and env removal that a release declares in `config/release/wiring.yaml` (`secretEnv`, `removeEnv`), not only literal env. The release declares `JWT_SIGNING_KEY` for platform-api and `JWT_VERIFY_KEY` for runtime-api and analytics-api (each from the service's own credentials Secret, matching `k8s/`) and retires the `JWT_SECRET` env on all three. A failed rollout restores the previous env, including `JWT_SECRET`, and the printed recovery commands cover the new env. Other env is untouched, `--dry-run` reports the drift, and the key Secrets are provisioned before any of these Deployments roll.

### Fixed

- `mcp-runtime update` now wires the platform token key env before it rolls platform services. The 0.16.0 update patched only images and literal env, so a platform whose Deployments still carried `JWT_SECRET` had platform-api crash-loop with `JWT_SIGNING_KEY is required` (and runtime-api and analytics-api with `JWT_VERIFY_KEY is required`) and the update rolled back. A platform whose update was rolled back needs only a rerun of update with a CLI and release manifest that include this wiring; no fresh setup is required. See [platform token keys](hack/deploy/reference/platform-token-keys.md).

- `mcp-runtime update` now provisions the platform token key pair itself before it rolls platform-api, runtime-api or analytics-api. The 0.16.0 notes said update would generate the ES256 pair, but only `setup` did, so updating a platform that held just the old `JWT_SECRET` left platform-api crash-looping on a missing `JWT_SIGNING_KEY` and the update rolled back. Update keeps an existing pair, generates a signing key when none exists, adds its public key to the verification set, writes `JWT_SIGNING_KEY` only to platform-api's Secret and `JWT_VERIFY_KEY` to the platform-api, runtime-api and analytics-api Secrets, and never removes existing verification keys or the legacy `JWT_SECRET`. A signing key it cannot parse stops the update before any change, and `--dry-run` reports the provisioning without writing. platform-api now rolls after runtime-api and analytics-api so every verifier trusts the key first. This is the one place update writes Secrets. A platform whose 0.16.0 update was rolled back needs only a rerun of update from the release containing this fix; no fresh setup is required. See [platform token keys](hack/deploy/reference/platform-token-keys.md).

- `mcp-runtime setup` no longer aborts with `create scoped registry pull credential: HTTP 502` when the ingress is still swapping platform-api endpoints right after the registry-auth rollout. Before it issues the namespace pull credentials, setup now waits until the registry administration preflight answers correctly three times in a row, riding through HTTP 502, 503 and 504 and connection errors for up to 60 seconds and logging why it waits. Credential creation itself is still attempted once per namespace, so a failure cannot leave duplicate credentials; 401, 403 and 404 still fail immediately. No fresh setup is required; rerunning setup is safe.

## [0.16.0] - 2026-11-07

Breaking `0.x` release: platform tokens move to ES256 with a platform-api-only
private key, and the MCP Auth connector command moves under `cluster mcp-auth`.
Deploy with `mcp-runtime update`. Users sign in again after the update because
earlier login tokens stop verifying; API keys, OIDC identities and sessions are
unaffected. No database reset or fresh setup is required when updating from
0.15.0. Before updating, back up the platform credentials Secret; after the
update it also holds the new token private key (see
[platform token keys](hack/deploy/reference/platform-token-keys.md)). Recovery
on a rebuilt platform is the existing backup, fresh setup and restore procedure
with that Secret restored. Verify login, an allowed and a denied tool call, and
audit after updating.

### Added

- `mcp-runtime cluster mcp-auth resource apply` wires an OAuth MCP server's own provider login, resource client and connector into an installed MCP Auth from a YAML or JSON file kept with the server, so a server can exchange a person's MCP token for their upstream provider token without a second auth server. It validates before writing, supports `--dry-run`, keeps entries it does not own (including the credential gateway's), and only checks that the connector secret key exists. Re-applying the credential gateway now preserves these resource entries. Needs MCP Auth 0.8.0 or later for login `downstream_token` support ([mcp-auth#39](https://github.com/tavric-labs/mcp-auth/pull/39)); see [Give one resource its own provider login and token](docs/mcp-oauth.md#give-one-resource-its-own-provider-login-and-token). No fresh setup is required.

### Fixed

- `setup --test-mode --with-mcp-auth-server` no longer stops at the `mcp-auth-server` step on a real cluster. The Ingress host (and TLS host) is now the issuer's hostname without its port, `localhost` and not `localhost:18080`, because Kubernetes rejects a port in an Ingress host. No fresh setup is required.
- `setup --test-mode --with-mcp-auth-server` no longer creates the unused `mcp-auth-server-data` PersistentVolumeClaim. Test mode keeps MCP Auth's state in memory and mounts an `emptyDir`, so the claim stayed Pending and made setup's own PVC verification fail. Production still creates it for the SQLite store. A claim left by an earlier test-mode setup can be deleted.

### Security

- **Breaking:** platform tokens are signed with ES256 and only platform-api holds the private key (`JWT_SIGNING_KEY`). runtime-api and analytics-api receive only public keys (`JWT_VERIFY_KEY`), pin the algorithm and select the key by `kid`, so a compromised backend can no longer mint platform or service tokens. The shared HS256 `JWT_SECRET` and its code path are removed. Setup generates the key pair, keeps an existing one, and delivers the private key to platform-api alone ([#903](https://github.com/tavric-labs/mcp-runtime/issues/903), AUTH-02).
- **Upgrade (breaking, fresh login required):** deploy with `mcp-runtime update`. Existing login tokens stop verifying, so users sign in again; API keys, OIDC identities and sessions are unaffected. Back up the new private key with the platform credentials Secret. Steps and rotation: [platform token keys](hack/deploy/reference/platform-token-keys.md).
- Registry push authorizes the target and scope before the image archive is written to disk, so a caller who cannot publish to the requested repository gets a `403` without making the runtime API spool up to 512 MiB. Concurrent uploads are capped by `MCP_REGISTRY_PUSH_MAX_CONCURRENT` (default 4); extra pushes receive `429` and can be retried. The runtime API upload volume now has a 2Gi size limit and a 3Gi ephemeral-storage limit so concurrent pushes cannot cause node disk pressure. No fresh setup is required; `mcp-runtime update` rolls the new limits.

### Changed

- The bundled MCP Auth image default is now `docker.io/princekrroshan01/mcp-auth-server:0.8.0` (was 0.7.1) for new `setup --with-mcp-auth-server` installs. Existing installs keep their image until updated with `mcp-runtime update --only mcp-auth` and a component manifest selecting 0.8.0. No fresh setup is required.
- **Breaking:** `mcp-runtime cluster mcp-auth-connector apply` is now `mcp-runtime cluster mcp-auth connector apply`, grouped with the new `mcp-runtime cluster mcp-auth resource apply`. Only the command name changes; its flags and behavior are the same, and the old name is removed. Update scripts and runbooks that call it. Updating the main connector now also keeps the connectors the resource command owns (`resource-login-*`), as it already kept the credential gateway's.
- `setup --test-mode` no longer needs hand-written NetworkPolicies for a server that calls an external API or reaches MCP Auth in-cluster. In test mode only, the namespace default-deny policy gains an allow-all egress rule (`MCP_POD_EGRESS_ALLOW_ALL`, set by setup and never otherwise) and an extra MCP Auth policy accepts port 8080 from any namespace. Normal installs keep default-deny egress and the ingress-controller-only MCP Auth policy. Rerun `setup --test-mode` to apply it to existing namespaces.
- SPIFFE session identities are built and parsed with go-spiffe's `spiffeid` package instead of hand-written URI handling, and a new [SPIFFE agent identity](docs/spiffe-agent-identity.md) page explains the issuance and verification flow. Identity validation is now strict: session namespaces and names may use only letters, digits, `.`, `-` and `_` (Kubernetes namespace names and platform session names already do), and the trust domain must be lowercase. Names outside that set are refused at certificate issuance instead of being percent-escaped, URI SANs that are not valid SPIFFE IDs are ignored, and the gateway rejects them as `invalid_spiffe_identity`. `identity.SessionSPIFFEID` now returns an error. The gateway's trusted-ingress pin (`TRUSTED_PROXY_SPIFFE_ID`) is compared as a parsed SPIFFE ID against a certificate that has exactly one URI SAN (go-spiffe's `x509svid` rules, in the new `pkg/spiffecert`). A pin that is not a valid SPIFFE ID, or an ingress certificate with extra URI SANs, now matches nothing (fail closed); the operator-issued ingress certificate and pin are valid. The operator builds that pin with `spiffeid.FromSegments`; an invalid `MCP_TRUST_DOMAIN`, ingress namespace or service account now fails the MCPServer reconcile with an error instead of producing a malformed pin or running the gateway without one. No setup or data migration is needed; an installed `MCP_TRUST_DOMAIN` must already be lowercase.

## [0.15.0] - 2026-11-01

Breaking `0.x` release: sessions use the platform Postgres store exclusively;
the `MCPAgentSession` Kubernetes CRD is removed. Deploy with `mcp-runtime update`,
then verify session access before deliberately removing an installed obsolete
CRD. No database reset or fresh setup is required when updating from 0.14.2.

### Changed

- Release publication now requires complete Pre-release Regression evidence for the exact source commit before creating the tag or publishing assets. Regression includes full org/public Kind runs with single/multiple replica profiles, serialized org/public staging with MCP Auth enabled/disabled, protocol/JSON/SSE and auth/session combinations, disposable Postgres service tests, browser checks, plugin tests, all-platform-image security scans and macOS preview packaging. Missing or skipped required jobs block publication; see [the release gate](docs/contributor/release-gate.md) ([#884](https://github.com/tavric-labs/mcp-runtime/pull/884)).
- Disposable OAuth staging runs provision their own persistent signing-key fixture and verify discovery at the configured issuer path, using the connector's upstream issuer for provider checks.

### Fixed

- Bundled OAuth setup defaults to MCP Auth 0.7.1, which starts with the operator's explicitly empty audience allowlist before the first OAuth server and after the last one is removed. Discovery and readiness stay available while unregistered authorization and token requests remain denied; HTTPS, persistent signing-key and storage requirements remain enforced. Existing installs select the MCP Auth image separately with `mcp-runtime update --only mcp-auth`; preserve connector configuration, SQLite data, signing keys and TLS certificates ([#886](https://github.com/tavric-labs/mcp-runtime/issues/886), [MCP Auth #38](https://github.com/tavric-labs/mcp-auth/pull/38)).
- Password-based staging browser acceptance stubs the exact optional Google Identity SDK script and records that boundary, so a configured Google client no longer blocks the workspace role suite. External asset checks inspect all request headers, including cookies, and continue rejecting credential-bearing requests; this suite does not validate Google sign-in ([#892](https://github.com/tavric-labs/mcp-runtime/issues/892)).
- Gateway session synchronization fences in-flight refreshes and lookups after an identity rejection or cursor reset. Delayed responses can no longer restore invalidated authority, renew its freshness or apply changes to a cleared cache; a new server-scoped snapshot is required ([#888](https://github.com/tavric-labs/mcp-runtime/pull/888)).
- Release verification accepts GitHub workflow paths qualified with `@<ref>` while still requiring the exact Pre-release Regression workflow, source commit, repository and successful required jobs. Valid qualified paths no longer block publication; unexpected workflows and malformed paths remain rejected ([#887](https://github.com/tavric-labs/mcp-runtime/pull/887)).
- Internal API-key resolvers cap negative authentication caches at 1,024 entries, evict least-recently-used misses and reclaim expired entries without background workers. Distinct invalid keys can no longer grow the cache indefinitely; successful authentication still revalidates on every call so key revocation remains immediate ([#889](https://github.com/tavric-labs/mcp-runtime/pull/889)).
- The credential gateway forwards `Mcp-Method`, `Mcp-Name` and `Mcp-Param-*` request headers to upstream MCP servers alongside the protocol version. It preserves stored-credential injection and session binding while continuing to strip caller credentials, identity headers and hop-by-hop metadata ([#890](https://github.com/tavric-labs/mcp-runtime/pull/890)).

### Removed

- Remove the `MCPAgentSession` Kubernetes CRD, admission webhook, session RBAC and Kubernetes persistence path. Sessions live in Postgres and synchronize to gateway memory; `MCPServer` and `MCPAccessGrant` remain CRDs. Admin session YAML is a platform API input. Session operations require the platform backend, and server session metadata defaults to the platform store. See [session storage](docs/contributor/gateway-session-sync.md#session-storage) ([#882](https://github.com/tavric-labs/mcp-runtime/pull/882)).
- **Upgrade (breaking, new minor):** deploy with `mcp-runtime update`. It stops delivering the session webhook and RBAC but does not prune an installed `mcpagentsessions.mcpruntime.org` CRD. After verifying session list/get and an allowed and a denied tool call, delete that inactive definition as a deliberate cleanup; platform sessions in Postgres are unaffected and old CR objects must not be restored as sessions. Snapshot first. Steps: [session CRD removal](hack/deploy/reference/session-crd-removal.md).

## [0.14.2] - 2026-10-29

### Fixed

- `setup --env-file` accepts the shell `unset NAME` lines that deployment profiles use so they can also be sourced. Previously the file failed to parse (`unexpected character "\n" in variable name`). An `unset` drops only the file's own value; a variable already set in the environment is never cleared.
- The reference-deployment `setup` command no longer shows `--provided-tls-secrets` (which conflicts with an issuer-based install such as the reference platform) and now includes the strict-production `--mtls-cluster-issuer`, MCP Auth image and connector-secret requirements that made earlier runs stop at validation.

## [0.14.1] - 2026-10-29

### Fixed

- **Correction to 0.14.0:** its upgrade note said `mcp-runtime update` alone was enough. An install that predates the split API routes must first run `mcp-runtime setup` from the release with the installation's original TLS, host, storage and MCP Auth options; until then `update` stops with `token audience setup migration required` and changes nothing (found when the hosted production deploy was refused). Run setup from 0.14.1 or later, then `update`. Setup needs no data restore; users sign in again afterwards.
- `cluster doctor` and `setup` no longer misread a k3s cluster as generic when the API answers slowly. Distribution detection now allows each node lookup 10 seconds and retries once when `kubectl` fails. A 2-second limit made the hosted production deploy (v0.14.0, from a remote runner) fail its preflight looking for a repo-managed Traefik that k3s does not have. No setup change is needed.

## [0.14.0] - 2026-10-28

Breaking `0.x` release: deploy with `mcp-runtime update` (no fresh setup or restore). *This was incorrect; see the correction under 0.14.1.* Existing user API keys stop working and each user creates a new one; the admin console's `#/admin/analytics` page is now `#/admin/requests`.

### Added

- The **Usage analytics** admin page is now **Requests** (Administration → Platform) with three expandable sections: Summary (the usage analytics), Recent requests, and Gateway decisions. Recent requests lists tool calls and CLI, console and API actions together, newest first, each with its trace id. The old `#/admin/analytics` URL no longer exists. Selecting an id narrows both sources to that trace. The Operations audit trail also gets a **Trace** column and detail field whose link opens the trace in Grafana Tempo. platform-api's audit trail now records the W3C trace id of every new entry (`audit_logs.trace_id`, added on startup), and `GET /admin/operations`, `GET /api/v1/admin/audit` and the internal operations snapshot accept `trace_id`. Audit entries written before this release have no trace id and show a dash. Each CLI command now starts its own trace and sends it on platform API calls (including `auth login`), so its audit entries and server spans share one trace id; `--debug` prints it as `trace_id=…`, and setting `OTEL_EXPORTER_OTLP_ENDPOINT` also exports the CLI's root span. No setup change is needed beyond `mcp-runtime update`.
- Postgres queries in platform-api and the console's session store, and outbound HTTP calls from the console, ingest, analytics-api, runtime-api and the gateway's credential, session-sync and probe paths, now appear as child spans of the request trace and propagate `traceparent`. Spans record the operation and database system only, never SQL text, arguments or credentials. No setup change is needed; `mcp-runtime update` rolls out the new images. The operator and CLI are not yet traced.
- Every API response now carries an `X-Request-Id` header. A well-formed id sent by the caller is kept; otherwise one is generated. Audit rows and service access logs record the same id, so entries that used to have an empty `request_id` now carry one. The API reference documents the id, JSON naming and error conventions, and platform-api's `openapi.yaml` describes the user API key routes.

### Changed

- **Breaking:** `POST /api/v1/user/api-keys` now returns `201 Created` (it returned `200`), like every other create. The `POST …/{id}/revoke` forms for user API keys and registry credentials are removed; revoke with `DELETE …/{id}` only. The unmounted duplicate registry-credential handlers in `identity` are gone. platform-api's `openapi.yaml` now describes every public route, and its Role no longer grants Secret creation. No fresh setup is required, but clients that checked for `200` on key creation or called `POST …/revoke` must change.
- **Breaking:** user API keys are now stored, hashed, in platform-api's Postgres database, and platform-api serves `/api/v1/user/api-keys`. They used to live in a Kubernetes Secret (`mcp-user-api-keys`) behind runtime-api, which platform-api queried over the network to authenticate a key, so the two services called each other on the auth path. Keys created before this release do not work after it: each user must create a new key (**Create key** in the console or `POST /api/v1/user/api-keys`). Operators may delete the orphaned `mcp-user-api-keys` Secret. Response bodies are unchanged. runtime-api loses its key store, its `/internal/auth/resolve` route and the Secret RBAC rule; platform-api loses `RUNTIME_CONTROL_URL`. The ingress route and the console's session proxy point at platform-api, so setup or `mcp-runtime update` must roll out the manifests together with the service images.
- runtime-api and analytics-api no longer call platform-api to re-read the account on every request. Platform-api's token exchange already refreshes the account and memberships immediately before it mints the 60-second, single-audience token, so the services verify that token locally. A deactivated account or changed membership takes effect at the next exchange, and an already minted token stays valid for at most 60 seconds. User API keys are still checked by platform-api on every call, so a revoked key fails at once. No setup or data change is required.
- QA E2E failures now upload redacted, size-capped logs from every pod in the platform namespaces (`pod-logs/<namespace>/<pod>.log`, plus `<pod>.previous.log` for restarted containers in the run artifact), so a 5xx such as `query_failed` or a crash loop carries its backend error. Collection is bounded to 30 pods per namespace and 150 seconds. No deployment or fresh-setup change is required.

### Fixed

- The MCP gateway now rejects an adapter-certificate session whose static policy binding carries a malformed `expires_at` with `401 session_expired`, as the policy evaluator already did. Previously the authentication stage treated it as non-expiring, so non-tool traffic was authenticated with such a session; tool calls were already denied. Well-formed, blank and absent expiries are unchanged ([#861](https://github.com/tavric-labs/mcp-runtime/issues/861)).

## [0.13.1] - 2026-10-26

Console, Grafana sign-in, credential connector and service-image security fixes.
Existing installations must set `preserveLocationHeader: true` on the active
Traefik `platform-admin-auth` middleware before rolling the UI. No database
reset or MCP Auth release is required.

### Security

- Service images (analytics-api, doctor-smoke, ingest, mcp-gateway, platform-api, processor, runtime-api, ui) now run on `distroless/static-debian12` instead of `base-debian12`. The services are statically linked, so the image no longer carries `libssl3` (CVE-2026-84782).
- The console's one-click client install links and prompts (Claude Code, Codex, Cursor, VS Code) are rebuilt from the published HTTP `url` and string `headers` only. A server-published entry can no longer carry a `command`, `args` or `env` into an install action.

### Fixed

- Opening Grafana while signed out now guides browsers through platform administrator sign-in and returns them to the requested Grafana page, preserving trace links. The form explains the separate platform and Grafana credentials; denied API requests still return JSON 401. Existing installs must also set `preserveLocationHeader: true` on the active Traefik `platform-admin-auth` middleware before the UI rollout; image-only updates do not reconcile an external controller's ConfigMap ([#862](https://github.com/tavric-labs/mcp-runtime/issues/862)).

- The console exposes **Create agent identity** from the all-team Agents directory, with an explicit owning-team selector for administrators and team owners. Platform overview now includes component health, Grafana and confirmed maintenance actions in one page, with clearer resource totals, deployment issues, audit activity and responsive status colors ([#859](https://github.com/tavric-labs/mcp-runtime/pull/859)).

- My workspace groups each team with its agents, agent details provide shareable connection/activity/certificate tabs, and Usage analytics prioritizes traffic and policy outcomes with expandable advanced filters and clearer request groups. Access control separates record actions from status, labels subject identities, guides empty directories and distinguishes inactive from unavailable counts. Shared form, table and section spacing is more readable on desktop and mobile ([#859](https://github.com/tavric-labs/mcp-runtime/pull/859)).
- `cluster mcp-auth-connector apply` keeps `gateway-login-*` connectors that the supplied file does not mention. The hosted release deploy merges those entries before refreshing Keycloak, so an mcp-auth image rollout no longer removes the credential gateway's resource login and exits.
- Release regression checks follow the current console's team regions, scope disclosures and platform metrics while retaining role/count and partial-failure assertions. The concurrent sign-in test fixture uses an atomic call counter to eliminate its intermittent data race.

### Changed

- Dependency maintenance updates `kin-openapi` to 0.152.0, AWS SDK configuration and Secrets Manager modules to 1.33.10 and 1.50.6, and the pinned `docker/login-action` to 4.7.0. Service module files stay aligned with the root OpenAPI dependency so image builds remain reproducible ([#865](https://github.com/tavric-labs/mcp-runtime/pull/865), [#866](https://github.com/tavric-labs/mcp-runtime/pull/866), [#867](https://github.com/tavric-labs/mcp-runtime/pull/867)).

### Changed

- Shared Go authentication helpers now live in `pkg/identity`; policy defaults, platform defaults and route defaults live with their owning packages. Source consumers must update imports from `credentialheaders`, `oauthresource`, `mcpdefaults` and `serviceutil`. Shared environment, HTTP primitives, TLS, HTTP tracing, service telemetry and Kafka tracing now have explicit owners; the gateway and authentication helpers no longer pull Kafka through shared utilities. Gateway audit records and authentication behavior are unchanged ([#860](https://github.com/tavric-labs/mcp-runtime/pull/860)).

## [0.13.0] - 2026-10-24

Optional credential gateway for header-mode servers. `mcp-runtime update` applies the new MCPServer field with this release. Resource logins need mcp-auth 0.7.0, rolled separately with `mcp-runtime update --only mcp-auth`. No database reset or fresh setup is required. Submitted headers stay in the gateway's memory on one replica, and those sessions are not platform users.

### Added

- `auth.credentialGateway` for header-mode servers (`validationPath`, optional `secretHeaders`) and `gateway apply`, which derives gateway services from pushed servers so a client needs only the server URL. The credential gateway is one shared workload of the existing `mcp-gateway` image (`MCP_GATEWAY_MODE=credential`) next to MCP Auth, with no new image; MCP Auth sends the browser to its sign-in page for the resource, so header values never reach MCP Auth and no identity provider or vault is involved. The MCPServer CRD gains this field; apply the CRD with the release ([#856](https://github.com/tavric-labs/mcp-runtime/pull/856)).
- `gateway apply` installs the credential gateway workload (Secret, Deployment, Service, NetworkPolicy, Ingress), waits for it, then wires MCP Auth to it (connector, resource login, assertion client, allowed resources); the operator preserves administrator-registered gateway resources alongside MCPServer audiences ([#856](https://github.com/tavric-labs/mcp-runtime/pull/856)).

### Fixed

- Registry credential refresh with `--pull-namespace` stays limited to the explicitly selected namespaces after its first match ([#856](https://github.com/tavric-labs/mcp-runtime/pull/856)).
- The credential gateway calls only the platform MCP host from `--mcp-host`. A server `ingressHost` that names a different host is rejected, and the sign-in page shows the server, namespace and that host. The gateway pod does not mount a service-account token, and its egress is DNS plus HTTPS ([#856](https://github.com/tavric-labs/mcp-runtime/pull/856)).

## [0.12.1] - 2026-10-23

### Added

- Team management shows selected-team identity, member and owner counts, member join dates, and associated active/inactive agents with creator attribution and links to their details. Cursor paging labels loaded agent counts explicitly; independent directory failures retain unknown counts and switching teams clears stale rows and member forms ([#851](https://github.com/tavric-labs/mcp-runtime/issues/851)).
- Server details offer client installation actions for Claude, Claude Code, Codex, Cursor, and VS Code using the published public endpoint and required authentication fields. Native installation dialogs and reviewable agent setup prompts complement the existing copyable configurations ([#846](https://github.com/tavric-labs/mcp-runtime/pull/846)).

### Fixed

- Hosted release deployments enforce the expected cluster identity on every update, check cluster diagnostics and verify a protected configuration, credential and TLS snapshot on the deployment VM before rolling workloads. Verification-only runs skip platform updates and snapshots; hosted acceptance still uses temporary test resources. Snapshots are not uploaded as plaintext CI artifacts ([#853](https://github.com/tavric-labs/mcp-runtime/issues/853)).
- Windows CLI releases build again: certificate renewal uses the portable adapter profile instead of importing a macOS/Linux service implementation. CI and pre-release checks now build every distributed CLI target, including Windows. The incomplete 0.12.0 release was returned to draft after its Windows build failed; its tag is preserved, and 0.12.1 delivers the desktop and CLI assets described below. No additional setup or data reset is required ([#849](https://github.com/tavric-labs/mcp-runtime/issues/849)).

## [0.12.0] - 2026-10-22

### Added

- macOS users can run isolated profiles through a per-user LaunchAgent and native Dock app. The app guides first-time setup, requires an active Agent ID, supports custom MCP endpoints, installs profile-specific MCP config for Cursor, Codex, Claude Code, and VS Code, and exposes profile and service lifecycle actions. Releases include the universal CLI, an explicitly named unsigned desktop preview, and SHA-256 checksums. Developer ID signing/notarization and sleep/wake acceptance remain pending ([#656](https://github.com/mcp-runtime/mcp-runtime/issues/656)).
- The website offers the macOS app download and setup instructions. The shell installer accepts `--with-desktop` on macOS 13+, verifies CLI/app release checksums, and installs the app in `~/Applications` without sudo while preserving an existing app bundle.
- Adapter profiles show an **OAuth required** tag from the platform server configuration, with guidance to authorize through the MCP client separately from certificate enrollment.
- Agent details show the owning team, creator, visible session counts, recorded certificate issuance and exact-agent MCP tool analytics with explicit time/visibility limits. Certificate recording begins with this release; older issuance is unknown. No database reset is needed ([#848](https://github.com/tavric-labs/mcp-runtime/issues/848)).

### Changed

- **Breaking:** local background profiles now use `adapter service profile` and require the per-profile credential from `adapter service profile client-config`; the previous top-level `adapter profile` commands are removed. Recreate older local profiles with the app or new CLI commands and replace client configurations. Existing platform sessions are not automatically revoked. Certificate renewal stays bound to the authorized session and cannot extend its expiry. No platform database reset is required for this local adapter change ([#656](https://github.com/mcp-runtime/mcp-runtime/issues/656)).

### Fixed

- The macOS app finds its bundled CLI for service controls, offers **Update service from this app**, keeps action failures visible, shows service startup progress, and reads large profile lists without HTTP chunk framing errors ([#656](https://github.com/mcp-runtime/mcp-runtime/issues/656)).
- Codex installation writes valid TOML URL strings and preserves quoted duplicate entries and inline MCP tables instead of producing conflicting configuration.

### Security

- Build images and Go modules use Go 1.26.10 for the `crypto/x509` security update affecting prior 1.26 builds. The version and official [Go release history](https://go.dev/doc/devel/release) were reviewed on 2026-10-21. Local adapter secrets and LaunchAgent files use private, atomic writes.

## [0.11.1] - 2026-10-19

This patch release restores authenticated MCP calls on installs upgraded to
0.11.0 and makes upgrade failures easier to diagnose. Update the gateway and
operator images together with `mcp-runtime update`. Stored `http` platform
analytics ingest URLs in MCPServer specs are replaced by the operator's HTTPS
default automatically, so no manual spec edit is needed. Do not set
`OAUTH_INTERNAL_ISSUER_URL` on public or production installs. No new `setup`
migration is required beyond the 0.11.0 notes.

### Fixed

- Platform updates retain resource-history access on enforcing CNIs by deriving kubelet egress from setup's serving trust and current node UID/InternalIP pairs. Stale and unrelated destinations are removed; missing trust permits no kubelet egress, and invalid/unreadable trust stops the update. Rerun setup to establish trust for replaced nodes ([#832](https://github.com/tavric-labs/mcp-runtime/issues/832)).
- Release image source verification ignores inherited Git environment variables so the selected `--source` checkout and index are checked directly. Its Git test fixture also isolates temporary repository writes from commit-hook metadata ([#843](https://github.com/tavric-labs/mcp-runtime/issues/843)).
- Gateway idempotency admission reserves tombstone capacity for in-flight requests, keeping the per-session limit bounded when concurrent calls finish with ambiguous or non-replayable outcomes. Existing protected keys remain available; new keyed calls receive `429 idempotency_capacity` while the session's remaining tombstone slots are reserved ([#842](https://github.com/tavric-labs/mcp-runtime/issues/842)).
- The operator derives the analytics ingest URL instead of trusting a stored one. An MCPServer whose `spec.analytics.ingestURL` still holds the plain-`http` platform ingest URL written by an older release (`mcp-ingest.<namespace>.svc[.cluster.local]` or the operator's own ingest host) now uses the operator's HTTPS default, so the server reconciles and rolls instead of failing with `managed analytics transport requires an HTTPS ingest URL`. No manual edit is needed; external `http` URLs and URLs with embedded credentials are still rejected.
- MCP gateway OAuth issuer discovery and JWKS fetches use the system trust store again instead of the analytics ingest CA, so authenticated requests to servers with a public HTTPS issuer no longer fail with `503 oauth_provider_unavailable` (regression in 0.11.0). Analytics ingest TLS is unchanged and still pins the internal CA.

### Changed

- `mcp-runtime update` migration guards now name the exact next command (`mcp-runtime setup` from the target release with the install's existing options, then `mcp-runtime update`) and link to the new upgrade troubleshooting section. Behavior and when the guards fire are unchanged.
- Docs: add a 0.11.0 to 0.11.1 upgrade note and troubleshooting for `503 oauth_provider_unavailable`, the `managed analytics transport requires an HTTPS ingest URL` operator error, the token audience migration guard order, and rolling back a hand-imported image. State that production must not set `OAUTH_INTERNAL_ISSUER_URL`.
- Docs: correct the `GET /api/v1/runtime/servers` description: in public platform mode anonymous callers receive the public catalog namespace only.

## [0.11.0] - 2026-10-19

This breaking release binds platform login tokens to platform-api and exchanges
them for short-lived single-audience runtime and analytics tokens. Sign in again
after `setup`. Image-only updates do not migrate the split Ingress routes.
Existing plaintext analytics installs need an encrypted backup, fresh TLS setup,
and restore before image updates. Production workload identity requires a
dedicated issuer; preserve registry trust and the current mcp-auth deployment.
Scoped Grafana and the new ingress isolation need an enforcing CNI. Credential
broker providers other than Kubernetes Secrets stay disabled. Rerun `setup` or
`update` so ingest, the gateway, the operator, and the APIs move together.

### Security

- Credential resolution no longer holds the platform-wide session lock while reading a provider, so a slow provider cannot stall session revocation. State is re-validated after the read, a revocation during it denies the request, and requests are rate limited (cold tokens only, per source address and globally, before TokenReview; verified tokens are cached by hash for 10 seconds and renewable for 60 seconds through a per-token budget, definite rejections for 5 seconds, and transient TokenReview errors are never cached, so invalid traffic cannot deny valid gateways; per server after authentication), and a binding or source replaced with the same revision during the read is detected by full-content comparison, with a 5-second negative cache for provider failures; excess requests receive `429`. Credential source `version` accepts only letters, digits, `_` and `-` ([#260](https://github.com/mcp-runtime/mcp-runtime/issues/260)).
- Dashboard session-proxy responses are always `Cache-Control: no-store` (upstream cache headers and validators are dropped), and oversized write bodies return `413 request_too_large` instead of a generic `502 upstream_error`.
- Encrypt non-test analytics traffic with Kafka mutual TLS, verified ClickHouse TLS and HTTPS ingest, preserving the infrastructure CA and using renewable service certificates. Existing plaintext Kafka installations require encrypted backups, fresh TLS setup and restore before image updates; explicit local test mode retains plaintext ([#110](https://github.com/mcp-runtime/mcp-runtime/issues/110)).
- Setup outside test mode refuses to import or preserve existing platform credentials whose value is the `changeme` example placeholder, naming only the Secret and key. Replace the value with a unique secret and rerun setup; setup never rotates it silently, and test mode is unchanged ([#110](https://github.com/mcp-runtime/mcp-runtime/issues/110)).
- Ingest binds audit attribution for projected ServiceAccount callers to the verified Pod and its UID-checked controller chain to the current MCPServer, rejecting unbound tokens and events whose server, namespace or UID disagree (`403 attribution_mismatch`). Service-key and OIDC callers are unchanged. Apply the release's `k8s/06-ingest.yaml` (rerun `setup`/`update`) so ingest can read the ownership chain; until then projected-token events are rejected ([#110](https://github.com/mcp-runtime/mcp-runtime/issues/110)).
- The dashboard session proxy no longer lets a percent-encoded `?` or `#` in a path segment truncate the upstream path after the write allowlist approved it (for example turning a team-member removal into a team delete). The decoded path is now sent verbatim; runtime-api authorization still applies to every request.
- MCPServer ingress policies isolate raw upstream listeners for adapter and non-adapter gateways and restrict gateway metrics to Prometheus. Namespace generic Deployment allowances no longer broaden stamped MCPServer pods; deploy the matching runtime API/operator and complete policy/workload reconciliation on an enforcing CNI before relying on the boundary ([#110](https://github.com/mcp-runtime/mcp-runtime/issues/110)).
- Ingest refuses startup without an authentication source and denies unconfigured intake. Public runtime probes omit initialization details. Login rate limits and audit IPs use the socket peer unless `MCP_TRUSTED_PROXY_CIDRS` explicitly identifies trusted forwarding proxies; configure precise proxy CIDRs to retain client attribution behind ingress ([#110](https://github.com/mcp-runtime/mcp-runtime/issues/110)).
- Session CSR and issued-certificate validation reject hidden SAN identity types and unknown extended key usages. The disposable issuer-approval rehearsal now uses the reviewed cert-manager/approver versions and refuses existing cluster names ([#538](https://github.com/mcp-runtime/mcp-runtime/issues/538)).
- Restrict bundled Kafka ingress to ingest, processor, topic initialization and broker peers. Unscoped platform updates apply this release-declared policy to existing installs as well as fresh setup ([#775](https://github.com/mcp-runtime/mcp-runtime/pull/775), [#110](https://github.com/mcp-runtime/mcp-runtime/issues/110)).
- Platform login tokens now authorize only platform-api. Gateway and UI proxies exchange them for runtime/analytics tokens with one audience and a maximum 60-second lifetime; direct cross-service and multi-audience bearer replay is rejected. Deploy the matching APIs, UI, Traefik configuration and split Ingress rules together through `setup`, then sign in again; image-only updates do not migrate existing ingress routes ([#325](https://github.com/mcp-runtime/mcp-runtime/issues/325)).

### Added

- Namespace-scoped credential bindings deliver approved Kubernetes Secret credentials to authorized tool calls without exposing values through management APIs. The CLI manages metadata and exact Kubernetes Secret permissions. Enable with a supported setup refresh and an HTTPS broker origin; credential-enabled servers require matching schema-v6 gateways, current managed-agent sessions and same-Pod upstream delivery ([#260](https://github.com/mcp-runtime/mcp-runtime/issues/260)).
- Opt-in `Idempotency-Key` header for governed `tools/call` requests: keys are scoped to the verified principal, session and MCPServer UID, identical retries replay the stored reply (`Idempotency-Replayed: true`) only after fresh authorization, a conflicting request returns `409`, and an ambiguous upstream outcome is never re-executed. Streaming, content-encoded or oversized replies are not replayable, per-scope and per-principal quotas evict only completed replies (never in-flight entries or ambiguous-outcome tombstones), delegated-header servers are rejected, state is per gateway sidecar (5 minute TTL, bounded), and requests without the header are unchanged. See [the design note](docs/internals/gateway-idempotency.md) ([#110](https://github.com/mcp-runtime/mcp-runtime/issues/110)).
- Contributor performance checks add policy/rule, platform bearer, session/certificate and TLS microbenchmarks, plus bounded Kind-only gateway/direct overhead, concurrency plateau and exact-trace audit visibility measurements. Baselines require matching environment/traffic fingerprints; analytics scenarios now require an explicit admin test API key via `PERF_API_KEY`. Recorded live baselines and historical proxy comparisons remain pending ([#692](https://github.com/mcp-runtime/mcp-runtime/issues/692)).

- Admin sizing dashboards and E2E reports collect authenticated kubelet node/container CPU, working memory, filesystem, network and driver-reported volume history, alongside separate requests/PVC reservations and collection overhead. Existing installs require supported setup refresh for public serving trust and the projected scrape token; missing volume statistics remain explicit and retain local sampling fallback ([#680](https://github.com/mcp-runtime/mcp-runtime/issues/680)).

- The account menu links to My workspace, with actual team memberships, authorized management links, visible versus manageable servers, personal access and clearly scoped activity. Administrators have a separate Platform overview with complete directory totals, server failures, health and audit links; deployment attribution remains explicitly unavailable for historical servers ([#542](https://github.com/mcp-runtime/mcp-runtime/issues/542)).
- Access grants support monitor mode through the CLI and dashboard, recording would-deny tool, trust and side-effect decisions without bypassing identity, session or matching enforcing-grant checks. Monitor policies require schema-v5-capable gateways ([#307](https://github.com/mcp-runtime/mcp-runtime/issues/307)).
- `adapter enroll` checks the operator's adapter-certificate configuration, matching workload issuer/trust domain, issuer readiness, and the selected route's actual client-certificate TLSOption before creating a session. Enrollment completion preserves concurrent revocation, and failure cleanup conditionally removes only the caller's pending session. `update` installs the required read-only preflight permissions while preserving the operator's existing on/off choice ([#539](https://github.com/mcp-runtime/mcp-runtime/issues/539)).
- Team user creation no longer accepts passwords as command-line arguments; it prompts for a hidden, confirmed password or accepts it through stdin. The CLI can remove team memberships with explicit confirmation before removing a team's only owner. Administrators can permanently deactivate disposable accounts with `user deactivate <id> --yes`, atomically revoking stored credentials and human sessions, removing memberships and recording audit while protecting sole owners/admins. Bearer requests now resolve current account and membership state through platform identity; deploy the platform, runtime and analytics APIs together, and retain their internal identity connectivity ([#536](https://github.com/mcp-runtime/mcp-runtime/issues/536)).
- Per-user macOS adapter service controls, isolated owner-protected profiles and a native Dock companion expose local readiness, upstream authentication and bounded diagnostics. Source packaging supports Apple Silicon and Intel; signed/notarized release artifacts and real macOS lifecycle acceptance remain pending ([#656](https://github.com/mcp-runtime/mcp-runtime/issues/656)).
- Ingest operations docs now include PromQL for Kafka readiness DNS/connect/total latency and bounded failure reasons, plus guidance for correlating slow checks with broker, node and DNS signals. This exposes investigation paths; reference-platform root-cause and under-one-second acceptance remain outstanding ([#624](https://github.com/mcp-runtime/mcp-runtime/issues/624)).
- `mcp-runtime cluster identity status --server <namespace>/<name>` resolves deployed workload issuer/trust-domain configuration and checks cert-manager readiness, the route's actual TLSOption, and public CA fingerprints/expiry without exposing private Secret fields. Unreadable configuration and client-auth overrides fail the check ([#537](https://github.com/mcp-runtime/mcp-runtime/issues/537)).
- `mcp-runtime server get` now includes the runtime API's latest live MCP tool, prompt, and resource inventory alongside declared server metadata and safe authentication configuration, so operators can query observed server capabilities from the CLI ([#291](https://github.com/mcp-runtime/mcp-runtime/issues/291)).
- Server detail responses include bounded rollout errors, transport and readiness state, probe time, and the latest observed session for authorized viewers; CLI and platform UI expose this runtime status without storing platform-owned session data in the Kubernetes status subresource ([#291](https://github.com/mcp-runtime/mcp-runtime/issues/291)).
- Server observability queries select the live MCPServer UID carried by workload, Prometheus and Loki labels, preventing a recreated server from exposing its predecessor's logs or metrics. Unlabelled historical telemetry is excluded; deploy the matching operator and collector configuration together ([#761](https://github.com/mcp-runtime/mcp-runtime/pull/761)).
- Authorized server detail views include recent workload logs from the fixed, server-scoped Loki query API. After a complete setup migration, the same eligible viewers use platform-session Grafana through a fixed-query authorization boundary ([#441](https://github.com/mcp-runtime/mcp-runtime/issues/441)).
- Authorized server details show a fixed one-hour summary of tools/call rate and p95, allowed-call HTTP 5xx rate, policy denies, and the slowest tool name after five current-UID ClickHouse tools/call rows ([#699](https://github.com/mcp-runtime/mcp-runtime/issues/699)).
- Authorized server cards now show that fixed one-hour summary as they approach the viewport and share the detail view's short-lived query cache. A complete setup enables platform-session Grafana and bounded Explore for the same owners and team members; each target is reauthorized against its live UID, and arbitrary or cross-scope queries are rejected ([#699](https://github.com/mcp-runtime/mcp-runtime/issues/699)).

### Changed

- Credential broker providers other than Kubernetes Secrets (GCP, AWS, Azure, Vault) are not enabled in this release: source creation for them is refused with a "not yet supported" error and `credential configure` cloud flags are hidden and refuse to run. Reference readers remain unregistered behind the provider registry ([#260](https://github.com/mcp-runtime/mcp-runtime/issues/260)).
- First-party Go service image executables use `-trimpath` and omit linker symbol and DWARF sections. At source revision `576353d1`, with Go 1.26.9, Linux/amd64 and CGO disabled, the `platform-api` executable shrank from 70,601,998 to 49,479,842 bytes (29.9%). This executable-only measurement does not establish image, memory, startup, build-time or request-latency savings. Keep an unstripped local build for external debugger or symbol-table analysis ([#701](https://github.com/mcp-runtime/mcp-runtime/issues/701)).
- Scoped Grafana requires a supported setup refresh with verified Cilium policy capability to move ingress behind the UI/runtime authorization boundary and install telemetry isolation. Kindnet and unknown providers retain admin-only access with Grafana auth proxy disabled. Update skips the scoped policies until migration and refuses incomplete enabled wiring before mutation. Preserve the installation’s host, TLS, storage, registry and mcp-auth options; see [migration guidance](docs/platform-services.md#scoped-grafana-migration) ([#699](https://github.com/mcp-runtime/mcp-runtime/issues/699)).
- Gateways compile immutable tool, session and subject-grant indexes when activating a validated policy, keeping lookups independent of unrelated policy entries and retaining the last valid snapshot after a failed reload ([#319](https://github.com/mcp-runtime/mcp-runtime/issues/319)).
- Gateway upstream requests use bounded RPC/session-stream capacity and a circuit breaker, with complete unary deadlines and preserved SSE response lifetimes. Operational rejections have distinct audit reasons while policy counters retain the authorization result ([#311](https://github.com/mcp-runtime/mcp-runtime/issues/311)).

- Operator policy reconciliation looks up grants by their effective target server using a cache index, avoiding copies and scans of unrelated grants while preserving cross-namespace references. Runtime sessions remain platform-owned ([#657](https://github.com/mcp-runtime/mcp-runtime/issues/657)).

- `server init --from-server` and `server validate --from-server` now discover tools with MCP 2026-07-28 when the server advertises it, and fall back to the MCP 2025-11-25 initialize handshake only on an unrecognized HTTP 400 response. Modern protocol errors remain visible instead of triggering a silent downgrade ([#662](https://github.com/mcp-runtime/mcp-runtime/issues/662)).

### Fixed

- Check the real gateway-session route for the uncredentialed Cilium positive control and require its HTTP 401 response. The tenant listener intentionally has no public health route; timeouts, HTTP 404 and unexpected successful access cannot pass as connectivity evidence.

- Give the disposable Cilium tenant probe the same managed-workload network label as a deployed MCP server, so the platform API positive control can reach its permitted gateway listener before checking telemetry isolation. The probe remains uncredentialed and production policies are unchanged ([#800](https://github.com/tavric-labs/mcp-runtime/pull/800)).

- Provision an independent workload CA and verify CertificateRequest approval on the disposable staging VM before strict setup; retain the previous TLS snapshot when certificate APIs are absent.

- Cilium observability acceptance uses the configured public UI Origin while connecting through IPv4 loopback, and reports Grafana query failures immediately. Supported setup grants resource-history access to exact currently trusted node addresses on TCP 10250; rerun setup to refresh this policy after node or trust changes ([#831](https://github.com/mcp-runtime/mcp-runtime/issues/831)).

- Setup adds ready Kubernetes API EndpointSlice backends and their exact TCP ports to runtime-api egress, including when the installer connects through a loopback tunnel. Scoped Grafana rollout errors now identify the runtime-api deployment ([#809](https://github.com/mcp-runtime/mcp-runtime/issues/809)).

- Performance probes close each HTTP response before reusing the connection, avoiding `ResponseNotReady` on supported Python versions ([#809](https://github.com/mcp-runtime/mcp-runtime/issues/809)).

- Failed Kind setup retains bounded, redacted platform workload status and warning events before teardown, including scoped Cilium CI runs ([#809](https://github.com/mcp-runtime/mcp-runtime/issues/809)).
- `cluster init` and `cluster config` now honor an explicitly exported single-path `KUBECONFIG` before default discovery (`~/.kube/config`, host k3s path); `--kubeconfig` keeps precedence. A missing or unreadable `KUBECONFIG` target, or a multi-path `KUBECONFIG` list, is a clear error instead of silently using a different cluster; pass `--kubeconfig` or export a single file ([#813](https://github.com/mcp-runtime/mcp-runtime/issues/813)).
- `setup` now adds the discovered Kubernetes API Service/endpoint addresses to the platform API NetworkPolicy as it already does for the runtime API. On enforcing CNIs (Cilium, k3s) where `0.0.0.0/0` does not cover cluster-internal addresses, gateway session sync previously failed TokenReview and gateways answered `503 policy_unavailable` for adapter and session traffic. Rerun `setup` (or `update`) to refresh the policy.
- Analytics TLS setup now also moves analytics-api and runtime-api inline `CLICKHOUSE_ADDR` overrides to the secure native port 9440, so analytics-api readiness no longer fails with 503 against TLS-only ClickHouse. Rerun `setup` or `update` to apply.

- Give non-root analytics clients and Kafka topic initialization the filesystem groups needed to read private TLS volumes without making key files world-readable.

- Production workload identity requires a ready, dedicated enterprise issuer and rejects the shared bundled registry CA, aliased/copied signing keys, and unhealthy CA-backed issuers before TLS provisioning. Migrate by preserving registry trust and selecting an independently managed workload issuer; the bundled workload root remains available in test mode ([#535](https://github.com/mcp-runtime/mcp-runtime/issues/535)).
- Gateways reload mounted client-CA trust during workload-root rollover, including overlapping roots and removal of retired roots from resumed TLS handshakes. Invalid replacement bundles retain the last validated trust state ([#535](https://github.com/mcp-runtime/mcp-runtime/issues/535)).
- CLI access manifest submission validates grant and session input through the same canonical rules as the runtime API before making a request, preserving existing admission and historical-session contracts ([#268](https://github.com/mcp-runtime/mcp-runtime/issues/268)).

- Recent workspace activity stays in a labelled, keyboard-focusable scroll region on narrow screens instead of widening the page. Disposable Staging now checks member, owner and administrator workspace journeys in headless Chromium before teardown ([#542](https://github.com/mcp-runtime/mcp-runtime/issues/542)).
- Runtime server details select latest-session metadata by the live MCPServer UID, excluding sessions and tool names from a deleted predecessor or unlabelled historical rows ([#291](https://github.com/mcp-runtime/mcp-runtime/issues/291)).
- Failed QA E2E rollout and MCPServer readiness waits now attach bounded, redacted operator logs, server conditions, workload readiness, and Warning Events to artifacts. Collection is guarded by the explicit disposable Kind context and reports missing access as a collection gap ([#763](https://github.com/mcp-runtime/mcp-runtime/issues/763)).
- Deployment warning Events are read through a bounded, uncached namespace request, preventing diagnostics from blocking all reconciles on an unauthorized cluster-wide Event informer. Event attribution uses pod UIDs when available ([#757](https://github.com/mcp-runtime/mcp-runtime/pull/757)).
- `server deploy` now reports the newest unready workload pod's container failure and recent warning event when a rollout times out, while readiness continues to require replicas from the current Deployment revision ([#636](https://github.com/mcp-runtime/mcp-runtime/issues/636)).
- The CI reconciliation benchmark registers the grant target-server index on its fake Kubernetes client, restoring benchmark runs after indexed policy lookups were introduced ([#657](https://github.com/mcp-runtime/mcp-runtime/issues/657)).
- `update` now bundles and reconciles operator RBAC from the target release before image rollouts, previews drift, and stops on permission-apply failure. Doctor verifies effective bundled permissions and flags forbidden informer errors; hosted deployment gates on these checks ([#633](https://github.com/mcp-runtime/mcp-runtime/issues/633)).
- `server list` help now explains visible-server defaults, admin scope, team slug filtering, and catalog/personal namespace selectors. A team lookup without a namespace now fails instead of silently listing all visible servers ([#612](https://github.com/mcp-runtime/mcp-runtime/issues/612)).

## [0.10.0] - 2026-10-15

This breaking release moves runtime sessions from Kubernetes policy documents to
Postgres-backed platform storage and server-scoped gateway synchronization.
Policy schema v4 requires matching platform-api, runtime-api, operator and gateway
versions. Use the v0.10.0 CLI and a backed-up fresh setup; an images-only update
is insufficient for the new sync listener, projected tokens and network/RBAC wiring.
Preserve platform databases, registry images, required Secrets and certificates,
and external identity-provider data/TLS state. Restore required application data,
restart platform-api after any Postgres restore, redeploy servers through the CLI,
and re-enroll adapters: old Kubernetes sessions are intentionally not imported.
Deleted session names remain reserved. Rehearse recovery before resetting the
hosted platform; see [the release deployment procedure](docs/reference-deployment.md#v0100-session-storage-release).

### Added

- Resource owners can look up one known recipient team and select its active agents or stable member IDs for time-bound cross-team grants; the form offers only recipient modes accepted by server validation. Gateway audit records expose actor and resource team IDs separately; grant-wide session revocation is atomic across linked namespaces, and directory outages report service unavailable rather than invalid membership ([#469](https://github.com/mcp-runtime/mcp-runtime/issues/469)).
- Agent session details now link exact recorded authorizing grants, show visible lifecycle counts, and preview and verify deactivation impact. Admin gateway audit links open shared namespace-qualified grant/session details with server-filtered seven-day decision activity; missing attribution and partial failures are explicit ([#549](https://github.com/mcp-runtime/mcp-runtime/issues/549), [#309](https://github.com/mcp-runtime/mcp-runtime/issues/309)).
- Platform-api now provides Postgres session persistence and a dedicated, server-scoped gateway sync audience with revocation tombstones, bounded change retention, restore epochs, and atomic agent deactivation. Gateways authenticate with Pod-bound projected tokens without database credentials or the shared internal token; runtime management and gateway authorization now use this storage in #659 ([#718](https://github.com/mcp-runtime/mcp-runtime/issues/718)).

### Changed

- Runtime sessions are persisted by platform-api in Postgres and synchronized into server-scoped gateway caches; session changes no longer rewrite policy ConfigMaps. Policy schema v4 requires matching updated gateways. Use the platform CLI/UI for sessions; direct `--use-kube` session management is rejected. Re-enroll adapters after upgrading rather than importing old Kubernetes session state. New adapter session names prevent retired certificates from naming replacement bindings ([#659](https://github.com/mcp-runtime/mcp-runtime/issues/659), [#718](https://github.com/mcp-runtime/mcp-runtime/issues/718)).

### Fixed

- Certificate E2E checks wait for transient Traefik route 404s only inside their explicitly enabled startup window after server recreation. Persistent routing failures still time out, and accepting a retired certificate still fails immediately instead of being retried ([#752](https://github.com/mcp-runtime/mcp-runtime/issues/752)).

- Platform readiness reads the final HTTP status after bounded curl retries, so a recovered connection refusal no longer fails a healthy setup; failed probes, malformed status and non-200 responses still fail. Staging failure diagnostics continue collecting workload/configuration/certificate metadata when setup fails before API login ([#750](https://github.com/mcp-runtime/mcp-runtime/issues/750), [#751](https://github.com/mcp-runtime/mcp-runtime/issues/751)).

- Post-setup platform API readiness tolerates a brief Service endpoint propagation delay after the deployment becomes Ready, while still failing after a bounded retry window ([#748](https://github.com/mcp-runtime/mcp-runtime/pull/748)).
- The cross-team certificate E2E journey waits for initial Traefik TLS and session readiness instead of exiting on an early handshake failure; retries stay bounded and use the recipient certificate without forwarding a preceding fixture's OAuth token ([#748](https://github.com/mcp-runtime/mcp-runtime/pull/748)).
- Platform API ingress accepts bundled and Helm/k3s Traefik pod labels and the analytics API authentication client, restoring public registry authentication and analytics requests while keeping the gateway session-sync port isolated from those callers ([#718](https://github.com/mcp-runtime/mcp-runtime/issues/718), [#745](https://github.com/mcp-runtime/mcp-runtime/pull/745)).
- Retiring a server through the CLI or UI invalidates and removes its grants and sessions across namespaces, removes exclusively managed analytics credentials using namespace-scoped cleanup permissions that are repaired for CLI-applied servers, and reports cleanup failures for retry. Republishing the same server name cannot authorize delayed writes from its previous deployment; admins can retry retirement for already absent servers without removing shared pull credentials or audit history ([#707](https://github.com/mcp-runtime/mcp-runtime/issues/707)).
- Administrators and team owners can manage or remove grants and sessions while a server is retiring, including after partial cleanup failures. New grant/session issuance remains blocked with an explicit conflict response, and ownership checks retain the retiring server's labels ([#743](https://github.com/mcp-runtime/mcp-runtime/pull/743)).
- Certificate revocation E2E probes use the time remaining in their one-second observation budget instead of cancelling every HTTP request after 200 ms. They still reject late or incorrect denials and report transport/status metadata when the bound is missed ([#744](https://github.com/mcp-runtime/mcp-runtime/pull/744)).

### Security

- Deleted session names remain permanently reserved within their namespace so an old certificate cannot inherit a replacement session's access. After deletion, create a new session name or re-enroll the adapter; recreating a deleted name returns `409 Conflict`, including after server retirement and republishing ([#718](https://github.com/mcp-runtime/mcp-runtime/issues/718)).

## [0.9.0] - 2026-10-14

### Added

- An unauthenticated `test-mcpsnoop` example with read-only `echo` and `todays_info` tools and instructions for CLI publishing, deployment, and inspecting real MCP payloads with MCPSnoop ([#740](https://github.com/mcp-runtime/mcp-runtime/pull/740)).
- Server cards and details show a `Gateway` badge when the Runtime gateway is enabled, separately from readiness and authentication badges. The server API now reports `gatewayEnabled` explicitly ([#740](https://github.com/mcp-runtime/mcp-runtime/pull/740)).
- Admin usage analytics combines server, MCP method and tool activity in one request table, with scope/searchable-team, time, policy and HTTP outcome filters applied in ClickHouse. A labelled time/rate chart, HTTP error and latency summaries, caller/session counts, response traffic and latest-trace links help investigate recorded gateway traffic ([#740](https://github.com/mcp-runtime/mcp-runtime/pull/740)).
- `mcp-runtime update --platform-mode org|public` changes mode, prepares managed catalog namespaces, and restarts mode-dependent services without hand-written ConfigMap rollout entries. Namespace scopes cannot be changed and new catalogs survive rollback. `--build` checks external registry access before building commit-tagged images so invalid Docker credentials fail earlier; bundled registries retain their selected-cluster push transport ([#740](https://github.com/mcp-runtime/mcp-runtime/pull/740)).

### Changed

- Platform modes are now `org` (default) and `public`. Publishing retains three scopes: `tenant` for a team, `org` for all signed-in organization users, and `public` for public previews or public MCP listings. Public mode accepts all three scopes, with separate org/public image prefixes and catalog namespaces; anonymous readers cannot list org or team catalogs. Existing configurations using platform mode `tenant` must explicitly select `org` or `public` before deployment. No data reset or certificate replacement is required; use the reviewed `mcp-runtime update` workflow for the hosted reference platform ([#740](https://github.com/mcp-runtime/mcp-runtime/pull/740)).

### Removed

- The `tenant` platform mode and `setup --platform-mode tenant`; `--scope tenant` remains the team publishing workflow. This configuration change requires a new minor release ([#740](https://github.com/mcp-runtime/mcp-runtime/pull/740)).

### Fixed

- Admin server deployment now prepares public/org catalog namespace permissions, resource controls, network policy and registry pulls just like user deployment, so a newly enabled catalog can host its first MCP server ([#740](https://github.com/mcp-runtime/mcp-runtime/pull/740)).
- The public MCPSnoop demo enables its gateway in observe mode, retaining anonymous access while exposing trace IDs, correlated logs, tool metrics and analytics ([#740](https://github.com/mcp-runtime/mcp-runtime/pull/740)).
- Admin usage analytics now includes the per-server gateway events written with `<server>-gateway` source labels, instead of querying only the unused global `mcp-gateway` label ([#740](https://github.com/mcp-runtime/mcp-runtime/pull/740)).

## [0.8.1] - 2026-10-14

v0.8.0 was tagged but its release assets were never published: the release
workflow's manifest check rejected the platform gateway's new third-party image
pin and the config-only components. v0.8.1 has the same content with the check
corrected; use v0.8.1.

### Fixed

- The release workflow no longer requires every manifest component to carry the commit tag. Manifest generation now verifies the real invariants (built images tagged to the commit, third-party pins with an explicit upstream tag, config-only components without image coordinates, strict-decoder round trip) in `internal/platformrelease`, and a unit test runs the exact generation on this repository, so a manifest the release would reject fails in CI instead of at tag time.

## [0.8.0] - 2026-10-14

This tag's release assets were not published (see 0.8.1); use v0.8.1.

This release adds correlated request debugging (gateway and ingress tracing,
per-tool metrics with trace exemplars, an `X-Trace-ID` response header,
correlated completion logs and Grafana trace/log/metric links) and makes
`mcp-runtime update` deliver configuration, not just images: it now applies the
ServiceAccounts, RBAC, ConfigMaps, container flags and resolver options a release
declares, and restarts the workloads that read a changed ConfigMap. Use the
v0.8.0 CLI: `mcp-runtime update --to v0.8.0 --build --expect-cluster-id <uid>`
needs no full setup, and the platform gateway (Traefik 3.7.14), Prometheus and
Grafana are updated by it. `update` and `setup` take `--expect-cluster-id`, and
`rollout.sh` and `setup.sh` are removed, so this is a new minor version. There are
no CRD changes.

Operators: rotate each namespace's pull credential once
(`registry enable-auth --pull-namespace <namespace> --realm ...`) so
`cluster diagnostics` can pull its smoke image, and install the approval policies
in `config/cert-manager/approval-policies.yaml` (see `docs/connect-clients.md`)
before enabling `MCP_ADAPTER_CERTIFICATES=true` in production. Hosted acceptance
requires certificate mode.

### Added

- `config/cert-manager/approval-policies.yaml` and `hack/qa/approval-policy-rehearsal.sh`: a tested cert-manager approver-policy set for the workload issuer (only the runtime API may obtain a session-bound SPIFFE identity certificate; platform and public certificates still issue and renew) plus a Kind rehearsal that asserts approval, denial and renewal. `docs/connect-clients.md` documents the production order and rollback. Required before `MCP_ADAPTER_CERTIFICATES=true` on a production install.

- `mcp-runtime update` applies more of what a release declares in `config/release/wiring.yaml`: platform ConfigMaps (only the declared keys, restoring the previous values if a rollout fails), container flags and pod DNS options as Deployment wiring, config-only third-party components (Prometheus, Grafana) and the platform gateway's third-party image pin. A changed ConfigMap rolls the workloads that read it. Releases that change these no longer need a full setup ([#730](https://github.com/mcp-runtime/mcp-runtime/issues/730)).
- `update --expect-cluster-id` and `setup --expect-cluster-id` refuse to run unless the cluster ID (kube-system namespace UID, shown in the update plan) matches. `setup` also refuses a run that would drop or swap an installed MCP Auth server; update that separately with `update --only mcp-auth`.


### Changed

- Request tracing adds gateway stage spans, internal HTTP connection-phase events, asynchronous analytics classification and instrumented MCP-server execution in the shipped Go example. Managed ingress uses Traefik 3.7.14 with OTLP tracing and credential-free JSON access logs; distribution-managed Traefik 2 requires an explicit upgrade. Traefik v3 CRDs and read-only EndpointSlice/ConfigMap/Node discovery permissions ship together, including dynamic team namespaces, to preserve API and MCP routes. Explicit workload OTEL settings are preserved. Normal telemetry continues to exclude tool bodies and credentials. ([#700](https://github.com/mcp-runtime/mcp-runtime/issues/700))

- Runtime HTTP responses expose the active `X-Trace-ID` for client-to-log/trace lookup, with gateway protection against upstream header overrides. Shared API service logs and HTTP metric labels honor the configured `OTEL_SERVICE_NAME` consistently with tracing; custom service names require matching metric queries. Gateway completion records include configured tool, server/namespace and policy-version context; upstream failure records use safe reason codes. Grafana adds trace-to-log and trace-to-metric navigation ([#728](https://github.com/mcp-runtime/mcp-runtime/issues/728))). The request debugging guide now states trace retention and sampling limits, and QA E2E asserts `X-Trace-ID` on allowed and denied gateway calls.


- HTTP service completion logs use quoted logfmt fields with service identity, route templates, status, duration and trace/span IDs. Raw request URLs are omitted and healthy probes are quiet; failed probes remain visible. Gateway completion logs now expose allowed, denied and skipped request outcomes. The request debugging guide connects MCPSnoop, Tempo, metrics, logs and read-only Kubernetes diagnostics ([#498](https://github.com/mcp-runtime/mcp-runtime/issues/498)).

- Service HTTP latency histograms attach sampled trace exemplars to connect platform API metrics to the same request trace, without trace IDs as metric labels ([#728](https://github.com/mcp-runtime/mcp-runtime/issues/728)).

- Gateway metrics now distinguish configured tools, policy outcomes and HTTP status, with slow-tool latency buckets and sampled trace exemplars. Tool labels are bounded; unknown names share one bucket. Prometheus/Grafana can link a latency observation to Tempo. ([#300](https://github.com/mcp-runtime/mcp-runtime/issues/300))

### Removed

- `hack/deploy/reference/rollout.sh` and `setup.sh`: use `mcp-runtime update --to <tag> --build --expect-cluster-id <uid>` and `mcp-runtime setup --expect-cluster-id <uid> ...` directly (see `docs/reference-deployment.md`). `backup.sh`, `restore.sh` and `reset.sh` remain as recovery tools.

### Fixed

- Namespace node pull credentials now include the doctor smoke image (`mcp-runtime-doctor-smoke`) next to the gateway image. On installs with scoped registry authentication, `cluster diagnostics` failed its `mcp-servers image pull smoke` and `MCPServer reconcile smoke` checks because the registry broker returned 403 for that repository. New namespaces get the corrected scope; rotate existing ones once with `mcp-runtime registry enable-auth --pull-namespace <namespace> --realm ...`.

- Platform API, Runtime API, Analytics API and UI Deployments set resolver `ndots: "3"` (as ingest already did) so four-dot cluster service names resolve directly instead of expanding through node-inherited search domains that delayed cold authenticated requests by seconds. The change is in the setup manifests: it reaches an existing cluster on the next setup, not an image-only update ([#706](https://github.com/mcp-runtime/mcp-runtime/issues/706)).

## [0.7.2] - 2026-10-14

This patch restores usage analytics for MCP servers whose gateway sidecars were
rejected by `mcp-ingest`. It also teaches `mcp-runtime update` to apply the
ServiceAccounts, RBAC and Deployment wiring a release declares, so this release
is delivered with `update` (for example `hack/deploy/reference/rollout.sh`) and
needs no full setup. Use the v0.7.2 CLI: older CLIs reject the new manifest
fields. Running gateways pick up the token volume when the operator reconciles.
The `MCPGatewayAnalyticsEmitFailures` alert is a Prometheus ConfigMap change that
`update` does not apply; it reaches an existing cluster on the next setup. There
are no CRD changes.

### Added

- `cluster doctor` verifies the gateway analytics path end to end: `ingest service account auth` (audience setting, ingest ServiceAccount and token mount, TokenReview RBAC), `gateway analytics credentials` (projected token audience and `mcp-workload` ServiceAccount, replacing the ingest-key Secret check) and `gateway analytics delivery` (recent sidecar logs for rejected or failed emissions) ([#719](https://github.com/mcp-runtime/mcp-runtime/issues/719)).

### Fixed

- Gateway sidecars authenticate to `mcp-ingest` with a projected ServiceAccount token (audience `mcp-ingest`, validated by TokenReview) instead of a copied ingest API key. Servers whose key was missing or stale after a setup rerun were rejected with 401, which left the usage analytics dashboard empty. Ingest gains a `mcp-ingest` ServiceAccount with `tokenreviews` create; `mcp-runtime update` creates it and the RBAC for existing installs, and `k8s/06-ingest.yaml` carries them for fresh setup. Gateways now count undelivered events in `mcp_gateway_analytics_emit_failures_total`, and the new `MCPGatewayAnalyticsEmitFailures` Prometheus alert (visible in Grafana alerting) fires on sustained failures.

### Changed

- `mcp-runtime update` now applies the ServiceAccounts, Roles/ClusterRoles, bindings and per-component Deployment wiring (ServiceAccount, token mount, required env) that a release declares in `platform-manifest.json` (`platformObjects`, component `wiring`), in addition to images and CRDs. Declared RBAC is validated (no wildcard or `escalate`/`bind`/`impersonate` rules, platform namespaces only, bindings only to roles in the bundle), only differing objects are written, previous wiring is restored if a rollout fails, and `--only` skips objects and blocks workloads that need a missing ServiceAccount. Releases that only add such objects no longer need full setup. Use the matching CLI release: older CLIs reject the new manifest fields. Declared objects live in `config/release/wiring.yaml` and are checked against `k8s/` by a test.

- Go dependencies are updated across the root module and every service module (ClickHouse client, Prometheus client, OpenTelemetry, `golang.org/x/crypto`, `pterm` and others); service modules are tidied against the root.

- HTTP service completion logs use quoted logfmt fields with service identity, route templates, status, duration and trace/span IDs. Raw request URLs are omitted and healthy probes are quiet; failed probes remain visible. Gateway completion logs now expose allowed, denied and skipped request outcomes. The request debugging guide connects MCPSnoop, Tempo, metrics, logs and read-only Kubernetes diagnostics ([#498](https://github.com/mcp-runtime/mcp-runtime/issues/498)).

- Repository automation is grouped under `hack/dev`, `hack/ci`, `hack/qa`, `hack/deploy` and `hack/release`. Reference helpers move to `hack/deploy/reference`, hosted acceptance to `hack/deploy/acceptance`, and destructive `clean.sh` becomes `reset.sh`. Update local invocations to the paths in `hack/README.md`; old-path wrappers are not provided. Agent guidance now routes tasks to the catalogue and focused runbooks.

- Reference deployment helpers now require explicit source/cluster identity and use component-aware CLI release updates without replacing scoped registry pull credentials. Setup and configuration recovery are separate explicit operations; resets require a verified same-cluster full backup and preserve the ingress-controller namespace. Existing helper invocations/profiles must adopt the flags and identity fields documented in `hack/README.md`. ([#696](https://github.com/mcp-runtime/mcp-runtime/issues/696))
- Repository automation now enforces real test coverage, isolated test kubeconfigs, Kind-only live probes, per-service authorization credentials, scoped demo-session cleanup and grant/session tool-call acceptance. Removed historical API-split milestone scripts and the Minikube installer; use maintained service tests and Kind E2E instead.

## [0.7.1] - 2026-10-11

### Security

- Fresh public TLS setup uses a hashed bootstrap credential to authenticate registry pulls before the platform API starts, then switches to platform and native token authentication. Operator pull credentials are provisioned before rollout; native scoped pull credentials survive setup reruns ([#694](https://github.com/mcp-runtime/mcp-runtime/issues/694)).

- Full setup keeps public registry ingress authentication active during image publication and on failed builds. Setup reruns preserve native registry token authentication, its ClusterIP Service, the platform token signer, and runtime pull configuration ([#690](https://github.com/mcp-runtime/mcp-runtime/issues/690)).

## [0.7.0] - 2026-10-10

This release enables native registry authentication by default for production-shaped
TLS installs and replaces static MCP-server ingress egress rules with policies
managed per server. These changes require a backed-up fresh setup of the hosted
reference platform; an image-only update does not apply the installation changes.
Preserve registry storage, required platform data, TLS/workload-issuer keys and the
external identity provider, then restore and verify using
[Reference Deployment](docs/reference-deployment.md). Reissue registry pull
credentials rather than restoring old credentials. Verify authenticated pushes,
fresh platform and tenant image pulls, denied anonymous registry requests, server
routing and governed adapter calls before returning the platform to service.

### Added

- QA E2E captures CPU, memory, disk and Grafana/Prometheus observations across setup and test stages, preserving missing samples and failed-run status in reports ([#683](https://github.com/mcp-runtime/mcp-runtime/pull/683)).

### Changed

- `setup --test-mode` deploys one replica per platform Deployment and StatefulSet, with a single Kafka controller/broker and replication factor 1, reducing local test resource requirements. Use `--test-mode --test-multi-replica` for the normal replica layout when testing redundancy or shared state. Use a fresh test cluster when changing Kafka replica modes; setup preserves existing stores by rejecting quorum changes. Contributor docs record macOS ARM64/Colima sizing and measurement conditions ([#683](https://github.com/mcp-runtime/mcp-runtime/pull/683)).

- **Breaking:** The operator manages per-server Traefik egress policies for actual serving ports and reports TraefikEgressReady conditions. Fresh setup is required for the v0.7.0 reference deployment; the static policy no longer grants fixed ports into server namespaces ([#630](https://github.com/mcp-runtime/mcp-runtime/pull/630)).

- Server cards show an OAuth badge only when the server reports OAuth support, and omit the badge when authentication support is unknown. Header credential labels remain available.

- Organization and Platform pages appear directly in the main console sidebar and compact navigation, eliminating the second administration sidebar. Navigation filtering and active states include each section.

### Fixed

- Disposable staging adapter fixtures rotate pull credentials for their own server namespace instead of copying another namespace credential. HTTPS enrollment tests retain repository isolation ([#687](https://github.com/mcp-runtime/mcp-runtime/issues/687)).

- Tenant image publishing selects the trusted registry helper namespace when native authentication is active, with namespace-scoped pod permissions. Staging probes negotiate scoped bearer tokens and verify image pulls with the owning namespace credential ([#685](https://github.com/mcp-runtime/mcp-runtime/issues/685)).

- Package-docs startup bounds Go parallelism within the deployed process budget. CI tests under the same CPU, memory and process limits, and remote readiness probes use host HTTP rather than spawning another process in the container.

- First-install setup applies the requested registry PVC size before creation, checks Docker buildx before image builds, rejects partial password-admin credentials while preserving saved pairs, and propagates external TLS proxy UI settings. Rollout and registry-auth restoration tolerate bounded transient Kubernetes API failures; image uploads reject unsafe redirects with an HTTPS-origin diagnostic, and tenant setup prints membership steps ([#666](https://github.com/mcp-runtime/mcp-runtime/issues/666)).

- The package-docs image uses the root module's Go toolchain version in its build and runtime stages, preventing startup failures after a Go requirement bump. Module requirement changes now run the package-docs PR smoke test.

- Setup reports the cert-manager version it actually installs, and repair guidance follows the installed release rather than a retired manifest; drift checks keep the pin, logs, and docs aligned ([#628](https://github.com/mcp-runtime/mcp-runtime/pull/628)).

- Promtail uses the Kubernetes node name for pod discovery and streams labeled logs across platform and tenant namespaces instead of relying on a static-path fallback ([#629](https://github.com/mcp-runtime/mcp-runtime/pull/629)).

- Ingest readiness serves a bounded, cached Kafka check with DNS/connect timing and failure metrics, and resolves cluster FQDNs directly using ndots:3 ([#626](https://github.com/mcp-runtime/mcp-runtime/pull/626)).

- Grafana loads every bundled dashboard with stable datasource UIDs; cluster doctor detects persisted admin credential drift without revealing or resetting credentials ([#631](https://github.com/mcp-runtime/mcp-runtime/pull/631)).

- `update --build` publishes bundled-registry images through an in-cluster helper using the selected kubeconfig, context and registry-auth client, avoiding host DNS failures and ambient-cluster credential selection ([#679](https://github.com/mcp-runtime/mcp-runtime/issues/679)).

### Security

- **Breaking:** Production-shaped TLS setup enables scoped backend registry authentication and narrows registry access to authorized ingress, publication helpers, and probes. Anonymous backend reads and writes are refused, leaked service keys are rotated and setup fails if activation fails. Lab/test HTTP installs retain explicit warnings about anonymous backends ([#632](https://github.com/mcp-runtime/mcp-runtime/pull/632)).

- Platform images and modules build with Go 1.26.9 and `golang.org/x/net` v0.60.0. Those releases fix HTTP/2 CPU exhaustion from repeated window updates (CVE-2026-78669), excessive CPU from large Range headers (CVE-2026-78667), and memory exhaustion from malformed TLS ECH references (CVE-2026-97031).

## [0.6.6] - 2026-10-09

### Changed

- Administration usage analytics shows the server, tool, and RPC method on recent policy decisions, and refreshes servers, tools, and decisions every 15 seconds ([#671](https://github.com/mcp-runtime/mcp-runtime/issues/671), [#672](https://github.com/mcp-runtime/mcp-runtime/pull/672)).
- Client connect snippets for header-auth servers include the configured credential header names with empty values. The console and `server connect-config` copy those names from the MCPServer spec. Credential values are not stored or returned ([#669](https://github.com/mcp-runtime/mcp-runtime/issues/669), [#670](https://github.com/mcp-runtime/mcp-runtime/pull/670)).

## [0.6.5] - 2026-10-09

### Added

- Setup can allow team MCP servers to reach configured destination networks on TCP 443. `--pod-egress-cidrs` lists those destinations and `--pod-egress-except-cidrs` keeps the cluster pod and service ranges out of a private destination. An empty list adds nothing, and `0.0.0.0/0` is rejected. Runtime API writes the allow into each team default-deny NetworkPolicy ([#666](https://github.com/mcp-runtime/mcp-runtime/issues/666), [#667](https://github.com/mcp-runtime/mcp-runtime/pull/667)).

### Changed

- Install docs cover registry PVC size, Docker buildx, an external TLS terminator in front of HTTP Traefik, password-admin seeding, the HTTPS API base URL, registry upload body size, and tenant publish membership ([#666](https://github.com/mcp-runtime/mcp-runtime/issues/666)).
- Customers can configure dashboard, registry catalog entry, documentation, and admin Grafana paths alongside existing hostname overrides, allowing a single public hostname and enterprise certificate. Bundled MCP Auth ingress and discovery paths follow its configured issuer URL; setup rejects conflicting paths before cluster writes ([#658](https://github.com/mcp-runtime/mcp-runtime/issues/658), [#663](https://github.com/mcp-runtime/mcp-runtime/pull/663)).
- Servers can opt in to upstream-owned header authentication with `auth.mode: header` and a customer-defined list of credential header names. The gateway forwards those headers, enforces allow-list tool rules with a default deny, and audits the caller as unverified. It does not accept grants, sessions, or observation mode on this path, and it does not fall back to header mode when OAuth fails. Set `auth.credentialPresence` to `all` when every configured header must be present; the default `any` accepts one or more without choosing among them ([#660](https://github.com/mcp-runtime/mcp-runtime/issues/660), [#664](https://github.com/mcp-runtime/mcp-runtime/pull/664)).
- `adapter proxy --auth-mode header` can inject customer-defined credential headers from local environment variables or files. The adapter remains optional: direct clients send those headers themselves. Header mode does not enroll a certificate or create a Runtime session. Credential values stay on the client and are pinned to the configured HTTPS server URL ([#661](https://github.com/mcp-runtime/mcp-runtime/issues/661), [#665](https://github.com/mcp-runtime/mcp-runtime/pull/665)).
- The bundled registry ingress matches `/v2` rather than `/`, so it can share a hostname with the platform. The configurable `/registry` browser entry opens the platform server catalog; Docker and Kubernetes clients continue using the registry authority's `/v2/` API. Apply the new ingress and route configuration during a fresh setup; image-only updates do not reconcile public routes ([#658](https://github.com/mcp-runtime/mcp-runtime/issues/658)).

## [0.6.4] - 2026-10-09

### Changed

- The platform console uses grouped sidebar navigation with page filtering, blue active states, and a charcoal dark theme. Account controls sit at the bottom of the desktop sidebar; compact screens retain a navigation menu and light mode remains available ([#648](https://github.com/mcp-runtime/mcp-runtime/pull/648)).

### Fixed

- The bundled Traefik NetworkPolicy permits the Kubernetes API endpoint port 6443 as well as Service port 443. This restores ingress watches and prevents UI/registry 404s on CNIs that evaluate egress after Service address translation. Existing repo-managed installs can reconcile the policy with `cluster config --force-ingress-install --ingress-manifest config/ingress/base/networkpolicy.yaml` ([#653](https://github.com/mcp-runtime/mcp-runtime/issues/653)).
- UI replicas retain bounded schema-race retries after waiting for Postgres, preventing a fresh two-replica install from exiting on concurrent session-table creation ([#651](https://github.com/mcp-runtime/mcp-runtime/issues/651)).
- Platform Dockerfiles compile service binaries for the requested image architecture. ARM64 builds previously contained AMD64 executables, causing startup failures or unintended emulation on ARM64 nodes. Rebuild affected images to correct existing builds ([#649](https://github.com/mcp-runtime/mcp-runtime/issues/649)).
- Release manifests give Runtime images a tag tied to the full source commit. `update --build` rebuilds those images from a clean checkout of that commit even when the tag exists, preventing a stale registry tag from silently supplying an older build. Same-release image tags compare as the same release version during update ([#644](https://github.com/mcp-runtime/mcp-runtime/issues/644)).
- `server deploy` reports an operator rejection on the next poll with its status message and false condition reason instead of waiting for the five-minute timeout. Pending timeouts include the last observed condition ([#642](https://github.com/mcp-runtime/mcp-runtime/issues/642)).

ARM64 installations must rebuild the affected platform images from this release.
For the hosted reference platform, follow the documented backup, fresh setup,
restore, and verification procedure in [Reference Deployment](docs/reference-deployment.md);
retain the external identity provider data and TLS state.

## [0.6.3] - 2026-10-06

### Fixed

- The operator receives a named, namespace-scoped permission to patch the bundled MCP Auth Deployment when server OAuth resources or scopes change. `cluster operator-rbac apply` repairs existing installations without changing images, Secrets, or other workloads. The hosted release workflow runs this repair before updating and checks the effective EndpointSlice, Secret, and MCP Auth permissions. `cluster doctor` now detects missing EndpointSlice informer access ([#634](https://github.com/mcp-runtime/mcp-runtime/pull/634)).
- Fresh setup attaches the platform registry pull Secret to a bundled MCP Auth Deployment that uses a private platform image. `cluster doctor` reports platform Deployments that pull from the platform registry without a pull Secret ([#627](https://github.com/mcp-runtime/mcp-runtime/pull/627)).
- `server build image` keeps an explicit team repository from tenant metadata and rejects ambiguous unscoped repositories for accounts in multiple teams. It prints the chosen repository before Docker runs, preventing an image built for one team from silently being deployed to another ([#640](https://github.com/mcp-runtime/mcp-runtime/pull/640)).
- Published servers receive the configured Analytics ingest URL when the runtime API creates their credentials, including the legacy configuration key on existing installations. An explicit server URL is preserved ([#641](https://github.com/mcp-runtime/mcp-runtime/pull/641)).

Existing installations can repair operator permissions with `cluster operator-rbac apply` from this release's source checkout. The bundled MCP Auth pull Secret is attached by a fresh setup; `mcp-runtime update` changes images only.

## [0.6.2] - 2026-10-06

### Fixed

- The hosted platform deploy workflow rolls out MCP Auth from its public image. It previously re-tagged the image into the platform registry, which the `mcp-auth-server` Deployment cannot pull without a pull secret. The rollout then hit `ImagePullBackOff` and rolled back ([#621](https://github.com/mcp-runtime/mcp-runtime/pull/621)).
- The `mcp-ingest` readiness probe allows 3s, which is longer than the 2s Kafka check behind `/ready`. Before, slow Kafka connections showed up as probe timeouts instead of a clean not-ready response ([#621](https://github.com/mcp-runtime/mcp-runtime/pull/621)).
- Setup creates the platform registry pull Secret in `mcp-log-collector`, where the promtail DaemonSet already referenced it. This removes `FailedToRetrieveImagePullSecret` warnings and lets a mirrored promtail image be pulled ([#621](https://github.com/mcp-runtime/mcp-runtime/pull/621)).

`mcp-runtime update` preserves probes and Secrets, so the ingest and promtail fixes take effect on a fresh `mcp-runtime setup`. No configuration changes are required.

## [0.6.1] - 2026-10-06

### Added

- MCP server manifests can set `auth.scopes` per resource. The operator passes those scopes to MCP Auth, while resources without an explicit list retain MCP Auth's read-only default. `mcp-runtime cluster mcp-auth-connector apply` updates the selected identity-provider connector without replacing its credential Secret ([#620](https://github.com/mcp-runtime/mcp-runtime/pull/620)).

### Changed

- The bundled authorization server is MCP Auth 0.4.4. Reference connector configuration no longer carries `mcp_scopes`; move any required write scope into each server's `auth.scopes` before updating the platform ([#620](https://github.com/mcp-runtime/mcp-runtime/pull/620)).

## [0.6.0] - 2026-10-06

This release removes the "Sentinel" name, renames `mcp-runtime sentinel` to
`mcp-runtime ops`, makes `mcp-runtime status` an authenticated platform API
check, adds opt-in native registry authentication, and fixes team account
creation, access tables, image uploads, and port-changing rollouts. Several
changes are breaking. There is no in-place upgrade from 0.5.x: back up,
run a fresh `mcp-runtime setup`, restore required data, and verify; see
**Upgrading from 0.5.x** below.

### Changed

- **Breaking:** the "Sentinel" name is removed from the product. `setup --without-sentinel` and `MCP_WITHOUT_SENTINEL` become `--without-platform-stack` and `MCP_WITHOUT_PLATFORM_STACK`, and the hidden `--without-analytics` alias is gone. The operator and CLI read only `MCP_ANALYTICS_INGEST_URL` (`MCP_SENTINEL_INGEST_URL` is no longer read). The Traefik middleware guarding `/grafana` is renamed `platform-admin-auth`. `pkg/sentinel` becomes `pkg/platformstack`, `cluster doctor` checks are named "platform …", and the UI is titled "MCP Runtime Control Plane". The operator no longer rewrites analytics or OTLP URLs that point at the removed combined namespace, and setup no longer guards against it. Apply with a fresh setup on the reference platform; setup writes the new env var and middleware name.
- `mcp-runtime status` makes one authenticated platform API readiness check with a five-second timeout and returns a failure exit code for missing or rejected credentials and unavailable APIs. Workload and server inventories remain available through `cluster status`, `ops status`, and `server list`. QA checks status using its isolated saved login after authentication.
- Release development follows a pre-customer policy: breaking changes may use a backed-up fresh setup and tested recovery of the hosted reference platform, without legacy compatibility layers or general upgrade infrastructure. Release instructions must cover required data, identity-provider backups, recovery, and verification; customer migration commitments will be defined when the first external customer is onboarded.
- Documentation sections use descriptive names and start with audience and reading-path overviews. Getting Started separates hosted, self-hosted, and contributor paths; Server and Client Guides connects publishing, access, and client setup. Deployment and Operations groups installation, the public reference, and maintenance. Development and Testing and Implementation Details use shorter grouped menus. The home page consolidates repeated guide lists; existing page URLs and heading anchors remain available. Platform Installation owns reusable setup and enterprise certificate instructions, with Cluster Provisioning handing off once infrastructure is ready.
- Deployment documentation uses distribution-neutral names: `reference-deployment.md` covers Runtime and its external identity provider, while `cluster-provisioning.md` describes the reference cluster with K3s as the worked distribution choice. Navigation, indexes, and operational links follow the new names; published URLs redirect and existing section anchors remain available. The reference guide separates configuration, installation and updates, identity-provider setup, backups and recovery, and verification, and clarifies that Keycloak DNS and backups belong to its separate VM.

### Removed

- The checked-in Go Package Reference page and its generator are removed; contributors use the hosted [pkgsite](https://docs.pkg.mcpruntime.org/github.com/mcp-runtime/mcp-runtime) or `go doc`, and the generated-file drift checks now cover only CRDs and manifests. The `Staging E2E (Remote Cluster)` workflow and `test/e2e/staging-remote.sh` are removed: Staging E2E runs only on the disposable VM through `Staging E2E (Disposable VM)`.
- **Breaking:** `mcp-runtime sentinel` is renamed to `mcp-runtime ops` (`ops status`, `ops logs`, `ops events`, `ops port-forward`, `ops restart`, `ops grafana`). The old name has no alias; update scripts and runbooks that call `mcp-runtime sentinel`.

### Fixed

- Registry image pushes can extend upload deadlines through request logging and metrics middleware, allowing uploads beyond the server's default timeout; unsupported deadline extensions are logged ([#615](https://github.com/mcp-runtime/mcp-runtime/issues/615)).
- Port-transition promotion reads candidate pods directly from the API instead of starting a Pod informer the operator RBAC cannot watch, so promotion no longer acts on a stale pod view ([#617](https://github.com/mcp-runtime/mcp-runtime/issues/617)).
- MCPServer port-changing rollouts retain the existing Service route until a Ready candidate declares the new listener, use a zero-unavailable rollout during the transition, and select only compatible pods after switching. Gateway network policies resolve the named listener per pod so retained ports stay reachable. Readiness requires current Deployment replicas and ready EndpointSlices on the requested port ([#533](https://github.com/mcp-runtime/mcp-runtime/issues/533)). The bundled Traefik egress policy still permits only its configured backend ports; allow a custom listener there before rolling it out ([#618](https://github.com/mcp-runtime/mcp-runtime/issues/618)).
- Access control tables use consistent column widths, wrap long subject identifiers within their cells, and keep status actions usable without squeezing grant and server names ([#606](https://github.com/mcp-runtime/mcp-runtime/issues/606)).
- Team account creation preserves validation and conflict messages, creates accounts and memberships atomically, and offers an existing-user membership form without changing their password. Duplicate emails no longer expose database errors; temporary passwords require at least eight characters ([#605](https://github.com/mcp-runtime/mcp-runtime/issues/605)).
- `mcp-runtime cluster doctor` reports the underlying kubectl/API error and stops dependent checks when the cluster cannot be queried ([#591](https://github.com/mcp-runtime/mcp-runtime/issues/591)).
- Gateway-enabled OAuth apps receive the derived issuer and public resource audience, and the TypeScript example listens on the reconciled upstream path while retaining bearer validation. Apps that validate tokens themselves now need network access to the issuer's JWKS endpoint even when the gateway is enabled; the Go example exits at startup if it cannot reach it ([#532](https://github.com/mcp-runtime/mcp-runtime/issues/532)).

### Security

- Add opt-in native Distribution authentication with `registry enable-auth`: repository-scoped five-minute tokens, namespace-bound read-only node credentials, trusted publication helpers, legacy copied-admin-key rotation with resumable recovery, and ClusterIP-only exposure. Activation requires updated API images and an external/public platform-api bootstrap image ([#531](https://github.com/mcp-runtime/mcp-runtime/issues/531)).
- Fresh cert-manager installs use v1.21.2 instead of the retired v1.16.2; TLS doctor checks flag unsupported Kubernetes/version pairs and inconsistent controller/webhook/cainjector versions. Existing installations remain unchanged and require staged minor upgrades with certificate/Secret backups ([#534](https://github.com/mcp-runtime/mcp-runtime/issues/534)).
- HTTPS registry overlays no longer expose the unauthenticated backend through NodePort 32000. Before upgrading, migrate any node mirrors using that port to the supported HTTPS pull endpoint and verify CA trust and fresh pulls. HTTP lab overlays retain their NodePort. Native authentication is available through `registry enable-auth` ([#531](https://github.com/mcp-runtime/mcp-runtime/issues/531)).

### Upgrading from 0.5.x

Follow the release deployment model (backup → fresh setup → restore → verify):

1. Back up the platform Postgres database, registry images, required Secrets
   and certificates, and the separately hosted identity provider's realm data
   and TLS state.
2. Update automation and runbooks: `mcp-runtime sentinel` → `mcp-runtime ops`;
   `setup --without-sentinel` / `MCP_WITHOUT_SENTINEL` →
   `--without-platform-stack` / `MCP_WITHOUT_PLATFORM_STACK`;
   `MCP_SENTINEL_INGEST_URL` → `MCP_ANALYTICS_INGEST_URL`; Traefik references to
   `sentinel-admin-auth@file` → `platform-admin-auth@file`. Run
   `mcp-runtime auth login` before `mcp-runtime status`, which now needs a
   saved login.
3. Move any node registry mirror that used NodePort 32000 on an HTTPS install to
   the registry ingress host. Make sure OAuth apps behind the gateway can reach
   their issuer's JWKS endpoint.
4. Run a fresh `mcp-runtime setup` from this release, restore the backed-up
   data, then verify login, image push and pull, server deployment, agent
   enrollment, grants and sessions, allowed and denied tool calls, and
   audit/observability.

## [0.5.2] - 2026-10-05

### Changed

- The reference deployment's demo Keycloak identity provider runs as a separate Docker/Caddy service with its own Let's Encrypt certificate, so a Runtime namespace reset does not remove it. K3s backups no longer include its old Kubernetes Secrets; back up Keycloak's realm data and Caddy state on the Buddy VM separately before recovery ([#589](https://github.com/mcp-runtime/mcp-runtime/pull/589)).
- Pre-release Regression uses Staging E2E as its only cluster suite, avoiding repeated Kind tenant/org/public runs and cache replay. Static, unit, integration, service, benchmark, and security checks remain; Kind QA stays in PR CI ([#588](https://github.com/mcp-runtime/mcp-runtime/pull/588)).

### Fixed

- The reference deployment includes a tracked, non-secret Keycloak connector configuration with public HTTPS token and JWKS endpoints. Setup reruns using that configuration preserve the working login endpoints after the identity provider moves to its separate VM; the client secret remains supplied through the deployment environment ([#589](https://github.com/mcp-runtime/mcp-runtime/pull/589)).

## [0.5.1] - 2026-10-04

### Changed

- CLI installation on macOS/Linux reports each step with terminal colors and download progress, bounds stalled transfers, and explains download or destination failures. Set `NO_COLOR` to disable colors ([#586](https://github.com/mcp-runtime/mcp-runtime/pull/586)).
- Documentation starts with hosted and self-hosted paths, followed by task guides, operations, concepts, and reference. Self-hosting instructions distinguish release installs from source builds and avoid an extra unconfigured setup run. Pages use descriptive filenames, with redirects preserving published URLs ([#586](https://github.com/mcp-runtime/mcp-runtime/pull/586)).

## [0.5.0] - 2026-10-02

This release moves the platform into owner namespaces. There is no in-place
upgrade from 0.4.x; see the migration note under **Changed**.

### Added

- Setup ends with an operational smoke gate: nodes Ready, Bound PVCs, no Pending blockers, Postgres, platform-api `/health` and `/ready`, platform rollout health, and an authenticated API probe. A failure fails setup; use `mcp-runtime cluster diagnostics` for deeper follow-up.
- `mcp-runtime sentinel grafana check` (read-only) detects when Grafana's persisted admin account rejects the password in `mcp-grafana-credentials`, and tells Grafana login apart from the platform ingress gate. `sentinel grafana reset-admin-password --yes` runs only on detected drift, backs up the Grafana database first, passes the password over stdin inside the pod, and verifies access ([#500](https://github.com/mcp-runtime/mcp-runtime/issues/500)).
- `cluster doctor` reports `sentinel Grafana provisioning` drift when the `mcp-server` dashboard uid, the `prometheus` datasource uid, or the Grafana provisioning mounts are missing, instead of surfacing only as "Dashboard not found" or "Data source not found" from server-card links ([#543](https://github.com/mcp-runtime/mcp-runtime/issues/543)).
- Gateway and platform service logs include `trace_id` and `span_id` on request and failure lines. Auth rejections (401/403), policy denials, and upstream or 5xx failures mark their spans as errors with a safe reason. OTLP export failures are logged and counted in `mcp_otel_internal_errors_total`, and `/health`, `/ready`, and `/metrics` probes are no longer traced ([#498](https://github.com/mcp-runtime/mcp-runtime/issues/498)).
- Prometheus scrapes the OTel collector, Loki, Tempo, Promtail, itself, and opt-in annotated Services in `mcp-platform` and `mcp-observability`. It ships coverage rules (required target absent or down, intentionally uninstrumented workloads) and OAuth-failure, gateway analytics-drop, and collector export-failure alerts. Gateways export a bounded `mcp_gateway_oauth_outcomes_total{outcome}` counter, and Grafana has a "Scrape Coverage" dashboard. The bundled `mcp-auth-server` is listed as not instrumented; its OAuth failures show through the gateway counter ([#497](https://github.com/mcp-runtime/mcp-runtime/issues/497)).
- The UI Deployment runs two replicas with `UI_SESSION_STORE=postgres`. Session rows live in Postgres, encrypted with `UI_SESSION_ENCRYPTION_KEY` from `mcp-ui-credentials`, so login and admin-check work across pods ([#257](https://github.com/mcp-runtime/mcp-runtime/issues/257)).
- One-command macOS, Linux, and Windows CLI installers (`install.sh`, `install.ps1`), linked from Getting Started and Quickstart. They detect the platform and install the matching release binary to a user-local directory; the Windows installer also adds that directory to the user's `PATH`.
- Self-hosted Go package browsing for the root, service, and example modules at `docs.pkg.mcpruntime.org`, linked from the docs site ([#574](https://github.com/mcp-runtime/mcp-runtime/pull/574), [#577](https://github.com/mcp-runtime/mcp-runtime/pull/577)).
- A platform regression coverage index (`docs/contributor/regression-index.yaml`) maps incidents to regression checks. CI fails on an unmapped incident or an expired waiver ([#546](https://github.com/mcp-runtime/mcp-runtime/issues/546)).

### Changed

- **Breaking: owner namespaces.** A clean `mcp-runtime setup` installs the operator in `mcp-runtime`; platform-api, runtime-api, UI, the platform gateway, and Postgres in `mcp-platform`; the event pipeline and telemetry in `mcp-observability`; and Promtail in `mcp-log-collector`. MCP servers stay in `mcp-servers`, `mcp-servers-org`, `mcp-servers-public`, or `mcp-team-{slug}`. See `docs/namespaces.md` ([#548](https://github.com/mcp-runtime/mcp-runtime/issues/548), [#573](https://github.com/mcp-runtime/mcp-runtime/pull/573)).
  **Migration from 0.4.x:** setup does not move or remove the old `mcp-sentinel` namespace. Back up the public TLS Secret and any OIDC or admin bootstrap Secrets, delete `mcp-sentinel` (this deletes the Postgres, Kafka, and ClickHouse data stored there: users, teams, API keys, and analytics), run `mcp-runtime setup`, and restore the certificate as `mcp-platform-tls` in `mcp-platform`. `hack/deploy/mcpruntime-org/clean.sh --yes` and `setup.sh` automate the backup and restore for the reference deployment.
- Each workload reads its own credential Secret in its owner namespace (for example `mcp-platform-api-credentials`, `mcp-ui-credentials`, `mcp-grafana-credentials`). A setup rerun keeps values already stored on those Secrets, and builds `POSTGRES_DSN` for `mcp-postgres.mcp-platform.svc` only when the key is absent ([#548](https://github.com/mcp-runtime/mcp-runtime/issues/548)).
- The shared ConfigMap and PriorityClasses use the `mcp-shared-` prefix (`mcp-shared-config`, `mcp-shared-data`, `mcp-shared-services`) because more than one namespace uses them. The public platform certificate is a single `mcp-platform-tls` Secret in `mcp-platform`; Grafana and analytics-api Ingresses live beside their Services in `mcp-observability` and do not open a second ACME order.
- Setup rolls a workload only when a Secret or ConfigMap value it consumes changes, replacing blanket platform restarts ([#548](https://github.com/mcp-runtime/mcp-runtime/issues/548)).
- Recovery hardening for node pressure and eviction: Kafka, ClickHouse, and Postgres run under the `mcp-shared-data` PriorityClass and request-serving services under `mcp-shared-services`; StatefulSet PVCs are retained on delete or scale-down; ClickHouse gains requests, limits, and probes; Kafka, ClickHouse, ingest, and processor gain startup probes; and ingest and processor use `imagePullPolicy: IfNotPresent` for pinned images. Setup prunes Failed, Evicted, and orphaned Completed pods in `mcp-platform` and `mcp-observability`, and `cluster doctor` reports them as `sentinel stale pods` ([#71](https://github.com/mcp-runtime/mcp-runtime/issues/71), [#72](https://github.com/mcp-runtime/mcp-runtime/issues/72)).
- Promtail parses CRI log envelopes, discovers node-local pods across all namespaces, labels streams with `namespace`, `pod`, `container`, `app`, and `node`, and redacts bearer tokens and secret-looking JSON fields. This is intended to restore Loki coverage for MCP server and team namespaces; the original production gap is not yet confirmed fixed on a live cluster ([#496](https://github.com/mcp-runtime/mcp-runtime/issues/496)).
- Contributors: pull-request QA E2E runs Kind on a fresh GitHub runner with unique cluster names, so PRs run it in parallel, and pulls unchanged platform images from the content-hash GHCR cache. Each PR runs `smoke-auth` plus the scenarios that cover its changed paths, including service manifests, the gateway, shared API packages, and each scenario's own harness. Staging E2E on the disposable VM runs from Pre-release Regression or by hand, one run at a time, instead of on every merge. Pre-release deep mode runs the UI auth and platform API flows again. Both suites fail a clean install that still points at the old combined namespace ([#569](https://github.com/mcp-runtime/mcp-runtime/pull/569), [#576](https://github.com/mcp-runtime/mcp-runtime/pull/576)).

### Fixed

- UI replicas retry session-table creation on a concurrent Postgres catalog collision, wait for the Postgres Service name to resolve, and use a startup probe while they wait, so a two-replica start no longer crash-loops and fails setup smoke.
- Setup replaces a gateway trace endpoint or ingest URL that still names the removed combined namespace with the `mcp-observability` Service. Addresses outside that namespace are kept.
- `cluster doctor` retries transient connection errors from its in-cluster registry probe before reporting the registry unreachable. Registry doctor and in-cluster image push failures include helper-container diagnostics ([#569](https://github.com/mcp-runtime/mcp-runtime/pull/569)).
- Docs say a saved login does not see a team membership added after that login, list the example server's `whoami` tool, and state that `MCP_ADAPTER_CERTIFICATES` only turns on ingress verification of an adapter certificate; an allow-list `tools/call` stays `missing_identity` until verification is on.

### Security

- Adapter certificates require a workload-issuer approval policy. Outside `--test-mode`, setup refuses `MCP_ADAPTER_CERTIFICATES=true` unless cert-manager approver-policy is installed or `MCP_WORKLOAD_ISSUER_APPROVAL_ACK=true` acknowledges another approver. The runtime API rejects an issued certificate whose SPIFFE URI, key, usage, or lifetime differs from the submitted CSR, and its ClusterRole no longer grants `list` or `watch` on CertificateRequests. Adapter issuance stays off by default ([#538](https://github.com/mcp-runtime/mcp-runtime/issues/538)).
- Setup validates the bundled `mcp-runtime-ca` workload CA before use (key and certificate match, CA constraints, validity). Production setup fails on a missing, invalid, expired, or under-180-day CA instead of generating or accepting it; test mode still generates a missing CA and warns near expiry. Migration: production installs using `--mtls-cluster-issuer mcp-runtime-ca` must have the CA Secret in place before setup. Rotation and backup guidance is in `docs/cli-reference.md` ([#535](https://github.com/mcp-runtime/mcp-runtime/issues/535)).
- Operator Secret permissions are scoped to MCPServer namespaces, and Secret reads bypass the controller cache. Runtime-managed namespaces get a scoped binding automatically, and setup backfills existing ones. The TLS namespace grants named read and update access only to the public adapter trust bundle ([#540](https://github.com/mcp-runtime/mcp-runtime/issues/540)).
- Platform application workloads run under restricted Pod Security admission. Node log collection runs in `mcp-log-collector`, the only namespace with the hostPath exception ([#548](https://github.com/mcp-runtime/mcp-runtime/issues/548)).
- The internal registry NetworkPolicy no longer admits tenant workload namespaces (`mcp-servers*` and team namespaces), closing the unauthenticated in-cluster registry read and write path from tenant pods. Node pulls and platform publish paths are unchanged. Registry-native authentication remains a follow-up ([#531](https://github.com/mcp-runtime/mcp-runtime/issues/531)).

## [0.4.1] - 2026-09-29

### Fixed

- Setup enables the Kind/port-forward OAuth issuer backchannel (`OAUTH_INTERNAL_ISSUER_URL`) only under `--test-mode` (or an explicit env). Production setups leave it unset and clear leftovers so gateways keep using public HTTPS JWKS ([#528](https://github.com/mcp-runtime/mcp-runtime/issues/528), [#529](https://github.com/mcp-runtime/mcp-runtime/pull/529)).

### Changed

- Agent skills are consolidated into seven mode-based skills, with deterministic live checks under `hack/cluster-ops/` and ship guidance via CI + Staging E2E instead of a release-orchestrator skill ([#526](https://github.com/mcp-runtime/mcp-runtime/issues/526), [#527](https://github.com/mcp-runtime/mcp-runtime/pull/527)).

## [0.4.0] - 2026-09-29

### Added

- Role-aware agent management in the dashboard, including team filtering ([#507](https://github.com/mcp-runtime/mcp-runtime/pull/507)).
- CLI support for adding an existing platform user to a team ([#508](https://github.com/mcp-runtime/mcp-runtime/pull/508)).

### Changed

- Adapter identity comes from issued SPIFFE client certificates. OAuth is optional for certificate-authenticated MCP servers ([#494](https://github.com/mcp-runtime/mcp-runtime/pull/494)).
- Gateway observability is enabled by default, and an unset gateway policy defaults to observe ([#511](https://github.com/mcp-runtime/mcp-runtime/pull/511)).

### Removed

- The obsolete `adapter stdio` command and its cache/configuration are removed. Migrate existing adapter commands to `adapter proxy`; use `adapter enroll` for issued client certificates ([#523](https://github.com/mcp-runtime/mcp-runtime/pull/523)).

### Fixed

- Enrollment preserves HTTPS server roots while configuring mTLS client identity ([#523](https://github.com/mcp-runtime/mcp-runtime/pull/523)).
- The operator waits for TLS Secrets before creating Traefik mTLS routes ([#513](https://github.com/mcp-runtime/mcp-runtime/pull/513)).
- Public registry certificate issuance and renewals allow only Traefik to reach ACME HTTP-01 solver pods through the registry default-deny policy ([#523](https://github.com/mcp-runtime/mcp-runtime/pull/523)).
- Setup pulls republished `latest` service images instead of reusing stale local images ([#509](https://github.com/mcp-runtime/mcp-runtime/pull/509)).
- Standalone MCP servers no longer display gateway-only metrics ([#493](https://github.com/mcp-runtime/mcp-runtime/pull/493)).
- Staging validation waits for newly enrolled session policy and recovers from k3s installer endpoint failures using a pinned official fallback ([#523](https://github.com/mcp-runtime/mcp-runtime/pull/523)).

### Security

- CLI login prompts securely for passwords ([#495](https://github.com/mcp-runtime/mcp-runtime/pull/495)).

## [0.3.2] - 2026-09-27

### Added

- Targeted platform updates through `mcp-runtime update`, including embedded CRD updates and `--build` to build/push missing component images before rollout ([#491](https://github.com/mcp-runtime/mcp-runtime/pull/491)).

[Unreleased]: https://github.com/tavric-labs/mcp-runtime/compare/v0.26.1...HEAD
[0.26.1]: https://github.com/tavric-labs/mcp-runtime/compare/v0.26.0...v0.26.1
[0.26.0]: https://github.com/tavric-labs/mcp-runtime/compare/v0.25.0...v0.26.0
[0.25.0]: https://github.com/tavric-labs/mcp-runtime/compare/v0.24.1...v0.25.0
[0.24.1]: https://github.com/tavric-labs/mcp-runtime/compare/v0.24.0...v0.24.1
[0.24.0]: https://github.com/tavric-labs/mcp-runtime/compare/v0.23.0...v0.24.0
[0.23.0]: https://github.com/tavric-labs/mcp-runtime/compare/v0.22.0...v0.23.0
[0.22.0]: https://github.com/tavric-labs/mcp-runtime/compare/v0.21.0...v0.22.0
[0.21.0]: https://github.com/tavric-labs/mcp-runtime/compare/v0.20.0...v0.21.0
[0.20.0]: https://github.com/tavric-labs/mcp-runtime/compare/v0.19.0...v0.20.0
[0.19.0]: https://github.com/tavric-labs/mcp-runtime/compare/v0.18.0...v0.19.0
[0.18.0]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.17.0...v0.18.0
[0.17.0]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.16.1...v0.17.0
[0.16.1]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.16.0...v0.16.1
[0.16.0]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.15.0...v0.16.0
[0.15.0]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.14.2...v0.15.0
[0.14.2]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.14.1...v0.14.2
[0.14.1]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.14.0...v0.14.1
[0.14.0]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.13.1...v0.14.0
[0.13.1]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.13.0...v0.13.1
[0.13.0]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.12.1...v0.13.0
[0.12.1]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.12.0...v0.12.1
[0.12.0]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.11.1...v0.12.0
[0.11.1]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.11.0...v0.11.1
[0.11.0]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.10.0...v0.11.0
[0.10.0]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.8.1...v0.9.0
[0.8.1]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.8.0...v0.8.1
[0.8.0]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.7.2...v0.8.0
[0.7.2]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.7.1...v0.7.2
[0.7.1]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.7.0...v0.7.1
[0.7.0]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.6.6...v0.7.0
[0.6.6]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.6.5...v0.6.6
[0.6.5]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.6.4...v0.6.5
[0.6.4]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.6.3...v0.6.4
[0.6.3]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.6.2...v0.6.3
[0.6.2]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.6.1...v0.6.2
[0.6.1]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.6.0...v0.6.1
[0.6.0]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.5.2...v0.6.0
[0.5.2]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.5.1...v0.5.2
[0.5.1]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.5.0...v0.5.1
[0.5.0]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.4.1...v0.5.0
[0.4.1]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.4.0...v0.4.1
[0.4.0]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.3.2...v0.4.0
[0.3.2]: https://github.com/mcp-runtime/mcp-runtime/compare/v0.3.0...v0.3.2
