# Preview platform: activate Grafana platform-session SSO

Audience: the reference-platform operator. Read the [reference operations
guide](README.md), [production setup procedure](../../../docs/reference-deployment.md),
and [scoped Grafana migration contract](../../../docs/platform-services.md#scoped-grafana-migration)
first. This is a preparation checklist, not authorization to change production.
Keep credentials, certificates, snapshot contents and private restore locations
outside Git and terminal transcripts.

## Starting state and scope

Read-only inspection on 2026-12-24 found scoped tenant access disabled in
`mcp-shared-config`, Grafana auth proxy disabled, and a direct Grafana ingress.
These observations explain why the existing preview requires a separate Grafana
login. Recheck the live state before selecting any rollout; this note is not a
current health assertion.

The source already implements platform-session Grafana SSO. Activation must
install the session route, trusted identity proxy, datasource/dashboard
provisioning and network boundary together. Ordinary `mcp-runtime update` does
not activate this migration. CLI status/log/metrics additions can be deployed
independently; tenant CLI logs do not require Grafana to be enabled.

The intended browser path is:

```text
platform login -> UI session proxy -> runtime-api authorization -> Grafana
```

Tenant datasource requests remain constrained to authorized current servers.
Dashboard variables and the Grafana Viewer role are not isolation boundaries.
No raw Prometheus/Loki/Tempo endpoint or direct trusted-header Grafana listener
may become accessible to tenant workloads or public ingress.

## Record before requesting deployment approval

Complete this record privately, using observed values rather than defaults:

| Required record | Source / verification |
|---|---|
| Approved full source SHA and image digests | Clean candidate checkout, exact-commit CI and regression evidence |
| CLI binary identity | Build from that exact checkout; retain build evidence |
| Production kubeconfig, named context and kube-system UID | Explicit read-only cluster identity check |
| Original public host and path prefixes | Protected install profile and current Ingress routing |
| Registry/storage/ingress/platform-mode choices | Same profile and current supported deployment |
| TLS issuance or provided-secret choice | Preserve the existing issuance model, certificates and trust |
| Dedicated workload issuer | Current Ready enterprise issuer with independent signing root |
| mcp-auth choice and exact current image | Explicit user confirmation; preserve connector, signing key, TLS and data |
| Backup identity and protected location | Verified setup snapshot; additional data backups as required |
| Disposable rehearsal and recovery evidence | Same supported network provider and configuration shape |
| Approved rollout and rollback operations | Exact target/ref/configuration and reviewed changes |

The saved `cluster bind` target applies to `--use-kube` commands only. It does
not select a production target for `setup`, `update`, backups or arbitrary
kubectl calls. Keep the default context on Kind and pass production access
explicitly for every operation.

## Preflight and rehearsal

1. Confirm the source checkout is clean and matches the reviewed full SHA.
   Complete the normal release/regression gates. Build the CLI from that ref.
2. Confirm the target kube-system UID through the named production context and
   explicit kubeconfig. Run supported read-only diagnostics with the same
   explicit target. Never let a command fall back to the workstation default.
3. Reconcile the existing host, paths, issuance, registry, storage and mcp-auth
   choices against the private profile. A missing platform host is a blocker:
   setup must actually generate the intended UI/Grafana routing.
4. Verify the supported Cilium or k3s policy capability through setup's current
   checks. Every k3s node must provide the annotation the check inspects; visible
   arguments alone do not prove isolation. Kindnet is not an enforcing fixture.
5. Rehearse setup on disposable infrastructure, including a failed/partial
   migration, a repeated setup, tenant denials and recovery. Use the existing
   Scoped Observability E2E workflow and `test/e2e/scoped_observability.py`.
6. Collect browser evidence before and after the candidate for signed-out,
   authorized user, foreign tenant, team member and administrator sessions.
   Cover redirects, logout, native Grafana queries, forged identity headers,
   edited variables and direct-backend denial. Do not count mocked or API-only
   checks as a browser/network-boundary pass.

## Snapshot and reviewed setup

Before a separately approved production setup, use the canonical
`hack/deploy/reference/backup.sh --setup` operation with its explicit private
profile and target. Verify completion, checksums, identity and recovery inputs.
The setup snapshot contains private objects and Secrets; it is not a live
database or PVC export. Obtain and rehearse any additional database, Grafana,
identity-provider or volume recovery required by the exact change. Keep
off-host recovery material encrypted.

Derive the final command from the installation's existing setup invocation in
the reference deployment guide. Record it for approval with:

- `--env-file`, `--kubeconfig`, `--context` and `--expect-cluster-id` selecting
  the reviewed profile and cluster;
- the existing public host/path, platform-mode, registry, storage and ingress
  settings;
- the existing TLS model and dedicated `--mtls-cluster-issuer`;
- the explicitly selected `--with-mcp-auth-server` choice and exact current
  `--mcp-auth-server-image`, plus its protected connector/signing/TLS inputs.

`--provided-tls-secrets` must not be combined with an issuance option. Do not
switch a cert-manager-issued installation to provided Secrets simply to copy
an example. Preserve the installation's actual certificate lifecycle.

During the approved migration, supported setup keeps tenant Grafana access
disabled while reconciling routes, proxy, provisioning and network policies.
It removes the obsolete direct ingress and enables tenant access only after
its checks and required rollouts succeed. Do not replace the migration with
manual flag flips, ingress edits, broad allow policies or database changes.

## Acceptance after a separately approved rollout

- Grafana routing resolves to the UI session proxy, with runtime-api as the
  trusted query/identity boundary. No obsolete direct trusted-header ingress
  remains.
- The feature flag and Grafana auth-proxy state agree with the migrated routing
  and policy shape. Verify the serving workload revision, not just desired
  Deployment fields.
- A signed-in platform user opens the authorized server dashboard without a
  second password. A signed-out navigation returns through platform sign-in;
  API denials remain API errors rather than HTML login pages.
- Authorized owner/team data works. A catalog viewer, grant-only caller or
  other tenant cannot read that server's logs/metrics by changing names, UIDs,
  expressions, variables or datasource routes.
- Logout removes access even if the browser retains old Grafana state. Forged
  identity headers and independent Grafana cookies cannot bypass the platform.
- Tenant workloads and public ingress cannot reach the direct telemetry or
  Grafana auth-proxy listeners. Verify allowed and denied traffic on the real
  enforcing provider.
- Platform login, image publishing/pulls, server deployment, enrollment,
  grants/sessions and observability remain healthy under the normal acceptance
  procedure. Any synthetic production calls or temporary identities must use
  the dedicated expiring `prod-audit` fixture, never Cully or LinkedIn.

Record each criterion as PASS, FAIL or BLOCKED with source/image/role evidence.
Do not claim live SSO from a successful local CLI test.

## Rollback preparation and order

There is currently no supported scoped-Grafana disable command. Re-running
setup is not a disable operation: a supported cluster may enable it again.
The generic configuration restore helper also does not restore the entire
Grafana Deployment, ingress and NetworkPolicy set.

Before approving activation, prepare and rehearse an exact administrative
recovery procedure against the captured same-cluster snapshot. Such targeted
restoration is a separately approved recovery operation; it is not CLI/UI
feature acceptance. Its required ordering is:

1. Disable tenant scoped access and roll runtime-api; verify tenant denial.
   Administrators may retain the authenticated session-proxy recovery path.
2. For full restoration of the old topology, disable Grafana auth proxy and
   verify the serving rollout before restoring any direct ingress.
3. Restore the captured administrator-gated ingress and related configuration.
4. Reconcile the captured network-policy state last. Never temporarily open
   telemetry backends or leave a trusted-header listener behind direct ingress.
5. Verify admin access, tenant denial, platform routes and workload health.

Store the exact resource selection, expected values, snapshot identity,
commands and recovery evidence privately for review. If a complete rollback
cannot be rehearsed, production activation remains blocked; a backup alone is
not proof of recoverability.
