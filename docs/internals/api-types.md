# API Types

**Audience:** contributors changing CRD fields, defaults, validation or the
operator code that consumes them. **Prerequisites:** a repository checkout and
familiarity with Kubernetes CRDs and admission webhooks. For the user-facing
field reference, see the [API reference](../api-reference.md). Read this page
before [Operator](operator.md).

Package `api/v1alpha1` is the public Kubernetes contract for MCP Runtime. Treat
these Go types and the generated CRD YAML under `config/crd/bases/` as the source
of truth for object shape, defaults, validation, and kubectl columns.

Refresh the package reference with:

```bash
go doc -all ./api/v1alpha1
```

## Group and Scheme

The API group is `mcpruntime.org`, version `v1alpha1`. `GroupVersion`,
`SchemeBuilder`, and `AddToScheme` register every runtime type with Kubernetes
and controller-runtime. The operator, envtest suites and webhook setup all
depend on this registration.

When adding a root resource, update:

- Go types in `api/v1alpha1`
- scheme registration
- deepcopy generation
- CRD generation under `config/crd/bases`
- operator or service code that consumes the new contract

## MCPServer

`MCPServer` describes one MCP workload and its routing, gateway, policy, session,
analytics, and rollout settings.

Key spec areas:

| Area | Fields | Contributor notes |
|---|---|---|
| Image | `image`, `imageTag`, `registryOverride`, `useProvisionedRegistry`, `imagePullSecrets` | Reconciled by the operator into Deployment image refs and pull secrets. Keep registry behavior aligned with setup and metadata generation. |
| Scale and ports | `replicas`, `port`, `servicePort` | Defaults are applied by the admission webhook; CRD schema should allow unset optional fields when defaults exist. |
| Routing | `ingressHost`, `publicPathPrefix`, `ingressPath`, `ingressClass`, `ingressAnnotations` | Host-based and hostless path-based routing both matter. E2E should cover public path changes. |
| Runtime config | `envVars`, `secretEnvVars`, `resources` | Converted into pod container env and resource requirements. |
| Inventory | `tools`, `prompts`, `mcpResources`, `tasks` | Used by gateway policy and UI/API surfaces. |
| Ownership and credentials | `teamID`, `credentialBindings` | `teamID` is the owning platform team, rendered into gateway policy and analytics events. `credentialBindings` names metadata-only broker bindings in the same namespace; values are never mounted in the Pod. |
| Governance | `auth`, `policy`, `session`, `gateway`, `egress`, `analytics` | Changes usually require updates in `pkg/access`, platform services, and e2e policy scenarios. |
| Rollout | `rollout` | Reconciled into Deployment strategy/canary behavior where supported. |

`MCPServerStatus` reports phase, message, `url`, the most recently observed server
error, Kubernetes conditions, and readiness booleans for deployment, service,
ingress, gateway, policy, and canary state. `lastError` is retained after
recovery and contains only a bounded reason, summary, and observation time;
runtime request/session details remain in the platform analytics API. Status
fields are operator-owned; user-facing commands should not mutate them.

## Access Resources

`MCPAccessGrant` is a Kubernetes CRD for standing access policy. Sessions are
platform-owned Postgres records defined by `pkg/sessionstate`; there is no
`MCPAgentSession` CRD or admission webhook.

`MCPServer.spec.teamID` records the owning platform team. `SubjectRef` carries
`humanID`, `agentID`, and `teamID`; the gateway matches every non-empty subject
field exactly, so a team-only subject can grant access to any authenticated
principal from that team. Namespace/RBAC boundaries still decide who can write
grants; session writes use platform API authorization. See [Multi-team isolation](../teams-and-access.md).

`MCPAccessGrantSpec` binds a subject to an `MCPServer` and optionally sets:

- `mode`: `enforce` (the default when empty) or `monitor`; monitor records grant denials but lets requests through after identity and session checks
- `maxTrust`: administrative trust ceiling
- `allowedSideEffects`: side-effect classes (`read`, `write`, `destructive`) the grant may use; omitted or empty fails closed
- `policyVersion`: authorization policy label (rendered `revision` tracks
  snapshot content changes separately)
- optional `expiresAt`: delegation expiry, also caps adapter session lifetime
- `disabled`: soft off switch
- `toolRules`: per-tool allow/deny decisions and required trust levels
- `primitiveRules`: allow/deny rules for resources, prompts and skills (`kind` is `resource`, `prompt` or `skill`; a trailing `*` in `pattern` makes it a prefix)

`pkg/access.MCPAgentSessionSpec` retains the platform management/YAML input
contract for runtime consent and session state:

- target `serverRef`
- `subject` identity
- `consentedTrust`
- optional `expiresAt`
- `revoked`
- optional upstream token secret reference
- `policyVersion`

Gateway and API code should treat disabled grants and revoked sessions as active
deny signals. Do not rely only on UI state for enforcement.

## Shared Enums and Embedded Structs

Common embedded structs include:

- `ServerReference`
- `SubjectRef`
- `ToolRule`
- `ToolConfig`
- `InventoryItem`
- `AuthConfig`
- `PolicyConfig`
- `SessionConfig`
- `GatewayConfig`
- `AnalyticsConfig`
- `RolloutConfig`
- `SecretKeyRef`
- `ResourceRequirements`
- `EgressConfig`
- `CredentialGatewayConfig`
- `PublicPathConfig`
- `DelegatedToolRule`
- `PrimitiveRule`
- `EnvVar`
- `SecretEnvVar`

Shared enums include:

- `PolicyDecision`: `allow`, `deny`
- `TrustLevel`: `low`, `medium`, `high`
- `PolicyMode`: `allow-list`, `observe`
- `RolloutStrategy`: `RollingUpdate`, `Recreate`, `Canary`
- `ToolSideEffect`: `read`, `write`, `destructive`
- `ToolRiskLevel`: `low`, `medium`, `high`
- `GrantMode`: `enforce`, `monitor`

If a value is renamed, update examples, generated CRDs, UI/API validation, and
e2e in the same change.

## Webhooks, Defaults, and Validation

Defaulting and validation methods live with the API package and are registered
through controller-runtime webhook setup. They should enforce invariants that
must be true no matter which client creates or updates the object.

Both kinds have a validating webhook (`failurePolicy=fail`). `MCPServer` also has
a mutating webhook that applies defaults (`failurePolicy=ignore`). Webhook
serving is on only when the operator runs with `MCP_ENABLE_WEBHOOKS` set to
`true` or `1`. Because the mutating webhook can be off or fail open, the
reconciler applies the same defaults to an in-memory copy of every `MCPServer`
before rendering resources, and does not persist those defaults back into the
API object.

Use validation for object-level API correctness, not runtime availability. For
example, malformed policy decisions belong in validation; whether an image is
pullable belongs in setup/doctor diagnostics and Kubernetes status.

Generated webhook configuration lives under `config/webhook/`. The setup flow
creates the webhook TLS secret, sets `MCP_ENABLE_WEBHOOKS=true` on the operator
deployment, and injects the generated CA bundle into the webhook configuration
before applying it (`internal/cli/setup/platform/webhook.go`).

## Generated Files

`zz_generated.deepcopy.go` is generated and should not be hand-edited. Regenerate
API artifacts (CRDs and webhook configuration under `config/`, plus deepcopy code)
from the repository root with:

```bash
make -f Makefile.operator generate manifests
```

After changing API types, run the following on an isolated runner, after
`export KUBECONFIG=$(mktemp)` so no test can reach a real cluster:

```bash
go test ./api/v1alpha1/... ./internal/operator/... -count=1
go test ./test/golden/... -count=1
```
