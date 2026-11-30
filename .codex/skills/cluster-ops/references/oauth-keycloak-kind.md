# Interactive OAuth with Keycloak on Kind

Use this fixture when a change touches OAuth discovery, upstream OIDC login,
the MCP Auth callback, PKCE, or the browser-facing OAuth routes. This is a
disposable **Kind-only** identity provider. It uses HTTP and published dummy
credentials; never reuse it outside a local test cluster.

## Preconditions

Run the `contributor-cluster` skill first. Pin every Kubernetes command to its
Kind kubeconfig, and verify the context before applying the fixture:

```bash
export TEST_KUBECONFIG="${TEST_KUBECONFIG:-$HOME/.kube/test-mcp-runtime-config}"
kubectl --kubeconfig "$TEST_KUBECONFIG" config current-context
```

The output must be the intended `kind-*` context. The contributor cluster must
have its local HTTP ingress forward at `http://localhost:18080` (use its
documented port-forward command if it is not running).

## Install the test IdP

Apply the fixture manifest from the repository root:

```bash
kubectl --kubeconfig "$TEST_KUBECONFIG" apply \
  -f .codex/skills/cluster-ops/references/fixtures/keycloak-kind.yaml
kubectl --kubeconfig "$TEST_KUBECONFIG" rollout status -n mcp-platform \
  deploy/keycloak --timeout=300s
```

The fixture imports realm `mcp-runtime`, confidential client `mcp-auth`, and
two users. Verify the browser-routable discovery endpoint before configuring
MCP Auth:

```bash
curl --fail --silent --show-error \
  http://localhost:18080/keycloak/realms/mcp-runtime/.well-known/openid-configuration
```

The returned `issuer` must be exactly
`http://localhost:18080/keycloak/realms/mcp-runtime`. Do not proceed if rollout
or discovery fails; inspect the Keycloak pod, events, ingress, and Service
endpoints using the same explicit kubeconfig.

Dummy local-only credentials:

| Purpose | Username | Password |
|---|---|---|
| Browser sign-in | `oauth-test` | `oauth-test-password` |
| Alternate user | `oauth-admin` | `oauth-admin-password` |
| Keycloak bootstrap admin | `local-admin` | `local-admin-password` |
| OIDC client secret | `local-mcp-auth-client-secret` | |

These values are embedded in the disposable fixture for convenience, not for
production or shared clusters.

## Connect the bundled MCP Auth server

Create the connector input outside the repository. `client_secret_env` keeps
the client secret out of connector JSON and uses a separate environment value
that setup writes to the connector Secret:

```bash
CONNECTOR_FILE="$(mktemp)"
trap 'rm -f "$CONNECTOR_FILE"' EXIT
cat >"$CONNECTOR_FILE" <<'JSON'
{
  "keycloak": {
    "issuer": "http://localhost:18080/keycloak/realms/mcp-runtime",
    "authorization_endpoint": "http://localhost:18080/keycloak/realms/mcp-runtime/protocol/openid-connect/auth",
    "token_endpoint": "http://localhost:18080/keycloak/realms/mcp-runtime/protocol/openid-connect/token",
    "jwks_uri": "http://localhost:18080/keycloak/realms/mcp-runtime/protocol/openid-connect/certs",
    "client_id": "mcp-auth",
    "client_secret_env": "KEYCLOAK_CLIENT_SECRET",
    "scopes": ["openid", "profile", "email"],
    "identity_claims": ["preferred_username"],
    "token_endpoint_auth_method": "client_secret_post",
    "allowed_upstream_callback_uris": [
      "http://localhost:18080/mcp-auth/identity/callback"
    ],
    "downstream_token_strategy": "upstream_session",
    "exchange_client_id": "mcp-auth",
    "token_endpoint_internal": "http://keycloak.mcp-platform.svc:8080/keycloak/realms/mcp-runtime/protocol/openid-connect/token",
    "token_endpoint_server_name": "keycloak.mcp-platform.svc",
    "jwks_uri_internal": "http://keycloak.mcp-platform.svc:8080/keycloak/realms/mcp-runtime/protocol/openid-connect/certs"
  }
}
JSON
export KEYCLOAK_CLIENT_SECRET=local-mcp-auth-client-secret
./bin/mcp-runtime setup --test-mode --with-mcp-auth-server \
  --mcp-auth-connectors-file "$CONNECTOR_FILE" \
  --mcp-auth-connector keycloak \
  --ingress-manifest config/ingress/overlays/http
unset KEYCLOAK_CLIENT_SECRET
```

If reusing a contributor cluster whose Kafka quorum already has three
replicas, add `--test-multi-replica` to match that existing profile. Setup
rejects changing an existing Kafka quorum; do not rebuild the cluster for this
fixture.

Setup is the supported path for installing MCP Auth and its connector Secret.
If the test MCP server has a different audience, include its exact audience
with `--mcp-auth-resource-url <server-MCP-URL>` when running setup. Never create
or edit the MCP Auth Deployment, ConfigMap, or Secret directly to work around a
failed setup operation.

The protected MCP server must advertise the same issuer
`http://localhost:18080/mcp-auth` and the exact audience passed to setup.
Create or update it through the normal server workflow (`server init` →
`server validate` → `server build` → `server push` → `server deploy`), then
confirm protected-resource metadata advertises the local MCP Auth issuer. A
server with a different issuer or audience will not be registered as a resource
by the operator.

Test mode uses an in-memory authorization store and an ephemeral signing key.
Restarting MCP Auth loses dynamic client registrations and issued tokens;
register a fresh client and repeat authorization after a restart.

## Verify browser authorization

Fetch the protected-resource metadata from the actual OAuth-protected MCP
server, then fetch the authorization-server metadata at its advertised issuer.
Check the issuer and endpoints from the browser's network perspective. Use an
OAuth MCP client that performs authorization-code flow with PKCE S256; it must
open the advertised authorization endpoint and return to the client's
registered callback. Sign in with `oauth-test` / `oauth-test-password`.

Record the protected-resource URL, issuer, authorization URL, callback, Kind
context, and observed status codes in the QA evidence. Confirm state and PKCE
verification, exact resource audience, a successful authorized MCP call, and
denials for missing/invalid tokens. Do not place authorization codes, access
tokens, cookies, or client secrets in the evidence.

Do not claim browser OAuth acceptance based only on Keycloak discovery or
pre-generated tokens. Complete the full checklist in `ops-qa.md`.

## Remove the disposable fixture

After retaining non-sensitive evidence, remove only the fixture's named
resources from the shared platform namespace:

```bash
kubectl --kubeconfig "$TEST_KUBECONFIG" delete \
  -f .codex/skills/cluster-ops/references/fixtures/keycloak-kind.yaml
```

The fixture is placed in `mcp-platform` because the contributor Kind Traefik
provider watches that namespace. Do not run this cleanup against a shared,
staging, or production cluster.
