# Preview deployment: namespace-scoped proxy identity approval

Purpose: restrict the preview platform's hand-maintained workload approval
policy so the Traefik and central MCP gateway SPIFFE identities are approvable
only from the namespaces that request them
([#1089](https://github.com/tavric-labs/mcp-runtime/issues/1089)).
This is a preparation-only checklist. It authorizes no production change;
follow the `production-platform` non-negotiables and get explicit deployment
approval before any step that mutates the cluster.

Prerequisites: the production kubeconfig passed explicitly per command, a
verified snapshot from `backup.sh` (see the [reference operations guide](README.md)),
and a green Workload Issuer Approval run for the exact commit.
Execution boundary: the preview platform's cert-manager approval policies and
their `use` RBAC only. No product data, images or certificates are replaced.

## Why the preview needs its own step

`config/cert-manager/approval-policies.yaml` covers the bundled
`mcp-runtime-ca` issuer. The preview signs workload identities with its own
issuer and a hand-maintained `mcp-keystone-workload-tls`
`CertificateRequestPolicy`, which re-applying the repository file does not
change. That policy lists proxy URIs and selects by issuer only, so a
`Certificate` in any namespace can obtain either identity.

## Read-only checks first

1. Save the current policy and RBAC outside git:
   `kubectl get certificaterequestpolicy mcp-keystone-workload-tls -o yaml` and
   the ClusterRole that grants `use` on it.
2. Record the issuer name, the Traefik URI and the trust domain the policy
   pins; the new policies must repeat them exactly.
3. Confirm every namespace that holds an `MCPServer` carries the label:
   `kubectl get namespace -l platform.mcpruntime.org/managed=true` against
   `kubectl get mcpserver -A`. A server namespace without the label loses its
   Traefik client certificate in `MCP_CENTRAL_GATEWAY=false` rollback mode;
   resolve that through the supported `setup`/`update` path before continuing.
4. List the Certificates that carry a proxy URI
   (`kubectl get certificate -A -o json`, filter on `spec.uris`) and confirm
   each is in `mcp-platform` or a labelled namespace.

## Change

Create the two scoped policies before narrowing the existing one, so no
legitimate renewal is left without an approving policy:

1. Add `mcp-keystone-workload-tls-platform-proxies`: same issuer selector plus
   `selector.namespace.matchNames: ["mcp-platform"]`; allowed usages
   `digital signature`, `key encipherment`, `server auth`, `client auth`;
   `dnsNames.values: ["*"]`; `uris.values` with both proxy URIs.
2. Add `mcp-keystone-workload-tls-server-ingress`: same issuer selector plus
   `selector.namespace.matchLabels: {platform.mcpruntime.org/managed: "true"}`;
   allowed usages `digital signature`, `key encipherment`, `client auth`;
   `uris: {required: true, values: [<Traefik URI>]}`; no `dnsNames`.
3. Add both names to the `resourceNames` of the ClusterRole that lets
   `cert-manager/cert-manager` `use` `mcp-keystone-workload-tls`.
4. Confirm both new policies report `Ready=True`.
5. Remove `spec.allowed.uris` from `mcp-keystone-workload-tls`, leaving its
   DNS-name allowance and issuer selector unchanged.

The shapes match `mcp-workload-tls-platform-proxies` and
`mcp-workload-tls-server-ingress` in the repository file.

## Verification

- All workload policies report `Ready=True`.
- `mcp-central-gateway-tls` and `mcp-central-gateway-traefik-client-mtls` in
  `mcp-platform` stay `Ready`, and no `CertificateRequest` is pending or newly
  denied (`kubectl get certificaterequest -A`).
- Read back the three policies and confirm no policy without
  `spec.selector.namespace` lists a URI for the workload issuer.
- Do not create probe Certificates on the preview. The denial of a proxy
  identity from an unrelated namespace is proven by
  `hack/qa/approval-policy-rehearsal.sh` on its own disposable Kind cluster
  (cases T9, T18, T26, T33 and T35 onwards).

## Recovery

Re-apply the saved `mcp-keystone-workload-tls` policy; the earlier approval
behaviour resumes at once. The two added policies can stay or be deleted.
