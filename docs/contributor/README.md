# Development and Testing

<span id="contributor-guide"></span>

Use this runbook when you need to set up a disposable cluster, change code, rebuild one service,
exercise tenant isolation, or debug the platform UI and MCP request path.

**Audience:** contributors changing MCP Runtime source or docs.
**Prerequisites:** the Go version in `go.mod` (see [Go toolchain](#go-toolchain)),
Docker and kubectl for live-cluster work, and an isolated kubeconfig for every
test run (see [Contribution Loop](#contribution-loop)). Never run tests or E2E
scripts with a production context as your current context.
**Reading order:** this page, then [Local Cluster Setup](local-kind.md), then the
guides listed under [Guide order](#guide-order).

For product concepts, start with [Architecture](../architecture.md). For code
package boundaries, use [Implementation Details](../internals/README.md). This guide focuses
on the day-to-day loop for contributors.

## Guide order

Start with [Local Cluster Setup](local-kind.md), then use
[Service Iteration](service-iteration.md) to rebuild the part you are changing.
[Contributor Troubleshooting](troubleshooting.md) covers failures in that loop.
Check [host CPU and memory](local-kind.md#host-cpu-and-memory) before choosing
a machine or allocating the Docker VM for the full Kind stack.

For verification, [MCP Runtime Tests](runtime-mcp-testing.md) covers real request
and governance flows, [Staging End-to-End Tests](staging-e2e.md) exercises a
production-style installation on a disposable VM, and
[Regression Coverage](regression-index.md) maps known incidents to checks.
[Bundled MCP Auth pin](mcp-auth-pin.md) explains how the default MCP Auth
version is bumped.
[Release Gate](release-gate.md) defines the required matrix and publication
criteria for release candidates.
[Gateway Session Sync](gateway-session-sync.md) describes the session
synchronization contract between platform-api and the gateways.
UI changes also use [UI Design Review](ui-design-review.md) and
[UI Overview QA](ui-overview-qa.md).
Choose checks for the changed behavior; the contribution loop below explains
when to use each guide.

## Go toolchain

Use Go 1.27.5, matching the project modules and builder images. This is the
current Go 1.27 security patch reviewed on 2026-11-19 against the
[official release history](https://go.dev/doc/devel/release#go1.27.0) and
[GO-2026-6859](https://pkg.go.dev/vuln/GO-2026-6859). Install the appropriate
archive using the [official instructions](https://go.dev/doc/install), or let
Go toolchain selection fetch the authenticated toolchain when using a recent
Go installation with `GOTOOLCHAIN=auto`. Run `hack/dev/deps.sh check` before
building. The CI tool builds read the same root `go.mod`. Staticcheck is pinned to
2026.2.2 (`v0.8.2`), which supports Go 1.27.2+ export data; the
[upstream release notes](https://github.com/dominikh/go-tools/releases/tag/2026.2.2)
were reviewed on the same date. Install it with
`go install honnef.co/go/tools/cmd/staticcheck@v0.8.2`. Gosec uses `v2.30.0`,
whose [upstream release notes](https://github.com/securego/gosec/releases/tag/v2.30.0)
record Go 1.27 support; its prior pinned analyzer fails to load Go 1.27 packages.
Install it with `go install github.com/securego/gosec/v2/cmd/gosec@v2.30.0`.
The CI SAST gate enumerates root-module packages with `go list` to preserve
its existing scope; Gosec 2.30 changes `./...` to include nested modules.
Service image scans and acceptance gates remain required.

## Contribution Loop

1. Sync the repo and check the worktree before editing.

   ```bash
   git status --short
   ```

2. Build the CLI and run the narrow tests for the area you are touching.

   ```bash
   make deps
   make build
   (
     export KUBECONFIG=$(mktemp)  # isolate tests from real clusters
     trap 'rm -f "$KUBECONFIG"' EXIT
     go test ./internal/cli/... ./internal/operator/... -count=1
   )
   ```

3. Use a disposable Kind cluster for platform, UI, operator, registry, and
   gateway changes.

   Start with [Local Kind and Test Mode](local-kind.md).

   For a production-style install on the disposable VM, use
   [Staging E2E](staging-e2e.md).

4. Rebuild only the changed service while iterating.

   Use [Service Iteration](service-iteration.md) for API, UI, operator, ingest,
   processor, and MCP proxy rebuilds.

5. Verify with a real MCP route and, when relevant, a tenant-isolation matrix.

   Use [Runtime MCP Testing](runtime-mcp-testing.md).

6. Update docs in the same PR when behavior, commands, defaults, setup flow, UI
   behavior, API shapes, or troubleshooting steps change.

## Where to Work

| Change | Start here | Usual checks |
|---|---|---|
| CLI commands | `cmd/mcp-runtime/`, `internal/cli/` | `go test ./internal/cli/... -count=1`, golden help tests when help text changes |
| Operator reconciliation | `cmd/operator/`, `internal/operator/`, `api/v1alpha1/` | `go test ./internal/operator/... -count=1`, integration tests for CRD behavior |
| Platform API | `services/platform-api`, `services/runtime-api`, `services/analytics-api` | `(cd services/platform-api && go test ./... -count=1)` plus runtime/analytics when touched |
| Platform UI | `services/ui` | `(cd services/ui && go test ./... -count=1)`, `(cd services/ui/frontend && npm run build && npm run test)` |
| MCP gateway | `services/mcp-gateway`, `pkg/policy`, `pkg/access` | service tests plus `E2E_SCENARIOS=governance` or `smoke-auth` when request behavior changes |
| Agent adapters | `internal/agentadapter/`, `internal/cli/adapter/`, `services/runtime-api/internal/runtimeapi/adapter.go` | `go test ./internal/agentadapter ./internal/cli/adapter -count=1` plus `(cd services/runtime-api && go test ./internal/runtimeapi -run TestAdapter -count=1)` when touching the platform-issued session endpoint |
| Docs only | `docs/`, `README.md`, `AGENTS.md` | docs build if available, `rg` for stale terms, `git diff --check` |

## Local Cluster Contract

The contributor Kind flow installs a full local stack:

- CRDs and the operator in `mcp-runtime`
- platform-api, runtime-api, UI, gateway, and Postgres in `mcp-platform`
- analytics-api, ingest, processor, and the telemetry stores in `mcp-observability`
- Traefik ingress on the local gateway path
- A bundled registry for runtime images
- `mcp-servers-org` in both platform modes
- Optional `mcp-team-<slug>` namespaces for tenant isolation

The default org-mode catalog is authenticated. Logged-in users see the org
catalog plus their authorized team namespaces. `--platform-mode public` is the
hosted profile with the same catalogs; there is no anonymous catalog.

## Before Opening a PR

Run the smallest checks that prove your change, then widen only when the blast
radius needs it.

```bash
TEST_ISOLATION_KUBECONFIG="$(mktemp)"
(
  export KUBECONFIG="$TEST_ISOLATION_KUBECONFIG"
  gofmt -s -l .
  go vet ./...
  go test ./... -count=1
)
rm -f "$TEST_ISOLATION_KUBECONFIG"
git diff --check
```

Platform API schema regression tests use a disposable local PostgreSQL instance.
From `services/platform-api`, set `MCP_PLATFORM_TEST_POSTGRES_DSN` to its
`postgres://` URL and run `go test ./test/integration -race -count=1` with an
isolated kubeconfig. Only `localhost` or `127.0.0.1` database URLs are accepted;
the test creates and removes its own schema. Without this variable the database
tests skip. CI supplies a pinned PostgreSQL service and runs them automatically.

For changes that affect Kind setup, ingress, registry pushes, gateway policy,
sessions, grants, analytics, or tenant isolation, run the relevant e2e scenario:

```bash
KUBECONFIG="$HOME/.kube/test-mcp-runtime-config" E2E_CACHE_MODE=1 \
  E2E_SCENARIOS=smoke-auth bash test/e2e/qa-e2e.sh
KUBECONFIG="$HOME/.kube/test-mcp-runtime-config" E2E_CACHE_MODE=1 \
  E2E_SCENARIOS=governance bash test/e2e/qa-e2e.sh
KUBECONFIG="$HOME/.kube/test-mcp-runtime-config" E2E_CACHE_MODE=1 \
  E2E_SCENARIOS=multitenancy bash test/e2e/qa-e2e.sh
```

Set `E2E_PLATFORM_MODE=org` or `E2E_PLATFORM_MODE=public` when you need the
Kind setup step to exercise a non-default catalog mode.

Use `E2E_CACHE_MODE=1` only for repeated local debugging. It skips setup when
the platform is ready and reuses mirrored upstream images. If setup must run,
images built from the current checkout are rebuilt so an older `:latest` image
in the local mirror cannot mask source changes; the Kind node's mutable platform
image tags are evicted and the deployments are restarted after setup publishes
them. Omit cache mode for a CI-equivalent fresh cluster.

Image mirroring and local image builds run concurrently during fresh e2e setup.
`E2E_IMAGE_PREP_PARALLELISM` still tunes the default prep concurrency, while
`E2E_IMAGE_MIRROR_PARALLELISM` and `E2E_IMAGE_BUILD_PARALLELISM` can split
pull/push concurrency from heavier Docker builds. CI pins mirror workers to `1`
to avoid Docker/local-registry push contention on shared runners and uses two
build workers; set either value to `1` on constrained machines.
Independent workspace assistant, data utility, and text analysis deployments
also run in parallel; the scenario checks themselves stay ordered because they
share runtime state.
Parallel worker logs are buffered in the e2e workdir under `stage-logs/` and
copied into `E2E_ARTIFACT_DIR` when artifacts are enabled. Live CI output uses
colored `START`, `RUNNING`, `DONE`, and `FAILED` lifecycle lines plus short
stdout/stderr previews, while the full logs stay in the artifact. Major
sequential stages such as setup, cluster doctor, CLI rebuilds, and server
deploys are mirrored under `stage-logs/` in the same artifact.

Every confirmed platform bug should map to a regression check. See the
[Regression Index](regression-index.md); `go test ./test/regression -count=1`
fails when a listed incident has no mapped check or an expired waiver.
