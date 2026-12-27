# Preview platform: move to v0.26.0 (central MCP gateway)

Audience: the reference-platform operator. Read the [reference operations
guide](README.md), the [production setup procedure](../../../docs/reference-deployment.md)
and [Central MCP gateway](../../../docs/platform-services.md#central-mcp-gateway)
first. This is a preparation checklist, not authorization to change production.
Keep credentials, certificates, snapshot contents and private restore locations
outside Git and terminal transcripts.

## What changes

v0.26.0 puts `mcp-central-gateway` on the request path of every MCP server that
has the gateway sidecar and a Traefik ingress class. `mcp-runtime update` to
v0.26.0 refuses an install without the gateway
(`central MCP gateway setup required`) before it writes anything, so the
hosted release deploy stops at its preflight until `setup` has run. No data
reset or restore is part of this change.

Evidence so far is Kind in CI only (one and two gateway replicas) and the
Release Staging cells on the disposable VM. The gateway has not run on the
preview platform, and switching `MCP_CENTRAL_GATEWAY` off has been exercised
on Kind only.

## Record before requesting deployment approval

Use the same private record as the
[Grafana SSO preparation](scoped-grafana-sso.md#record-before-requesting-deployment-approval):
approved full source SHA, CLI build identity, production kubeconfig and
cluster UID, install profile, the mcp-auth choice confirmed by the user, and a
verified setup snapshot.

## Procedure

1. Confirm the v0.26.0 release gate is green for the exact commit
   (`python3 hack/release/verify_gate.py --repository tavric-labs/mcp-runtime --commit <full-sha>`).
2. Take and verify a snapshot with `backup.sh` as described in the
   [reference operations guide](README.md).
3. On the host, check out the v0.26.0 tag, build `bin/mcp-runtime` from it and
   run `mcp-runtime setup` with the installation's existing profile and an
   explicit production kubeconfig. `setup` builds the new image on the host;
   check free disk and memory first.
4. Wait for `deployment/mcp-central-gateway` in `mcp-platform` and for every
   `MCPServer` to report `CentralRouteReady=True`. With adapter certificates,
   expect a short period of `401 untrusted_proxy` per server while its Pods
   restart to accept the central gateway as their peer.
5. Run the hosted release deploy (`mcp-runtime update`), then verify.

## Verify

- `mcp-runtime cluster doctor`: `central MCP gateway readiness` and
  `MCPServer central routes` pass.
- Login, one allowed and one denied tool call through the persistent
  `prod-audit` fixture (see [prod audit](../../../docs/prod-audit.md)); the
  allowed answer must not carry `X-MCP-Central-Gateway: 1`, and an unknown path
  under the MCP host must answer `404 route_not_found` with that header.
- Grafana sign-in through the platform login still works.
- Audit and gateway metrics show the calls.

## Recovery

Set `MCP_CENTRAL_GATEWAY=false` on the operator Deployment in the operator
namespace. The operator recreates the direct Traefik-to-sidecar routes, empties
the route table and removes the central routes; servers with adapter
certificates restart once more. Confirm each server answers on its direct route
before investigating the gateway. Returning to the v0.25.0 images has not been
rehearsed; restore from the snapshot if the switch alone does not recover the
platform.
