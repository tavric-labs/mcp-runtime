// Command mcp-central-gateway is the opt-in central MCP gateway (phase 1 of
// issue #1006). It sits between the ingress proxy and the per-server
// mcp-gateway sidecars and adds only edge concerns: route lookup from a
// rendered route table, per-tenant admission, per-target health isolation and
// header hygiene. Authentication, authorization and policy stay in the
// sidecar. The service holds no credentials and has no Kubernetes API access.
package main
