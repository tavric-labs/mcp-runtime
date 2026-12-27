# Release gate

For maintainers preparing a release. Start with a merged candidate, green CI,
and the [staging prerequisites](staging-e2e.md). You also need the `gh` CLI
and Python 3. Production deployment is a separate operation; these workflows
use GitHub runners and the disposable VM. Read the completion criteria first,
then follow [Run and publish](#run-and-publish).

## Completion criteria

The improvement loop is: identify a concrete coverage or enforcement gap, add
a regression that exposes it, make the smallest harness change, run the focused
checks, and inspect CI evidence. Repeat for failing or missing requirements.
Stop when all required cells below pass on the publication commit, the offline
automation and workflow checks pass, and no release blocker remains. Do not add
unrelated product changes or treat a skipped check as evidence.

| Required surface | Combinations and evidence |
| --- | --- |
| Full Kind QA | `org` and `public` × single and multiple replica profiles; `all` scenarios with deep request flows and no reduced MCP-server budget. Includes install, grants/sessions, certificate and OAuth paths, allow/deny traffic, observability, CLI/UI and supported update/idempotency checks. Each cell has its own cluster and artifact. The multiple profile uses normal manifest replica counts, including three Kafka brokers. |
| Strict staging | `org` and `public` × bundled MCP Auth explicitly `disabled` and `enabled`; four cells serialized on the guarded disposable VM, in the separate Release Staging run. Reuse TLS recovery material; run multitenancy and real certificate enrollment. Explicit settings override the preserved VM profile for that run only. |
| Protocol and HTTP responses | `2025-06-18`, `2025-11-25`, `2026-07-28` × JSON and SSE responses. Adapter certificate/header proxy modes preserve headers, body, status and session handles. Gateway certificate, OAuth, and combined authentication exercise granted, ungranted, revoked and expired platform sessions. These use real loopback upstreams; live suites separately verify PKI/ingress. |
| Distributed CLI | Linux amd64/arm64, macOS amd64/arm64, Windows amd64 builds. This is compilation coverage; it does not claim native execution of every binary. |
| Desktop preview | Universal macOS companion packaging and existing Swift form/client tests. Archives remain unsigned previews; this is not notarization or an interactive desktop lifecycle test. |
| Other checks | Static/generated checks, root/CLI/golden/integration tests, every service module with disposable Postgres, Traefik plugins, frontend unit/accessibility/browser checks, native registry authorization, Cilium scope isolation, benchmarks, repository SBOM and repository/all-platform-image security scans. |

The protocol matrix checks Runtime's forwarding and authorization contract,
not full upstream MCP conformance. Upstream servers own negotiation and session
state. The adapter exposes Streamable HTTP; arbitrary stdio process launching
and legacy SSE session brokerage are not supported release combinations.
Specialized optional scenarios retain their explicit prerequisites: for example,
the credential-broker live scenario needs an HTTPS origin trusted by gateway
roots and reports `SKIPPED, NOT TESTED` without one. Its service-level tests
still run; a green gate must not be described as live credential-broker evidence.

Audience-isolation and anonymous-denial probes use the authenticated workspace
route in both modes.

## Run and publish

The gate is two manually dispatched workflow runs on the exact merged
candidate. A branch run is useful while iterating, but a merge commit needs its
own evidence from both:

| Run | Workflow | Contents |
| --- | --- | --- |
| Pre-release Regression | `pre-release-regression.yaml` | Everything except staging: static, unit, service, Kind, Cilium, macOS, protocol, build and security jobs on GitHub runners. |
| Release Staging | `release-staging.yaml` | The four strict staging cells, serialized on the disposable VM under its `staging-e2e-disposable-vm` lock. |

```bash
# Starts both runs on the same ref; --commit refuses to start if main has moved.
python3 hack/release/dispatch_gate.py --repository tavric-labs/mcp-runtime --ref main --commit <full-sha>
# Inspect every job and its artifacts in both runs, including all four Kind and staging cells.
# Re-run a failed job in its own run as soon as that run completes:
gh run rerun <run-id> --failed
python3 hack/release/verify_gate.py --repository tavric-labs/mcp-runtime --commit <full-sha>
# <tag> is the stable release tag, for example v0.15.0.
gh workflow run release.yaml --ref main -f tag=<tag> -f ref=<full-sha>
```

`dispatch_gate.py` only runs `gh workflow run` for the two workflows; dispatching
them by hand with `gh workflow run <file> --ref main` is equivalent. It authorizes
nothing.

The runs are separate because GitHub re-runs failed jobs only after the whole
run has completed. With staging in the same run, a five-minute infrastructure
failure in an early job could not be re-run until the serialized staging cells
finished about 100 minutes later. Now Pre-release Regression completes on its
own, and its failed jobs can be re-run while staging continues.

Release Staging starts with an `Await regression prerequisites` job. It polls,
read-only, for the Pre-release Regression run on the same commit and lets the
cells use the VM only after that run's static, root, service and Kind jobs have
succeeded, because staging reuses the content-hash images the Kind matrix
publishes. It waits up to 120 minutes, which covers one re-run of a failed Kind
job; if it times out, re-run Release Staging after fixing the regression run.

The manual Release workflow resolves and pins the source, requires it to be
merged to `main`, checks its dated changelog entry, and verifies the latest
Pre-release Regression run and the latest Release Staging run for that exact
commit. Both must be `workflow_dispatch` runs of those workflow files in this
repository, completed successfully, and each run's required named jobs must be
present exactly once and completed successfully in its latest attempt. One run
without the other, runs on different commits, a run in progress, older
successes behind a newer run or attempt, fork runs, missing or duplicated
cells, skipped cells and failures block publication. A manual
`staging-e2e.yaml` run is not release evidence. The final job of each run also
requires every dependency in that run to succeed.

Only after this gate passes does Release build the assets from that immutable
commit. It validates the component manifest and CRD bundle, checksums the
assets, rechecks regression evidence, and creates the tag and release together
with the assets. It does not create a tag while tests are still running.
If someone publishes a GitHub release externally, the release-event path checks
the same gate before building/uploading assets; it cannot prevent a maintainer
from manually creating an already-public release in GitHub.

Authenticate `gh` with repository Actions read access for local verification.
`hack/release/verify_gate.py` is read-only, takes no bypass option and fails
closed on missing API evidence. Its fake-API regressions, and those of the
dispatcher and the prerequisite wait, run through `hack/ci/check-scripts.sh`.
Validate workflow edits with
[`actionlint` v1.7.11](https://github.com/rhysd/actionlint/releases/tag/v1.7.11)
(source/version reviewed 2026-10-30) and the scenario selector checks.

After publication, follow the release-specific deployment note in
`CHANGELOG.md` and the reference-platform procedure in
[`hack/deploy/reference/`](https://github.com/tavric-labs/mcp-runtime/blob/main/hack/deploy/reference/README.md). That
deployment is separate from this gate and is a deliberate administrative action.
