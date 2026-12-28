# Repository automation

`hack/` contains small, maintained tools for contributors, CI and the hosted
reference deployment. User workflows belong in `mcp-runtime`; scripts compose
those workflows rather than duplicating cluster management.

| Task | Tool | Boundary |
|---|---|---|
| Developer dependencies | `dev/deps.sh check` | Reports host/toolchain readiness; `install` explicitly changes the host |
| Code generation | `dev/dev-setup.sh generate` | Changes generated source; never creates a cluster |
| Automation behavior/lint | `ci/check-scripts.sh` | Fake-tool regressions, pkgsite rollback, shell syntax and ShellCheck; no live targets |
| Offline verification | `ci/smoke-ci.sh` | Script regressions, shell syntax and unit tests; missing prerequisites fail |
| Static analysis | `ci/staticcheck.sh ./...` | Pre-commit helper; pinned installation guidance |
| Isolated Go tests | `ci/go-test.sh <module> [args...]` | Replaces inherited kubeconfig with an empty file; refuses hosts with a system k3s kubeconfig |
| Staging Go inputs | `ci/staging-go-deps.sh pack <archive>` / `unpack <archive> <directory>` | Requires Python 3.9+, tar and the pinned Linux Go toolchain for packing. Downloads/checksums public modules on the runner; unpack validates integrity, member paths and the VM toolchain in a fresh run directory after the disposable-target guard. Covered by `hack/tests/staging_go_deps_test.py`; no cluster operations. |
| Contributor security/performance | `qa/` | Traffic/load tests require Kind node identity; posture inventory is read-only |
| Service authorization matrix | `qa/validate-authz-matrix.sh` | Explicit loopback service URLs and a real non-admin credential; Kind only |
| OpenAPI contract review | `ci/oasdiff-openapi.sh <base-ref>` | Explicit previous revision; missing tools/specs fail; breaking releases remain allowed |
| Image vulnerability review | `ci/trivy-platform-images.sh` | Builds/scans locally; excludes unfixed CVEs under the existing scanner policy |
| Multi-team demo | `qa/multitenancy-test.sh` | Loopback or disposable staging only; private credentials and scoped cleanup |
| E2E image reuse | `qa/image-cache/` | Content-hash cache consumed by QA E2E; image preparation stops on failed prerequisites and imports the verified bootstrap registry image into Kind before setup. Offline pipeline regressions: `tests/e2e_image_pipeline_test.py`; local workflow: [local Kind](../docs/contributor/local-kind.md). |
| E2E image reuse | `qa/image-cache/` | Content-hash cache consumed by QA E2E |
| Trusted image cache warm | `../.github/workflows/image-cache-warm.yaml` | Runs only on `refs/heads/main` (push or manual dispatch), never for pull requests; the only unscoped writer of the shared GHCR cache. Builds nothing locally; each run pulls or builds+pushes every `imagecache.Specs` component with `qa/image-cache` |
| Image cache trust policy | `python3 tests/image_cache_workflow_policy_test.py` | Offline; reads workflow YAML only. Fails when a PR-reachable workflow can push the trusted cache, a push lacks the main ref guard, Staging reads a non-trusted registry, or the warm component list drifts from `Specs`. No registry, cluster or network |
| Reused Kind QA cleanup boundary | `../test/e2e/qa-e2e.sh` | Explicit Kind kubeconfig and QA fixture names. Preserves team namespaces and unrelated Pending Pods. Offline boundary regression: `tests/qa_cleanup_scope_test.py`; environment and verification inputs in [local Kind](../docs/contributor/local-kind.md). |
| Scoped observability acceptance | `../test/e2e/scenarios/scoped-observability.sh` via QA E2E | Guarded disposable Cilium Kind; setup/update convergence, fresh resource samples and tenant denials; prerequisites and inputs in [local Kind](../docs/contributor/local-kind.md#enforcing-cilium-security-acceptance) |
| Release component manifest | `release/platformmanifest/` | Source of truth shared with `mcp-runtime update` |
| Release evidence authorization | `python3 release/verify_gate.py --repository OWNER/REPO --commit <full-sha>` (from this directory) | Requires Python 3.9+ and authenticated `gh` with Actions read access. Read-only GitHub API checks; no cluster access. Verifies the latest complete Pre-release Regression run and the latest complete Release Staging run, and every required job of each, for the exact source commit, failing on stale/missing/skipped/failed evidence or when only one run exists. Fake-API tests run in `ci/check-scripts.sh`; see [release gate](../docs/contributor/release-gate.md). |
| Release gate dispatch | `python3 release/dispatch_gate.py --repository OWNER/REPO --ref <branch-or-tag> [--commit <full-sha>]` (from this directory) | Starts the two release-gate runs (`pre-release-regression.yaml`, `release-staging.yaml`) on one ref. Requires Python 3.9+ and authenticated `gh` allowed to dispatch workflows. Execution boundary: two `gh workflow run` dispatches plus read-only ref lookups; Release Staging then uses the guarded disposable VM under its lock. No cluster access, never production, and it authorizes nothing. `--commit` dispatches nothing unless the ref is at that SHA; a ref that moves during dispatch is reported. Verify with `release/verify_gate.py`; fake-`gh` tests in `tests/release_gate_test.py`. |
| Release staging prerequisite wait | `python3 release/await_gate_jobs.py --repository OWNER/REPO --commit <full-sha> [--timeout-minutes 120] [--interval-seconds 60]` (from this directory) | Run by `release-staging.yaml` before any cell uses the VM. Requires Python 3.9+ and `gh` with Actions read access. Read-only GitHub API polling; no cluster access. Waits until the latest Pre-release Regression run for the commit has passed its static, root, service and Kind jobs (which publish the images staging reuses); exits non-zero on timeout or a run from another event, commit, workflow or repository. Not an authorization. Fake-API tests in `tests/release_gate_test.py`. |
| macOS adapter package | `release/macos-adapter/package.sh` | Requires macOS, Go, and Swift command-line tools. Builds and verifies universal arm64/x86_64 CLI and Dock app artifacts in the optional output-directory argument. `MCP_RELEASE_VERSION=vX.Y.Z` stamps app/CLI versions; `MCP_RELEASE_COMMIT` must match the checkout and `MCP_RELEASE_DATE` optionally sets its build time. Produces explicitly named unsigned preview archives by default; distribution signing and notarization require both `CODESIGN_IDENTITY` and `NOTARY_KEYCHAIN_PROFILE`. The Release workflow publishes these assets and checksums. Does not install a LaunchAgent or contact a platform or cluster. |
| CLI and optional desktop install | `../install.sh [--with-desktop]` | Requires curl/wget and sha256sum/shasum; desktop additionally needs macOS 13+ and ditto. Downloads GitHub release assets and verifies `SHA256SUMS`. `MCP_RUNTIME_VERSION` selects a tag (default latest), `MCP_RUNTIME_INSTALL_DIR` selects the CLI directory (default `~/.local/bin`), `MCP_RUNTIME_APP_DIR` selects the app directory (default `~/Applications`). Preserves existing app bundles; never launches a service or contacts a cluster/platform. Offline fake-download coverage lives in `tests/install_test.py`; `ci/check-scripts.sh` checks the installer syntax and ShellCheck too. |
| Hosted release acceptance | `deploy/acceptance/` | Thin wrapper for Runtime the post-deployment helper; temporary prod-audit data/access only |
| Reference platform recovery/update | `deploy/reference/` | Explicit profile, source ref, context and cluster UID; see its README |
| Preview session CRD removal | `deploy/reference/session-crd-removal.md` | Preview-only deployment note; existing backup/update workflows and explicit CRD cleanup, no session import |
| Local adapter profile format | `deploy/reference/adapter-profile-format.md` | Note for machines with an adapter service from an earlier build; converts the saved profiles file to snake_case fields, local files only, no cluster access |
| Preview base namespace retirement | `deploy/reference/base-namespace-retirement.md` | Preview-only deployment note; trust bundle to `mcp-platform`, then explicit removal of the legacy namespace after verification |
| Preview platform token keys | `deploy/reference/platform-token-keys.md` | Preview-only deployment and rotation note for the ES256 signing key pair; existing backup/update workflows, no HS256 fallback |
| Preview Grafana SSO migration | `deploy/reference/scoped-grafana-sso.md` | Preparation-only checklist; explicit source/configuration and deployment approval, supported setup, browser/network isolation evidence and rehearsed rollback |
| Preview v0.26.0 central gateway | `deploy/reference/central-gateway-v0.26.0.md` | Preparation-only checklist; `setup` before `update`, verification, `MCP_CENTRAL_GATEWAY` recovery switch |
| Preview proxy identity approval | `deploy/reference/proxy-identity-approval-namespaces.md` | Preparation-only checklist; namespace-scoped approval policies for the preview's own workload issuer, read-only checks first, rollback by re-applying the saved policy |
| Go package documentation | `deploy/pkgsite/` | CI-built image, isolated source rewrite, tested remote rollback |
| Generated Go header | `boilerplate.go.txt` | Code-generation asset |

## Layout and ownership

```text
hack/
  dev/                 dependencies and generation
  ci/                  offline checks, static analysis and scanners
  qa/                  cluster probes, demos and image-cache tooling
  deploy/reference/    public reference setup, update, backup and recovery
  deploy/acceptance/   hosted platform acceptance
  deploy/pkgsite/      Go documentation hosting
  release/             release manifest tooling
  lib/                 shared sourced/imported helpers
  tests/               offline automation regressions
  boilerplate.go.txt   code-generation asset
```

The table above is the canonical script catalogue. `AGENTS.md` routes tasks here;
focused directory READMEs and runbooks explain execution. `lib/` files are
internal helpers, not commands. QA fixtures and their credentials belong on
disposable infrastructure; deployment profiles belong outside committed source.

When adding or moving automation:

- Choose the directory by purpose; do not add executable scripts at `hack/` root.
- Document its purpose, prerequisites, target boundary, inputs and verification.
- Keep supported product operations in the CLI; scripts compose them.
- Update all callers, workflows, tests, docs and skill references in the same PR.
- Add behavior coverage for new logic and run `hack/ci/check-scripts.sh`.
- Keep one canonical path; update callers instead of adding old-path wrappers.

## Contributor checks

`python3 hack/ci/check-go-modules.py` requires Python 3.9+ and the Go version in
`go.mod`. It reads module manifests and resolves shared OpenAPI/Kubernetes
dependencies in the root and service modules, without cluster access. It takes
no arguments, downloads missing module metadata through Go when needed, and
fails on requirement skew, selected-version skew or replacement overrides.
Its offline regression cases run in `ci/check-scripts.sh`; CI runs the resolver
check in the lint job. Dependabot groups every Go module together so fixes can
update coupled requirements in one PR.

Raw HTTP QA probes share body assertions from `test/e2e/http_assertions.py`.
They preserve substring expectations and support explicit `json:` object
subsets for structured errors. Offline cases in `tests/raw_http_assertions_test.py`
run through `ci/check-scripts.sh`; they need no cluster or network access.

The automation gate requires Python 3.9+ and ShellCheck (`apt-get install shellcheck` or `brew install shellcheck`). Go builds/tests require the version in `go.mod` and cached/downloadable dependencies.

```bash
hack/dev/deps.sh check
hack/dev/dev-setup.sh generate
hack/ci/smoke-ci.sh
bash hack/ci/trivy-platform-images.sh
bash hack/ci/oasdiff-openapi.sh <previous-release>
```

Unit-test wrappers refuse hosts with `/etc/rancher/k3s/k3s.yaml`: core discovery can fall back to that file. Use an isolated container/CI runner on those hosts. The script regression gate uses fake tools and can still run offline.

For full cluster coverage use `test/e2e/qa-e2e.sh` on Kind and Pre-release
Regression's disposable VM staging suite. Offline smoke does not claim image,
cluster, policy, browser or recovery acceptance. Performance comparisons require
successful S1–S3 measurements and an existing baseline; deliberately create one with `PERF_RECORD_BASELINE=1`.

## Production and recovery

See [the reference helper guide](deploy/reference/README.md) and
[the deployment runbook](../docs/reference-deployment.md). Normal updates use
`mcp-runtime update --to <tag> --build --expect-cluster-id <uid>` (what the hosted
release pipeline runs); they never rewrite registry pull credentials, TLS or
tenant policies. A release may declare the ServiceAccounts, RBAC, ConfigMaps and
Deployment wiring `update` applies. Full setup is `mcp-runtime setup`, which
refuses a wrong cluster ID and an existing mcp-auth it would drop. The remaining
scripts here are recovery tools only. No script automatically restores `latest`.

`reset.sh` is a destructive reset, never a release prerequisite. It requires
an explicit cluster confirmation and a checksum-verified full backup. A live
volume copy is not proof of recoverability: rehearse database-native recovery
before resetting the hosted platform and keep protected backup copies off-host.

The historical API-split milestone scripts were removed. Their useful routing,
authentication and service-readiness checks belong in maintained service tests,
the authorization matrix and E2E suites.
