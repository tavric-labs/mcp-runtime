# Component identity and namespace placement

**Audience:** contributors who add or inspect platform components.
**Prerequisites:** [Namespaces](../namespaces.md) for the user-facing view.
**Reading order:** this page, then `pkg/topology/catalog.go` for the
authoritative component list.

`pkg/topology` is the owner-to-namespace map. `Lookup` returns a
component whose namespace comes from that owner. There is no layout version.

| Owner | Namespace |
|---|---|
| Operator | `mcp-runtime` |
| Platform | `mcp-platform` |
| Observability | `mcp-observability` |
| Log collector | `mcp-log-collector` |
| Certificates | `cert-manager` |
| Registry | `registry` |
| Ingress | `traefik` |

`CredentialPlacement` returns the Secret name and namespace for a key.
`ServiceHost` builds `resource.namespace.svc.cluster.local:port`.

The inventory covers managed long-running components, including Postgres,
optional auth, registry, ingress, and cert-manager. Tenant MCP servers and
transient setup jobs keep their own identities. The inventory does not grant
authority over those namespaces.

`mcp-central-gateway` (alias `central-gateway`) is a Platform-owned entry with
the `Routing` capability. It is distinct from `gateway`, the platform Traefik
Deployment. It appears in `ops status`, `ops logs` and `ops restart`, and it
has a release entry in `internal/platformrelease`, so `update` maintains its
image and wiring. `update` does not create it: see
[upgrading](../platform-services.md#upgrading-an-install-without-the-central-gateway).

CLI inspection and platform status read this inventory. Adding an inventory
entry does not add it to `ops restart --all` or release updates. Release
image and container metadata stay in `internal/platformrelease`.
