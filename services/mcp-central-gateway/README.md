# mcp-central-gateway

An opt-in central MCP gateway that sits between the ingress proxy (Traefik) and
the per-server `mcp-gateway` sidecars. It adds edge concerns only: route lookup
from a rendered route table, per-tenant admission, per-target health isolation
and header hygiene. Authentication, authorization and policy stay in the
sidecar. The service holds no credentials and has no Kubernetes API access.

Part of issue #1006. The operator renders its routes file and `mcp-runtime
setup` deploys it.

The Dockerfile builds from the repository root:
`docker build -f services/mcp-central-gateway/Dockerfile .`

## Environment variables

| Variable | Default | Meaning |
|---|---|---|
| `ROUTES_FILE` | required | Path of the routes file. The first load must succeed. |
| `ROUTES_RELOAD_INTERVAL` | `2s` | How often the routes file is re-read. |
| `PORT` | `8092` | Proxy listener. Also serves `/health` and `/ready`. |
| `METRICS_PORT` | `9104` | Plain HTTP ops port; see [Ops endpoints](#ops-endpoints). |
| `TENANT_MAX_IN_FLIGHT` | `256` | In-flight requests per tenant, open streams included. `0` disables. |
| `TENANT_RATE_PER_SECOND` | `200` | Token bucket refill per tenant. `0` disables. |
| `TENANT_RATE_BURST` | `400` | Token bucket size per tenant. `0` uses the rate. |
| `REPLICA_COUNT` | `1` | Each replica enforces `ceil(limit / REPLICA_COUNT)` of the three tenant limits. Values below 1 count as 1. |
| `TARGET_FAILURE_THRESHOLD` | `5` | Consecutive target failures that open a route's breaker. |
| `TARGET_COOLDOWN` | `5s` | How long an open breaker rejects before one probe is let through. |
| `TARGET_RESPONSE_HEADER_TIMEOUT` | `30s` | Wait for the target's response headers. Streams have no overall timeout. |
| `SHUTDOWN_GRACE` | `25s` | Time in-flight requests get to finish after SIGTERM. |
| `TLS_CERT_FILE`, `TLS_KEY_FILE` | unset | Gateway certificate: server certificate towards the ingress proxy and client certificate towards targets. |
| `TLS_CLIENT_CA_FILE` | unset | CA bundle that verifies the ingress proxy's client certificate. |
| `TRUSTED_PROXY_SPIFFE_ID` | unset | The only peer SPIFFE ID accepted in mTLS mode. |
| `VERIFIED_SPIFFE_HEADER` | `X-MCP-Verified-SPIFFE-ID` | Verified-identity header. Forwarded unchanged from the pinned peer in mTLS mode, always removed in plain mode. |
| `UPSTREAM_TLS_CA_FILE` | system roots | CA bundle that verifies `https` targets. |
| `TLS_RELOAD_INTERVAL` | `1m` | How often certificate and CA files are re-read. |
| `OTEL_*` | unset | Standard tracing settings read by `pkg/telemetry`. |

The four settings `TLS_CERT_FILE`, `TLS_KEY_FILE`, `TLS_CLIENT_CA_FILE` and
`TRUSTED_PROXY_SPIFFE_ID` select mTLS mode. Set all four or none; anything else
is a startup error, as is an invalid number or duration.

## Ops endpoints

Served in plain HTTP on `METRICS_PORT`, also in mTLS mode. They are never
routed on the data port except `/health` and `/ready`.

| Path | Response |
|---|---|
| `/metrics` | Prometheus metrics. |
| `/health` | `200` while the process serves. |
| `/ready` | `200` once a route table has loaded, else `503`. |
| `GET /routes/status` | `200` `{"revision":"sha256:<hex>","routes":<count>}`, or `503` before the first successful load. |

`revision` is the lowercase hex SHA-256 of the exact bytes of the routes file
behind the table being served, not of a re-serialisation. It changes only when
a reload is accepted; a rejected file keeps the previous revision. The same
value is the `revision` label of
`mcp_central_gateway_route_table_revision_info`.

## Forwarded headers

The gateway keeps the chain the ingress proxy recorded. An inbound
`X-Forwarded-For` is kept and the direct peer is appended; inbound
`X-Forwarded-Host` and `X-Forwarded-Proto` are kept as received and are set
from the request only when absent. This is the same in plain and mTLS mode, so
in plain mode these headers are only as trustworthy as whatever can reach the
data port. `Forwarded` is removed. `Host` is forwarded unchanged.

## Routes file

```json
{
  "version": 1,
  "routes": [
    {
      "namespace": "mcp-team-finance",
      "name": "invoices",
      "uid": "<MCPServer UID>",
      "tenant": "<team ID or namespace>",
      "host": "mcp.example.com",
      "pathPrefix": "/invoices",
      "target": "https://invoices.mcp-team-finance.svc.cluster.local:80",
      "tlsServerName": "invoices.mcp-team-finance.svc.cluster.local"
    }
  ]
}
```

| Field | Rule |
|---|---|
| `version` | Must be `1`. Unknown fields are rejected. |
| `namespace`, `name`, `uid`, `tenant` | Required. `uid` and `namespace`/`name` are unique in the file. |
| `host` | Optional bare host name. Empty matches any host. |
| `pathPrefix` | Required, starts with `/`, no trailing slash, not `/`, not under `/health`, `/ready` or `/.well-known`. `(host, pathPrefix)` is unique. |
| `target` | Absolute `http` or `https` URL of the sidecar Service with a host and no path, query or userinfo. |
| `tlsServerName` | Optional TLS server name for an `https` target. |

Matching uses the exact host first (case-insensitive, port ignored) and then
routes without a host. In each set the longest `pathPrefix` wins when the
request path equals it or continues it with `/`. There is no fallback by server
name. `/.well-known/oauth-protected-resource<pathPrefix>` routes like
`<pathPrefix>`. The request path, query and `Host` are forwarded unchanged.

An invalid file is rejected as a whole and the last good table stays active.
Breaker state and connection pools are kept per `uid`; a server recreated under
the same name starts fresh.

## Error and reason codes

Every error the gateway produces itself is JSON, carries
`X-MCP-Central-Gateway: 1` and is logged as one structured line. Forwarded
sidecar responses never carry that header.

| Status | `error` | When | Extra |
|---|---|---|---|
| 403 | `untrusted_proxy` | mTLS mode and the peer is not `TRUSTED_PROXY_SPIFFE_ID`. | |
| 404 | `route_not_found` | No route matches the host and path. | |
| 429 | `tenant_limit_exceeded` | The tenant's in-flight cap or rate limit is exhausted. Not forwarded. | `limit`: `in_flight` or `rate`; `Retry-After` |
| 503 | `target_unavailable` | The route's breaker is open. The target is not contacted. | `Retry-After` |
| 502 | `target_unreachable` | The single attempt failed before response headers (dial, TLS, timeout). Never retried. | |

Target failures that count towards the breaker are transport errors before
response headers and `502`, `503` or `504` from the target. Any other response,
including sidecar `4xx` denials, is a healthy target.

The `outcome` label of `mcp_central_gateway_requests_total` uses the codes
above plus `forwarded` and `client_closed` (the client left before the target
answered).
