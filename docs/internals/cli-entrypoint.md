# CLI Entrypoint

**Audience:** contributors changing how the `mcp-runtime` binary starts or how
top-level commands are registered. **Prerequisites:** Go (version in `go.mod`)
and familiarity with Cobra. **Reading order:** this page first, then
[CLI implementation](cli.md) for what each command package does.

Package `cmd/mcp-runtime` builds the user-facing `mcp-runtime` binary. It should
stay thin: initialize logging, assemble Cobra commands, execute the root command,
and exit with a clear status.

Useful reference command:

```bash
go doc -cmd ./cmd/mcp-runtime
```

## Responsibilities

- Define build metadata variables (`version`, `commit`, `date`) that release
  builds can set with linker flags.
- Create the root Cobra command and global flags.
- Register subcommands through the foldered `internal/cli/root` routing layer.
- Configure a console-oriented zap logger (`--debug` enables structured error
  logging).
- Print command errors to stderr, add a follow-up hint when one applies
  (`hints.go`), and exit non-zero.
- Start one trace per invocation (`internal/cli/clitrace`) so platform audit
  entries and spans for a command share a trace ID.

The entrypoint should not contain business logic for command behavior. Route
top-level commands through `internal/cli/root/commands.go`, which also applies
the saved `--use-kube` target (`cluster bind`) to explicit `--use-kube`
invocations only. Command folders should own Cobra
wiring and, where already migrated, package-local managers; shared CLI-only
infrastructure lives in `internal/cli/core`.

## Command Tree

The root command registers these groups through `internal/cli/root`. The group
names match the sections of `mcp-runtime --help`; paths are under
`internal/cli/`.

| Help group | Command | Routing package | Behavior files |
|---|---|---|---|
| Get started | `auth` | `auth` | `auth.go`, `provider_check.go` |
| Get started | `status` | `status` | `status.go` (platform API and sign-in check; no Kubernetes access) |
| Publish and govern | `server` | `server` | `server.go`, `manager.go`, `validation.go`, `build.go`, `build_image.go`, server-owned helpers in the same folder |
| Publish and govern | `catalog` | `catalog` | `catalog.go` |
| Publish and govern | `access` | `access` | `access.go`, `manager.go`, `validation.go`, `explain.go` |
| Publish and govern | `agent` | `agent` | `agent.go` |
| Publish and govern | `adapter` | `adapter` | `adapter.go`, `flags.go`, `platformsession.go`, `proxy.go`, `enroll.go`, `service.go`; transport behavior in `internal/agentadapter` |
| Teams and accounts | `team` | `team` | `team.go`, `manager.go` |
| Teams and accounts | `user` | `user` | `user.go` |
| Teams and accounts | `credential` | `credential` | `credential.go`, `kubernetes.go` |
| Platform administration | `bootstrap` | `bootstrap` | `bootstrap.go` |
| Platform administration | `setup` | `setup` | `setup.go`; setup workflow in `setup/platform/`, helpers in `setup/plan/`, `setup/assetpath/`, `setup/ingressmanifest/` |
| Platform administration | `update` | `update` | `update.go`, `plan.go`, `apply.go`, `build.go`, `crds.go`, `output.go` |
| Platform administration | `cluster` | `cluster` | `cluster.go`, `manager.go`, `doctor.go`, `cert.go`, `binding.go`, `identity.go`; doctor implementation in `cluster/doctor/` |
| Platform administration | `registry` | `registry` | `registry.go`, `manager.go`, `defaults.go`, registry-owned helpers in the same folder |
| Platform administration | `gateway` | `cluster` | `auth_gateway.go` (`cluster.NewGateway`) |
| Platform administration | `ops` | `ops` | `ops.go`, `manager.go`, `grafana.go`; admin-only platform stack status, logs, events, port-forward, restart and Grafana recovery across the platform-owned namespaces (`mcp-runtime`, `mcp-platform`, `mcp-observability`, `mcp-log-collector`), using shared workload and probe helpers in `platformstatus` |
| Hidden | `admin` | `admin` | `admin.go` (operator-only kubectl helpers such as `admin registry push`) |

`help` and `completion` are Cobra built-ins placed in the help group.

When adding a command, wire it here only after the implementation has focused
package tests and help text is ready for golden snapshots.

## Contributor Contract

CLI UX changes should preserve these expectations:

- Help text is accurate and reflected in `test/golden/cli/testdata`.
- Errors are human-readable and still return non-zero exit codes.
- Logs are readable in terminals and CI.
- Global flags stay minimal; feature-specific flags belong on their command.
- Commands that shell out to external tools are testable through runner
  abstractions in `internal/cli/core`.
- Top-level command folders under `internal/cli/<command>` should keep Cobra
  wiring thin and delegate to package-local managers or explicit shared
  services.

Before changing this package, run the tests on an isolated runner with a
throwaway kubeconfig so no test can reach a real cluster:

```bash
export KUBECONFIG=$(mktemp)
go test ./cmd/mcp-runtime ./internal/cli/... ./test/golden/... -count=1
```
