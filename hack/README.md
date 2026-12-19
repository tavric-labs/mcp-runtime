# Repository automation

`hack/` contains small, maintained tools for contributors, CI and the hosted
reference deployment. User workflows belong in `mcp-runtime`; scripts compose
those workflows rather than duplicating cluster management.

| Task | Tool | Boundary |
|---|---|---|
| Developer dependencies | `dev/deps.sh check` | Reports host/toolchain readiness; `install` explicitly changes the host |
| Nightly repository maintenance | `python3 hack/dev/runtime_nightly.py` from the repository root | Reviews open issues and saves an audit locally. Repairs eligible Dependabot PRs in isolated checkouts and uses GitHub's merge requirements. |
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
| Reused Kind QA cleanup boundary | `../test/e2e/qa-e2e.sh` | Explicit Kind kubeconfig and QA fixture names. Preserves team namespaces and unrelated Pending Pods. Offline boundary regression: `tests/qa_cleanup_scope_test.py`; environment and verification inputs in [local Kind](../docs/contributor/local-kind.md). |
| Scoped observability acceptance | `../test/e2e/scenarios/scoped-observability.sh` via QA E2E | Guarded disposable Cilium Kind; setup/update convergence, fresh resource samples and tenant denials; prerequisites and inputs in [local Kind](../docs/contributor/local-kind.md#enforcing-cilium-security-acceptance) |
| Release component manifest | `release/platformmanifest/` | Source of truth shared with `mcp-runtime update` |
| Release evidence authorization | `python3 release/verify_gate.py --repository OWNER/REPO --commit <full-sha>` (from this directory) | Requires Python 3.9+ and authenticated `gh` with Actions read access. Read-only GitHub API checks; no cluster access. Verifies the latest complete Pre-release Regression and every required job for the exact source commit, failing on stale/missing/skipped/failed evidence. Fake-API tests run in `ci/check-scripts.sh`; see [release gate](../docs/contributor/release-gate.md). |
| macOS adapter package | `release/macos-adapter/package.sh` | Requires macOS, Go, and Swift command-line tools. Builds and verifies universal arm64/x86_64 CLI and Dock app artifacts in the optional output-directory argument. `MCP_RELEASE_VERSION=vX.Y.Z` stamps app/CLI versions; `MCP_RELEASE_COMMIT` must match the checkout and `MCP_RELEASE_DATE` optionally sets its build time. Produces explicitly named unsigned preview archives by default; distribution signing and notarization require both `CODESIGN_IDENTITY` and `NOTARY_KEYCHAIN_PROFILE`. The Release workflow publishes these assets and checksums. Does not install a LaunchAgent or contact a platform or cluster. |
| CLI and optional desktop install | `../install.sh [--with-desktop]` | Requires curl/wget and sha256sum/shasum; desktop additionally needs macOS 13+ and ditto. Downloads GitHub release assets and verifies `SHA256SUMS`. `MCP_RUNTIME_VERSION` selects a tag (default latest), `MCP_RUNTIME_INSTALL_DIR` selects the CLI directory (default `~/.local/bin`), `MCP_RUNTIME_APP_DIR` selects the app directory (default `~/Applications`). Preserves existing app bundles; never launches a service or contacts a cluster/platform. Offline fake-download coverage lives in `tests/install_test.py`; `ci/check-scripts.sh` checks the installer syntax and ShellCheck too. |
| Hosted release acceptance | `deploy/acceptance/` | Thin wrapper for Runtime the post-deployment helper; temporary prod-audit data/access only |
| Reference platform recovery/update | `deploy/reference/` | Explicit profile, source ref, context and cluster UID; see its README |
| Preview session CRD removal | `deploy/reference/session-crd-removal.md` | Preview-only deployment note; existing backup/update workflows and explicit CRD cleanup, no session import |
| Preview base namespace retirement | `deploy/reference/base-namespace-retirement.md` | Preview-only deployment note; trust bundle to `mcp-platform`, then explicit removal of the legacy namespace after verification |
| Preview platform token keys | `deploy/reference/platform-token-keys.md` | Preview-only deployment and rotation note for the ES256 signing key pair; existing backup/update workflows, no HS256 fallback |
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

## Nightly repository maintenance

The nightly job requires Python 3.9+, GitHub CLI authenticated to
`tavric-labs/mcp-runtime`, GitHub SSH access for approved Dependabot branch
updates, and Cully with Claude subscription mode. Use `--cully-bin` to select
the Cully binary and `--token-file` for the private subscription file. The
default token file is `~/.cully/tokens.env`.

Run `python3 hack/dev/runtime_nightly.py --dry-run` to verify repository and
issue access. To schedule it in Cully, add one daily entry to
`~/.cully/jobs.json` with `after` set to `22:30`, `max_attempts` set to
`1`, and a command array containing the Python executable and the absolute
script path. Cully uses the scheduler's local timezone. The job appears under
**Background work → Scheduled jobs**.

Reports are saved to `~/.cully/jobs/mcp-runtime-nightly/YYYY-MM-DD.md`. The
script reads existing GitHub issues for context and leaves them untouched.
It checks all open Dependabot PRs, attempts isolated compatibility fixes when
CI fails, and merges green PRs subject to GitHub's checks and branch rules.
The dry run has no write or model side effects.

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
