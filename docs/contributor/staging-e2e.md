# Staging E2E on the disposable VM

Staging E2E exercises the full production install path using
`setup --strict-prod`, public TLS, the bundled HTTPS registry, the platform
API/UI, tenants, grants, adapters, and analytics on a dedicated **disposable** VM whose
hostnames live under `*.e2e.mcpruntime.org`. It is intentionally separate from
QA E2E, which uses a local Kind test-mode cluster. Staging was previously called
"Production E2E"; the name changed
because it never touches the production cluster.

**Audience:** maintainers and release owners who dispatch, debug or extend the
staging suite. **Prerequisites:** access to the repository's GitHub Actions
(`gh` CLI for manual dispatch) and the disposable VM's secrets; contributors
without them rely on QA E2E instead. Do not run the suite from a workstation or
against any machine that is not the disposable VM. **Reading order:**
[Runner](#runner), [Safety](#safety-the-disposable-target-guard),
[Configuration](#configuration), [Workflow inputs](#workflow-inputs),
[Stages and evidence](#stages-and-evidence), [Running it](#running-it).

## Runner

Pre-release Regression also builds all distributed CLI targets (Linux and macOS
on amd64/arm64, plus Windows amd64) through the same reusable workflow as the
release. These build checks complement the Linux staging journey and must pass
before publishing a release; staging alone does not prove Windows compilation.

The `Staging E2E (Disposable VM)` workflow packages the checkout, copies it to
the disposable VM, and runs `test/e2e/staging-vm.sh` there over SSH, so the CLI
runs next to k3s. The assertions, the target guard, and the stage runner live
in `test/e2e/lib/staging.sh`. The workflow holds one concurrency group so only
one run drives the VM at a time.

The critical `audience-isolation` stage logs in through the real platform
gateway, checks direct runtime/analytics rejection via temporary read-only
port-forwards, verifies single-audience exchange and replay denial, and uses
the same source token through the CLI and password-backed UI session proxy.
It needs the configured admin email/password and stops every temporary
port-forward. Token values are kept out of its logs and artifacts. For OAuth
acceptance, dispatch with `with-mcp-auth=true` to enable `E2E_WITH_MCP_AUTH`
after sourcing the preserved VM environment. The default inherits that
environment and neither choice rewrites provider credentials/backups. A skipped OIDC stage is not
evidence that OAuth login works.

The critical `workspace-browser` stage runs before account deactivation and
teardown. It uses headless Chromium in the official Playwright
`v1.64.1-noble` image, pinned to
`sha256:7852dc5a7d72f5fe458a597d690f6c42fbc8e9e26ddfa95f8e6ef552558d9bbf`
(reviewed 2026-10-17). The image supplies browsers and OS dependencies;
`npm ci --ignore-scripts` installs the frontend's locked Playwright package
inside the disposable container. See the [official Docker instructions](https://playwright.dev/docs/docker).
When the frontend Playwright lock changes, review and update this image pin
and the version check in `test/e2e/lib/staging-workspace-browser.sh` together.

The browser signs in through the supported password UI as the configured
administrator and the multitenancy fixture's CLI-created owner/member. It
checks actual membership/server counts, scoped owner management, member
denial, platform totals, back/forward/refresh, isolated section outages,
390-pixel layout and logout. Platform requests use the real backend except for
the explicitly labelled outage responses. Without multitenancy
fixtures the stage reports `skipped`, which is not workspace acceptance.

Generated passwords reach the driver only through stdin. The container
receives no password arguments/environment, browser state, traces or HARs.
Artifacts under `workspace-browser/` contain screenshots and a JSON record of
checks, request paths/statuses, console errors and mobile bounds; they omit
credentials, headers and response bodies. The workflow passes the packaged
checkout's `git rev-parse HEAD` as `WORKSPACE_BROWSER_CANDIDATE`, independently
of the workflow ref, so the evidence identifies the tested source. The browser refuses non-disposable
targets and permits external requests only for credential-free public Google
font assets. It first verifies the target's certificate chain and hostname
using the runner's public CA bundle, then pins that verified certificate for
Chromium. A browser run against mocked APIs is driver development evidence,
not real-platform acceptance.

This is password-flow acceptance. When Google sign-in is configured, the exact
credential-free GET script `https://accounts.google.com/gsi/client` is fulfilled
locally with empty JavaScript, recorded as `google-identity-sdk` in each role's
`stubbedAssets`. Other Google requests remain blocked. This suite does not
validate Google sign-in. Asset credential checks use Playwright's `allHeaders()`
so cookies are included in the denial check; header values are never recorded.

The workspace driver shares its membership-region, scope-disclosure and
platform-metric checks with frontend Playwright regressions through
`test/e2e/workspace_browser_views.cjs`. Keep these checks aligned with the
rendered console when changing layouts; they must still compare real API
authority and counts during the staging run.

Adapter fixtures rotate their own server namespace pull credential using
`registry enable-auth --pull-namespace` after the fixture deployments exist,
so the broker grants their exact repositories. They never reuse another
namespace's node credential; registry denial checks remain enabled.

The runner authenticates to GHCR with the workflow's short-lived
package-read token and reuses content-hash platform images when available.
The workflow passes that token over SSH stdin after the disposable-target
guard, and the runner removes its temporary Docker credentials during cleanup. Cache misses
build locally; Staging does not publish to GHCR. The workflow passes its
repository owner to the VM so staging and Kind use the same
`ghcr.io/<owner>/mcp-runtime` cache. Manual VM runs default to
`ghcr.io/tavric-labs/mcp-runtime`; an explicit `E2E_IMAGE_CACHE_REGISTRY` stays
authoritative.

After verifying the disposable target, Actions packages the matching Linux Go
toolchain and public module download cache using
`hack/ci/staging-go-deps.sh`. Every first-party module runs `go mod download`
against the official proxy with the checksum database enabled. Go authenticates
ZIPs against `go.sum` or the checksum database before caching them; see
[Go module authentication](https://go.dev/ref/mod#authenticating). Local
`replace` modules are repository source, rather than public archive inputs.
The workflow rejects tracked source changes after download, and the packer uses
`go clean -modcache` for its private, read-only module cache during cleanup.
The packaging step also runs the real-Go local-replacement regression.
The archive omits machine configuration, credentials, extracted module sources
and build caches. It is transferred over the existing pinned-host-key SSH
connection, checked against its SHA-256 digest, and validated for unsafe archive
members and toolchain version/architecture before use. The VM uses the bundle
only in that run's work directory, records the cache/toolchain for later stages,
and removes the inputs during teardown. Manual runs without
`E2E_GO_DEPS_ARCHIVE` retain normal toolchain discovery and module access.
This permits dependency-aware image hashing and host-built tenant sample
binaries (`multitenancy`) when the VM cannot download module ZIPs or pull
`gcr.io/distroless`. A platform cache miss that builds an image inside Docker
still requires module source access from that container; warm image caches
remain useful and all image-hash and acceptance checks still apply.
Release Staging waits for the Pre-release Regression run on the same commit to
pass its static, unit and service checks and for its required Kind matrix to
build and publish those content-hash images before any cell uses the VM,
including after a Go toolchain change.
Pull-request QA E2E does not
use GHCR: it keeps one local `:latest` image per component on the VM and
compares the next checkout to that image's content-hash label. Set
`E2E_IMAGE_CACHE=0` for a Staging run that must rebuild every platform image.

Setup publishes each platform image to the bundled registry through a
`registry-pusher` helper pod and deletes that pod afterwards. The helper's
shell ignores SIGTERM, so each delete waited out the default 30-second
termination grace period after its push had already completed: about 31 idle
seconds per image and nine images per cell, while every image was already a
cache hit. The runner therefore exports `MCP_HELPER_POD_TERMINATION_GRACE=1s`,
which sets the helper pod's `terminationGracePeriodSeconds`. The deletion stays
graceful (the value is rounded up to whole seconds and is never zero), and the
images, registry credentials, NetworkPolicy label and push path are unchanged.
The CLI leaves the field unset unless the variable is set, so installs outside
this runner keep the Kubernetes default. Put
`MCP_HELPER_POD_TERMINATION_GRACE=0s` in `e2e.env` to run a cell with the CLI
default.

## Safety: the disposable-target guard

The suite installs and uninstalls k3s, prunes unused Docker images, and wipes
kubelet/CNI state. It must never run against the live production install
(`platform.mcpruntime.org`, `registry.mcpruntime.org`, `mcp.mcpruntime.org`,
`auth.mcpruntime.org`). Before anything is copied to or run on the VM, the
workflow runs `test/e2e/staging-target.sh check`, and the runner repeats the
check before its first destructive action. The guard refuses unless:

1. every E2E hostname ends in `.e2e.mcpruntime.org`
   (`E2E_DISPOSABLE_DOMAIN_SUFFIX` overrides it for another disposable zone;
   a suffix equal to, or a parent of, the production domain is rejected);
2. no E2E hostname, the VM host, or (on the VM) any local address resolves to
   an address that a production hostname resolves to. Production addresses are
   derived by DNS at run time and never stored in the repository; if the
   production names cannot be resolved the guard fails closed;
3. the E2E hostnames resolve to the VM host being wiped; and
4. the VM carries `/var/lib/mcp-runtime-e2e-backup/DISPOSABLE`, whose first
   line is `mcp-runtime-disposable-e2e-vm` and which records the VM hostname
   and the disposable suffix. A marker for another hostname or suffix, or on a
   machine named like a production host (`devbox` by default), is rejected.

The marker is created only by an explicit, one-time bootstrap on a freshly
provisioned disposable VM, after the same DNS checks pass:

```bash
E2E_VM_HOST=<vm-address> E2E_CONFIRM_DISPOSABLE_VM=<vm-address> \
  bash test/e2e/staging-target.sh bootstrap
```

or, from CI, by dispatching the workflow once with
`bootstrap-disposable-marker=true`. Never bootstrap a machine that is not the
disposable E2E VM, and never set the guard escape hatches
(`E2E_GUARD_ALLOW_UNRESOLVED_PRODUCTION`, `E2E_GUARD_ALLOW_VM_DNS_MISMATCH`)
in CI.

## Configuration

The workflows require these GitHub Actions secrets:

| Secret | Meaning |
| --- | --- |
| `E2E_VM_HOST` | Dedicated disposable VM hostname or address |
| `E2E_VM_USER` | SSH user with permission to install k3s |
| `E2E_VM_PASSWORD` | SSH password for that VM |
| `E2E_VM_KNOWN_HOSTS` | Pinned `known_hosts` line(s) for the VM SSH host key |
| `E2E_ACME_EMAIL` | Email passed to the TLS/ACME setup on the disposable VM |

The VM needs the wildcard DNS record `*.e2e.mcpruntime.org` pointing at it;
the fresh-certificate stage also relies on the wildcard for its unique
`run-<id>.e2e.mcpruntime.org` host.

Populate `E2E_VM_KNOWN_HOSTS` from a host-key fingerprint verified against the
VM provider console, for example `ssh-keyscan -H <verified-vm-host>`. The
workflow rejects unknown or changed host keys and never uses host-key bypasses.

The workflow ensures `E2E_ACME_EMAIL` is present in the VM backup environment
file without overwriting the certificate or identity-provider backup. Keep
the remaining E2E-only values in `/var/lib/mcp-runtime-e2e-backup/e2e.env`,
outside the checkout and outside every cleanup path:

```bash
E2E_ACME_EMAIL=operations@example.com
E2E_PLATFORM_API_TOKEN=replace-with-an-e2e-only-admin-key
E2E_WITH_MCP_AUTH=1
E2E_MCP_AUTH_ISSUER_URL=https://auth.e2e.mcpruntime.org/mcp-auth
E2E_MCP_AUTH_CONNECTOR=keycloak
E2E_MCP_AUTH_CONNECTORS_FILE=/var/lib/mcp-runtime-e2e-backup/connectors.json
E2E_MCP_AUTH_SIGNING_KEY_SECRET=mcp-auth-signing-key
# Public mode requires browser login even when bundled MCP Auth is disabled.
GOOGLE_CLIENT_ID=replace-with-the-configured-browser-client-id
# Optional: exercise a Keycloak password grant for a test user.
E2E_OIDC_TEST_CLIENT_ID=...
E2E_OIDC_TEST_USERNAME=...
E2E_OIDC_TEST_PASSWORD=...
```

`E2E_PLATFORM_API_TOKEN` is optional. If it is absent or rejected, the runner
uses the first `ADMIN_API_KEYS` value generated by setup. The platform admin
password is generated on first run and persisted in `e2e.env`.

`E2E_MTLS_CLUSTER_ISSUER` defaults to `mcp-e2e-workload`. Before strict setup,
the guarded VM runner installs cert-manager, restores the public TLS snapshot,
and creates a separate one-year workload CA. It installs approver-policy,
disables the default auto-approver, and proves allowed runtime API issuance,
foreign-domain denial and unapproved issuance by an unrelated caller before
acknowledging the approval gate. The disposable signing key stays outside
uploaded artifacts and is removed with the VM cluster; this fixture is not a
production PKI provisioning procedure. The registry root is preserved separately.
Setup then runs with
`--mtls-cluster-issuer`. Adapter certificates are an opt-in platform feature
on gateway MCPServer routes (OAuth optional), so the runner also exports
`MCP_ADAPTER_CERTIFICATES=true`, `MCP_TRUST_DOMAIN` (default
`e2e.mcpruntime.org`; override with `E2E_ADAPTER_TRUST_DOMAIN`), and
`MCP_DEFAULT_INGRESS_TLS_SECRET_NAMESPACE=mcp-platform` before setup. Path routes
share `mcp.e2e.mcpruntime.org`, so the operator keeps one Traefik `default`
TLSOption in that namespace that requests, but never requires, a client
certificate. The adapter-enrollment stage always proves cert-only HTTPS
access (omit `spec.auth`). Set `E2E_MCP_OAUTH_ACCESS_TOKEN` to also exercise
OAuth + certificate on a second pair of servers. Set
`E2E_ADAPTER_CERTIFICATES=0`, or `E2E_MTLS_CLUSTER_ISSUER` to an empty value,
to skip the adapter-enrollment stage.

The granted-tool probe waits up to `STAGING_ADAPTER_POLICY_WAIT_SECONDS`
(default 240 seconds) for projected policy updates and the gateway's 5–7 second
reload interval. Only HTTP 403 `no_matching_grant` is retried; success requires
an HTTP 200 MCP `pong` result. Identity errors and explicit tool denials fail
immediately. Timeout diagnostics include the rendered revision and an attempted
TLS-verified read of the active gateway `/config/status` through a local
read-only port-forward.

The connector name is only an E2E configuration choice. MCP Runtime's auth
server is provider-agnostic; Keycloak gives the test an isolated OIDC issuer
and test user.

The connector file supplies the upstream provider's HTTPS issuer and endpoints;
`E2E_MCP_AUTH_ISSUER_URL` identifies the bundled server itself. Keep connector
credentials in the private VM environment and use `client_secret_env` references
in the file. The guarded runner provisions a dedicated RSA signing-key fixture
before setup when MCP Auth is enabled, preserving a restored Secret if present.
Its private PEM stays in the backup directory, outside uploaded run artifacts,
and is reused across disposable cluster resets. Browser login can instead use
`OIDC_ISSUER` and `OIDC_AUDIENCE`; see the setup browser-login requirements.

## Workflow inputs

| Input | Default | Effect |
| --- | --- | --- |
| `platform-mode` | `org` | Platform mode under test (`org` or `public`); overrides the preserved VM value for this run |
| `mcp-auth-mode` | `inherit` | `enabled` or `disabled` for release matrices; `inherit` keeps the preserved VM settings |
| `with-mcp-auth` | `false` | Enable bundled MCP Auth for this run (sets `E2E_WITH_MCP_AUTH`); `false` preserves the VM configuration |
| `run-multitenancy` | `true` | Multi-team build/push/deploy, grants, adapter calls, governance deny paths, tenant analytics |
| `fresh-certificate` | `false` | Issue a brand-new staging certificate for `run-<id>.e2e.mcpruntime.org`, serve it through Traefik, and verify it; routine runs reuse the TLS snapshot |
| `bootstrap-disposable-marker` | `false` | One-time marker bootstrap (see above) |

The runner uses the Let's Encrypt **staging** CA by default (`E2E_ACME_STAGING=1`).
The production CA allows five certificates per exact set of identifiers per
week; staging exercises the identical ACME order, HTTP-01 challenge, and
cert-manager path with far higher limits. The runner installs the staging roots
into the VM trust store before k3s starts (containerd needs them to pull from
the registry), so every HTTPS check verifies the chain properly instead of
using `curl -k`.
Use `fresh-certificate` sparingly and `E2E_ACME_STAGING=0` only for an
occasional production-CA run.

To keep a disposable VM on publicly trusted certificates, set
`E2E_ACME_STAGING=0` and `E2E_ACME_EMAIL` in its preserved `e2e.env`.
Leave `fresh-certificate=false`: cleanup snapshots the registry and platform
certificate Secrets outside the wiped paths, and the next setup restores them
before cert-manager runs. Switching from the staging CA requires production
issuance once; subsequent runs reuse valid certificates. Backup reuse avoids
routine issuance, but renewal and a lost or incomplete snapshot can still
require new ACME orders and are subject to Let's Encrypt limits.

## Stages and evidence

Every run writes per-stage logs to `stages/NN-<stage>.log`, a `summary.json`
and `summary.md` with pass/fail/skip per stage (also appended to the GitHub
job summary), and always collects `diagnostics/` (nodes, pods, events,
describe, per-deployment logs, certificates/orders/challenges, ClusterIssuers,
ingress and Traefik CRs, Secret names only, and the served public
certificates). A failed stage prints the likely cause and the artifact to open
first; a failed critical stage skips the stages that depend on it.
The run ends with a `[staging-vm] stage summary` listing every stage's
duration. Setup and the post-setup diagnostics are otherwise silent while they
wait, so the runner adds two finer timings: `setup timing: <phase> took Ns`
lines (also written to `setup-timing.tsv`) for each setup step and each
`Building ... image` phase, covering that image's cache lookup or build, its
push and its helper cleanup; and one `timing: cluster diagnostics=Ns cluster
doctor=Ns cluster status=Ns` line in the `diagnostics` stage. `setup.log` keeps
the CLI's unmodified output. Compare these lines between runs before and after
changing image publication.
Session diagnostics require the token established by platform login. If setup
fails before that stage, `diagnostics/sessions.json` records an explicit skipped
reason and collection continues with Kubernetes/configuration/workload and
certificate metadata. The collector does not send an unauthenticated session
request or include token values in that reason.

| Stage | Asserts |
| --- | --- |
| `target-guard` | The disposable-target guard above |
| `disk-guard` | Enough free disk on the k3s, Docker and run-directory filesystems before the cell starts |
| `prerequisites` / `dependencies`, `go-toolchain` | Local tools; the CLI builds |
| `staging-roots` | Let's Encrypt staging roots trusted on the VM |
| `k3s`, `traefik` | Node Ready, kubeconfig reachable, disk headroom, bundled Traefik exposed |
| `doctor-before` | Advisory pre-setup `cluster doctor` |
| `restore-snapshot` | TLS snapshot restored before setup so cert-manager reuses issued certificates |
| `setup` | `setup --strict-prod --with-tls --acme-staging --registry-mode bundled-https --mtls-cluster-issuer ...` |
| `diagnostics` | Post-setup `cluster diagnostics`, `cluster doctor`, `cluster status` |
| `rollouts` | Every Deployment/StatefulSet in `mcp-runtime`, `mcp-platform`, `mcp-observability`, `mcp-log-collector`, `registry`, `cert-manager`, Traefik rolled out; no pod stuck in image pull or crash loop |
| `cluster-issuer` | ACME ClusterIssuer Ready and pointed at the staging (or production) directory |
| `certificates` | `registry/registry-cert` and `mcp-platform/mcp-platform-tls` Ready, expected issuer, SANs cover the hosts, not expiring |
| `tls-endpoints` | `openssl s_client` chain verification, hostname match, and staging issuer for platform/registry/mcp (and auth) |
| `fresh-certificate` | Gated fresh issuance for a unique host, served and verified end to end |
| `platform-login` | Admin token, `auth login`, `auth status`, `status`, `server list`, `registry info`, command help surfaces |
| `platform-api` | Admin API calls; anonymous and bad-key requests denied; admin password login (password over stdin) and wrong-password denial |
| `registry-auth` | Anonymous `/v2/`, manifest HEAD, and push denied; authenticated manifest HEAD, blob + manifest push, and pull allowed |
| `image-pulls` | Platform workloads pull from the public registry host with `mcp-runtime-registry-pull`; an in-cluster pull with the secret succeeds and one without it is refused |
| `ui` | Platform UI HTML, `/login`, security headers and plain-HTTP behavior recorded |
| `oidc` | mcp-auth discovery, authorization-server metadata, JWKS, `auth provider-check`, optional Keycloak test-user token (skipped when `E2E_WITH_MCP_AUTH` is off) |
| `adapter-enrollment` | On a cert-only gateway MCPServer (omit `spec.auth`) and a grant, `adapter enroll` issues a session-bound SPIFFE certificate; HTTPS calls through `https://mcp.e2e.mcpruntime.org/<server>/mcp` with that client certificate reach the granted tool, while an ungranted tool (403), tools/call without a certificate (401), and the same certificate on another server (401 `session_not_found`) are refused. When `E2E_MCP_OAUTH_ACCESS_TOKEN` is set for the managed Globex member and MCP resource, a second OAuth+cert pair also proves bearer requirement, wrong-audience/`session_not_found` denial, and the same grant/deny matrix. Ungranted agents are refused a session. Skipped when the ref has no `adapter enroll`, no mTLS issuer, or the operator lacks `MCP_ADAPTER_CERTIFICATES=true`. On failure, `adapter-enrollment/` holds the redacted routing, certificate, policy, and service diagnostics. |
| `multitenancy` | `hack/qa/multitenancy-test.sh`: teams/users, `server build image` -> `server push` -> `server deploy`, pull-secret checks, grants, adapter tool calls, direct-call denial, server events |
| `identity-diagnostics` | Supported read-only `cluster identity status` reports a healthy real tenant route, refuses an isolated foreign issuer/root bundle and a CA expiring within 30 days, omits certificate/Secret material, and confirms the existing route stays healthy. Creates only a unique diagnostic Secret and reserved `.invalid` route on the guarded local disposable k3s API; active roots, issuers and TLSOptions are unchanged. |
| `governance` | Granted agent session allowed; ungranted agent and forged-session tool calls denied |
| `grant-monitor` | Supported CLI grant mode changes on the CLI-created tenant fixture: a restrictive monitor grant allows `add` and records `would_deny`; the identical enforcing grant returns 403. Audit evidence must match the actual response trace, platform session, agent, server and tool. Missing identity still returns 401. Temporary grants are removed. |
| `workspace-browser` | Headless Chromium signs in as the CLI-created member/owner and configured administrator, verifies workspace memberships and authority, scoped management and member denial, complete admin totals, browser navigation, isolated section failures, 390px layout and logout. Screenshots and redacted console/path/status evidence are captured before account deactivation and teardown. Skipped when multitenancy is disabled. |
| `account-deactivation` | After other tenant checks, the supported administrator CLI deactivates the enrolled fixture user. Its saved API token is refused and its existing certificate/session is denied within five seconds; repeated cleanup returns zero counts. Skipped when this ref has no `user deactivate`. The fixture session is removed before teardown. |
| `analytics` | Analytics API stats/events and ClickHouse rows for the tenant server |
| `collect-diagnostics`, `snapshot`, `teardown` | Diagnostics, TLS snapshot refresh (kept only when complete), VM wipe confirmed |

## Snapshot and cleanup

Before uninstalling k3s, the runner refreshes the TLS snapshot on the VM with
the deployment backup helper under
`/var/lib/mcp-runtime-e2e-backup/platform-runtime/<timestamp>` and a `latest`
link. A run that never issued the public certificates keeps the
previous snapshot instead of replacing it with an empty one. The next run
restores the snapshot before setup so cert-manager reuses the certificates.
This VM-side directory is the source of truth; uploaded GitHub artifacts
contain diagnostics only.

If certificates, registry credentials, or an identity-provider installation
must survive a VM reset, place access-controlled backup material in the same
directory. The runner supports either an executable `restore.sh` hook or
declarative files below `manifests/`. Cleanup removes everything except the
backup directory: k3s with its CNI and kubelet state, unused Docker images
(`docker image prune -a`: images a running container uses, such as unrelated
projects on the same VM, are never removed, and neither are the QA content-hash
images), BuildKit cache above `E2E_DOCKER_BUILD_CACHE_MAX` (default 8GB), and
any repository or scratch directory an earlier run left behind. Running
containers and volumes are not touched.

After k3s is uninstalled, and again before it is installed, the runner calls
`/usr/local/bin/k3s-killall.sh` when present, then stops any containerd shim
that is clearly k3s's (`-namespace k8s.io` with the `/run/k3s/` socket; SIGTERM,
then SIGKILL) and unmounts leftovers under `/run/k3s`, `/var/lib/kubelet` and
`/var/lib/rancher/k3s`. Docker's shims (`-namespace moby`) are never signalled.
A shim that survives SIGKILL fails the stage. Stale shims otherwise made the
next cell's k3s service fail to start.

The `disk-guard` stage runs first. It requires at least 15 GiB free
(`E2E_MIN_FREE_GIB`) and at most 80% used (`E2E_MAX_USED_PCT`) on each
filesystem holding `/var/lib/rancher/k3s`, `/var/lib/docker` and the run
directory. If short, it prunes only suite-owned garbage (earlier
`/var/tmp/mcp-runtime-e2e-*` directories, image archives, unused Docker
images, build cache), re-measures, and otherwise fails before starting the
cell, because a cell on a nearly full disk dies of kubelet DiskPressure. Free
space outside the suite (finished projects' unused images, old logs) and
re-run. `diagnostics/vm-resources.txt` records `df`, memory, k3s shim PIDs,
k3s mounts and processes, and the k3s service status.
On-VM run directories live in
`/var/lib/mcp-runtime-e2e-backup/runs/<run-id>`; the ten most recent are kept.

## Running it

The **Release Staging** workflow calls **Staging E2E (Disposable VM)**
with the multi-tenancy flow enabled and the existing staging TLS snapshot.
It is the release gate's second run; **Pre-release Regression** runs the full
Kind matrices and every other check on independent GitHub runners as a
separate run, so a failed job there can be re-run without waiting for staging.
Merges to `main` do not run it. The job holds the `staging-e2e-disposable-vm`
lock, so only one Staging run uses the VM at a time. Pull requests do not
receive the disposable-VM secrets; QA E2E runs on GitHub runners instead.
Release Staging runs staging in `org` and `public`, each with
bundled MCP Auth explicitly `enabled` and `disabled`. It serializes all four
cells on the VM and names their run directories and artifacts separately.
`platform-mode` and `mcp-auth-mode` override preserved VM values for that run;
the default `mcp-auth-mode=inherit` keeps manual runs' existing behavior.
See [Release Gate](release-gate.md) for the complete required matrix.
Dispatch the workflow manually when you need staging evidence before a release
or are iterating on a PR:

```bash
gh workflow run staging-e2e.yaml --ref <branch> -f run-multitenancy=true
# Add this input only when a fresh staging certificate is part of the check:
gh workflow run staging-e2e.yaml --ref <branch> -f run-multitenancy=true -f fresh-certificate=true
```

`gh workflow run` only dispatches workflow files that exist on the default
branch. The runner accepts `1`/`true`/`yes`/`on` for boolean `E2E_*` values.

The runner needs a Go toolchain on the VM new enough to
honor the `go` directive in `go.mod`; it selects the newest installed toolchain
and installs one when none is new enough.

Clean runs download the k3s installer from `https://get.k3s.io` with bounded
retries. If that endpoint fails, they use the official repository's `install.sh`
pinned to commit `fb46cc3da277692c5ec9ec6da20aaaf63f256864` (reviewed 2026-09-29).
The runner executes the file only after a complete download and shell syntax
check. Update that source pin when reviewing upstream installer changes.

The guard and stage runner have offline tests that CI runs:

```bash
bash test/e2e/staging_lib_test.sh
```

The local Kind suite remains the fast test-mode path:

```bash
E2E_VALIDATE_SCENARIOS_ONLY=1 E2E_SCENARIOS=all bash test/e2e/qa-e2e.sh
```
