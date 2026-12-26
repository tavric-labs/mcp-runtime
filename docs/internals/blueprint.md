# Server Blueprint (`.mcp`)

**Audience:** contributors changing the `.mcp` server definition schema or the
manifest generator. **Prerequisites:** a repository checkout and the
[API Types](api-types.md) page. For authoring `.mcp` files as a user, see
[Publish an MCP server](../publish-mcp-server.md).

Package `internal/blueprint` is the `.mcp` server definition used by the authoring
flow. It loads lightweight server definition files and applies defaults and
validation. Hostname and registry resolution live in `pkg/topology`, and
rendering a definition into an `MCPServer` manifest lives in
`internal/cli/server/crdgen`.

Refresh the package reference with:

```bash
go doc -all ./internal/blueprint
```

## Metadata Schema

`RegistryFile` is the root document:

```yaml
version: v1
servers:
  - name: demo
    image: registry.local/demo
    imageTag: latest
```

`ServerMetadata` mirrors the parts of `MCPServerSpec` that contributors commonly
author by hand:

- server description
- image and tag
- route, ingress host, and public path prefix
- container port and replicas
- resources
- literal and secret-backed env vars
- namespace, publish scope (`tenant` or `org`) and owning `teamID`
- tools, prompts, resources, and tasks
- auth, policy, session, gateway, analytics, and rollout config

Keep this schema aligned with `api/v1alpha1.MCPServerSpec`. If a new CRD field
should be available in `.mcp` files, add it here, map it in the generator, and
cover it with loader/generator tests.

## Loading and Defaults

`LoadFromFile` reads one YAML file and applies defaults. `LoadFromDirectory`
aggregates all `.yaml` and `.yml` files in a directory into one registry.

Defaulting currently fills:

- registry-backed image when image is absent (scope `org` adds an `org/` repository prefix)
- `latest` tag when image tag is absent
- route `/<name>/mcp` when route is absent
- container port `8088`
- one replica
- namespace `mcp-servers-org` (the default server namespace, also used for scope `org`)

Default image host resolution is environment-aware and lives in `pkg/topology`.
`topology.ResolveRegistryHost`, `ResolveRegistryEndpoint`, `ResolveMcpIngressHost`,
and `ResolvePlatformIngressHost` use `MCP_REGISTRY_*`, `MCP_PLATFORM_DOMAIN`, and
related env vars to keep generated manifests pullable and routable.

Public registry host selection is shared across the CLI and runtime API
behavior: `MCP_REGISTRY_INGRESS_HOST`, `MCP_REGISTRY_HOST`,
`registry.<MCP_PLATFORM_DOMAIN>`, then the local default. The public host is
used for image names, ingress, and registry credentials. The separate endpoint
resolver gives an explicitly configured `MCP_REGISTRY_ENDPOINT` priority for
internal pulls and transfers; that endpoint must not become a public ingress
or credential host. Manifest generation rewrites unqualified and known
platform-registry image refs to the kubelet pull host; external registry refs
such as `ghcr.io/owner/image` remain unchanged.

## Manifest Generation

`crdgen.GenerateCRD` (package `internal/cli/server/crdgen`) converts one `ServerMetadata`
into an `MCPServer` YAML manifest. `crdgen.GenerateCRDsFromRegistry` writes one
manifest per server to an output directory. The generator is the only part of the
blueprint flow that imports Kubernetes types; `internal/blueprint` itself stays
Kubernetes-free, and `topology.ImageRefForClusterPull` supplies the pull host.

Generation should be deterministic:

- input metadata plus environment should fully determine output
- output filenames should remain stable
- omitted optional fields should stay omitted unless defaults are intentional
- generated YAML should match the API contract, not CLI-only assumptions

## Contributor Workflow

When changing blueprint behavior:

1. Update the `internal/blueprint` schema and the `internal/cli/server/crdgen` mapping.
2. Add or update fixtures in `internal/blueprint/testdata` when useful.
3. Update user docs for `.mcp` authoring if the field is user-facing.
4. Check examples that rely on generated manifests.

Run on an isolated runner, after `export KUBECONFIG=$(mktemp)`:

```bash
go test ./internal/blueprint/... ./internal/cli/server/... -count=1
go test ./internal/cli/server -run 'TestGenerate|TestBuild' -count=1
```

## Credential gateway sign-in

For the optional mcp-auth credential gateway, a header-mode server may add
`auth.credentialGateway` (`validationPath`, optional `secretHeaders`) to
`.mcp/servers.yaml`. The headers it already declares in `auth.headers` become the
inputs of a sign-in page; do not put credential values in this metadata.
`mcp-runtime gateway apply` derives the gateway's service entries
from the pushed servers, so MCP clients need only the gateway resource URL. See
the [credential-form example](https://github.com/tavric-labs/mcp-runtime/blob/main/examples/credential-form-demo/README.md).
This layout does not automatically provision the gateway or rewrite the Runtime
catalog URL.
