#!/usr/bin/env bash
# Central MCP gateway acceptance (#1006), sourced only by the disposable Kind
# QA harness. It reuses the primary server as server A and the OAuth server as
# server B (or deploys a small second server through the CLI when the OAuth
# scenario did not run).
#
# Desired MCPServer state changes go through the supported CLI. Three things
# are changed with kubectl because they are the path under test, and each is
# logged as "[mutation]" and restored by the EXIT trap:
#   - TENANT_MAX_IN_FLIGHT on deployment/mcp-central-gateway (tenant limit)
#   - MCP_CENTRAL_GATEWAY on the operator Deployment (the documented rollback)
#   - server B's replica count, through `server patch` (kubectl scale would be
#     reverted by the operator, which owns the Deployment)
# None of this counts as CLI/UI validation of those settings.
#
# The run also records a measurement (no further mutation): the latency of
# sequential initialize requests on server A through the central route and,
# inside the rollback window of step 7, on the direct route, plus a number of
# event streams held open together through the central route. The result is
# ${WORKDIR}/central-gateway/measurement.json, which the harness copies to
# E2E_ARTIFACT_DIR. These are Kind numbers taken through kubectl port-forward,
# minutes apart: a record for comparison, not a capacity result.
#   CENTRAL_GATEWAY_LATENCY_SAMPLES   requests per route (default 200, at least 100)
#   CENTRAL_GATEWAY_STREAMS           concurrent event streams (default 20)
#   CENTRAL_GATEWAY_MAX_P50_DELTA_MS  ceiling for central minus direct p50
#                                     (default 100); the only latency gate

# shellcheck source=../lib/poll.sh
source "$(dirname "${BASH_SOURCE[0]}")/../lib/poll.sh"

CG_GATEWAY_NAMESPACE="mcp-platform"
CG_GATEWAY_NAME="mcp-central-gateway"
CG_GATEWAY_CONTAINER="central-gateway"
CG_GATEWAY_ADMIN_PORT=9104
CG_ROUTES_CONFIGMAP="mcp-central-gateway-routes"
CG_OPERATOR_NAMESPACE="mcp-runtime"
CG_OPERATOR_NAME="mcp-runtime-operator-controller-manager"
CG_SERVER_NAMESPACE="mcp-servers-org"
CG_FORGED_HEADER="X-MCP-Verified-SPIFFE-ID"
CG_FORGED_VALUE="spiffe://example.org/ns/x/sa/y"

CG_LAST=""
CG_PF_PID=""
CG_OPERATOR_OFF=0
CG_LIMIT_CHANGED=0
CG_LIMIT_ORIGINAL=""
CG_B_SCALED=0
CG_B_REPLICAS_ORIGINAL=""
CG_B_CREATED=0

# Every cluster call names the harness kubeconfig and its Kind context, so an
# ambient context can never be the target.
cg_kubectl() {
  KUBECONFIG="${KUBECONFIG_FILE}" kubectl --context "kind-${CLUSTER_NAME}" "$@"
}

cg_cli() {
  KUBECONFIG="${KUBECONFIG_FILE}" MCP_RUNTIME_CONFIG_DIR="${E2E_PIPELINE_CONFIG_DIR}" \
    "${PROJECT_ROOT}/bin/mcp-runtime" "$@"
}

cg_py() {
  python3 "${PROJECT_ROOT}/test/e2e/central_gateway_assertions.py" "$@"
}

cg_step() {
  log_line info "[central-gateway] step $1: $2"
}

cg_fail() {
  log_line fail "[central-gateway] $*" >&2
  exit 1
}

# cg_try CMD...: run CMD, keep its combined output in CG_LAST for the failure
# message, and return its status. Used inside poll probes.
cg_try() {
  CG_LAST="$("$@" 2>&1)"
}

# cg_poll DEADLINE_S INTERVAL_S LABEL FAILURE_MESSAGE CMD...
cg_poll() {
  local deadline="$1" interval="$2" label="$3" message="$4"
  shift 4
  CG_LAST=""
  if ! POLL_LABEL="central-gateway-${label}" poll_until "${deadline}" "${interval}" -- "$@"; then
    cg_fail "${message} (after ${deadline}s): ${CG_LAST:-no detail}"
  fi
}

cg_rollout() {
  local namespace="$1" name="$2" timeout="$3"
  cg_kubectl rollout status "deployment/${name}" -n "${namespace}" --timeout="${timeout}"
}

cg_env_value() {
  local namespace="$1" name="$2" variable="$3"
  cg_kubectl get deployment "${name}" -n "${namespace}" \
    -o jsonpath="{.spec.template.spec.containers[*].env[?(@.name==\"${variable}\")].value}"
}

cg_server_uid() {
  cg_kubectl get mcpserver "$1" -n "${CG_SERVER_NAMESPACE}" -o jsonpath='{.metadata.uid}'
}

cg_stop_port_forward() {
  if [[ -n "${CG_PF_PID}" ]]; then
    kill "${CG_PF_PID}" >/dev/null 2>&1 || true
    wait "${CG_PF_PID}" >/dev/null 2>&1 || true
    CG_PF_PID=""
    wait_port_released "${CG_ADMIN_LOCAL_PORT}"
  fi
}

# cg_gateway_admin POD PATH FILE: read one admin endpoint of one gateway pod.
# A port-forward enters the pod directly, so the gateway NetworkPolicy (which
# admits only Prometheus on this port) stays as deployed.
cg_gateway_admin() {
  local pod="$1" path="$2" file="$3" rc=0
  port_forward_resource_bg "${CG_GATEWAY_NAMESPACE}" "pod/${pod}" "${CG_ADMIN_LOCAL_PORT}" \
    "${CG_GATEWAY_ADMIN_PORT}" "${CG_DIR}/admin-port-forward.log" || return 1
  CG_PF_PID="${LAST_MANAGED_PID}"
  curl -fsS --max-time 10 "http://127.0.0.1:${CG_ADMIN_LOCAL_PORT}${path}" >"${file}" || rc=1
  cg_stop_port_forward
  return "${rc}"
}

cg_gateway_pods() {
  cg_kubectl get pods -n "${CG_GATEWAY_NAMESPACE}" -l "app=${CG_GATEWAY_NAME}" -o json >"${CG_DIR}/gateway-pods.json" || return 1
  cg_py ready-pods --file "${CG_DIR}/gateway-pods.json"
}

# Poll probe: the gateway has exactly its declared replicas, all Ready, and no
# pod of an earlier rollout is still terminating (it would still hold the old
# limit and the old route table).
cg_gateway_settled_probe() {
  local replicas terminating pods count
  replicas="$(cg_kubectl get deployment "${CG_GATEWAY_NAME}" -n "${CG_GATEWAY_NAMESPACE}" -o jsonpath='{.spec.replicas}')" || return 1
  terminating="$(cg_kubectl get pods -n "${CG_GATEWAY_NAMESPACE}" -l "app=${CG_GATEWAY_NAME}" \
    -o jsonpath='{.items[*].metadata.deletionTimestamp}')" || return 1
  pods="$(cg_gateway_pods)" || return 1
  count="$(printf '%s\n' "${pods}" | grep -c . || true)"
  CG_LAST="ready pods ${count}, declared replicas ${replicas:-unset}, terminating: ${terminating:-none}"
  [[ -z "${terminating}" && -n "${replicas}" && "${count}" == "${replicas}" && "${count}" -ge 1 ]]
}

# Poll probe: every gateway pod serves the ConfigMap's revision and route count.
cg_served_probe() {
  local pods pod
  local -a status_args=()
  cg_kubectl get configmap "${CG_ROUTES_CONFIGMAP}" -n "${CG_GATEWAY_NAMESPACE}" -o json >"${CG_DIR}/routes-configmap.json" || {
    CG_LAST="cannot read configmap/${CG_ROUTES_CONFIGMAP}"; return 1; }
  pods="$(cg_gateway_pods)" || { CG_LAST="cannot list central gateway pods"; return 1; }
  for pod in ${pods}; do
    cg_gateway_admin "${pod}" /routes/status "${CG_DIR}/routes-status-${pod}.json" >/dev/null 2>&1 || {
      CG_LAST="cannot read /routes/status of ${pod}"; return 1; }
    status_args+=(--status "${CG_DIR}/routes-status-${pod}.json")
  done
  cg_try cg_py served --configmap "${CG_DIR}/routes-configmap.json" ${status_args[@]+"${status_args[@]}"}
}

cg_direct_route() {
  # Prints the direct per-server route objects that exist: the plain Ingress,
  # or the IngressRoute used with adapter certificates.
  local name="$1" ingress route
  ingress="$(cg_kubectl get ingress "${name}" -n "${CG_SERVER_NAMESPACE}" --ignore-not-found -o name)" || return 1
  route="$(cg_kubectl get ingressroutes.traefik.io "${name}" -n "${CG_SERVER_NAMESPACE}" --ignore-not-found -o name)" || return 1
  printf '%s%s' "${ingress}" "${route}"
}

cg_route_condition() {
  cg_kubectl get mcpserver "$1" -n "${CG_SERVER_NAMESPACE}" \
    -o jsonpath='{.status.conditions[?(@.type=="CentralRouteReady")].status}/{.status.conditions[?(@.type=="CentralRouteReady")].reason}'
}

# Poll probe: both servers are routed through the central gateway.
cg_central_state_probe() {
  local name uid direct condition
  local -a expect_args=()
  cg_kubectl get configmap "${CG_ROUTES_CONFIGMAP}" -n "${CG_GATEWAY_NAMESPACE}" -o json >"${CG_DIR}/routes-configmap.json" || {
    CG_LAST="cannot read configmap/${CG_ROUTES_CONFIGMAP} in ${CG_GATEWAY_NAMESPACE}"; return 1; }
  cg_kubectl get ingressroutes.traefik.io -n "${CG_GATEWAY_NAMESPACE}" -l mcpruntime.org/central-route=true -o json \
    >"${CG_DIR}/central-ingressroutes.json" || { CG_LAST="cannot list central IngressRoutes"; return 1; }
  for name in "$@"; do
    uid="$(cg_server_uid "${name}")" || { CG_LAST="cannot read MCPServer ${name}"; return 1; }
    expect_args+=(--expect "${CG_SERVER_NAMESPACE}/${name}=${uid}")
    cg_try cg_py ingressroute --file "${CG_DIR}/central-ingressroutes.json" --server-name "${name}" \
      --server-namespace "${CG_SERVER_NAMESPACE}" --uid "${uid}" --platform-namespace "${CG_GATEWAY_NAMESPACE}" || return 1
    direct="$(cg_direct_route "${name}")" || { CG_LAST="cannot read the direct route of ${name}"; return 1; }
    if [[ -n "${direct}" ]]; then
      CG_LAST="direct route ${direct} of ${name} still exists beside its central route"
      return 1
    fi
    condition="$(cg_route_condition "${name}")" || { CG_LAST="cannot read conditions of ${name}"; return 1; }
    if [[ "${condition}" != True/* ]]; then
      CG_LAST="MCPServer ${name} has CentralRouteReady=${condition}, want True"
      return 1
    fi
  done
  cg_try cg_py routes --configmap "${CG_DIR}/routes-configmap.json" "${expect_args[@]}"
}

# Poll probe: the rollback switch moved both servers back to direct routes.
cg_direct_state_probe() {
  local name direct central condition
  for name in "$@"; do
    direct="$(cg_direct_route "${name}")" || { CG_LAST="cannot read the direct route of ${name}"; return 1; }
    if [[ -z "${direct}" ]]; then
      CG_LAST="${name} has no direct Ingress or IngressRoute in ${CG_SERVER_NAMESPACE}"
      return 1
    fi
    central="$(cg_kubectl get ingressroutes.traefik.io -n "${CG_GATEWAY_NAMESPACE}" \
      -l "mcpruntime.org/central-route=true,mcpruntime.org/server-name=${name},mcpruntime.org/server-namespace=${CG_SERVER_NAMESPACE}" \
      -o name)" || { CG_LAST="cannot list central IngressRoutes"; return 1; }
    if [[ -n "${central}" ]]; then
      CG_LAST="central route ${central} of ${name} still exists"
      return 1
    fi
    condition="$(cg_route_condition "${name}")" || { CG_LAST="cannot read conditions of ${name}"; return 1; }
    if [[ "${condition}" == True/* ]]; then
      CG_LAST="MCPServer ${name} still reports CentralRouteReady=${condition}"
      return 1
    fi
  done
  cg_kubectl get configmap "${CG_ROUTES_CONFIGMAP}" -n "${CG_GATEWAY_NAMESPACE}" -o json >"${CG_DIR}/routes-configmap.json" || {
    CG_LAST="cannot read configmap/${CG_ROUTES_CONFIGMAP}"; return 1; }
  cg_try cg_py routes --configmap "${CG_DIR}/routes-configmap.json" --expect-empty
}

# cg_request_probe URL HOST ARGS...: poll probe for one unauthenticated initialize.
cg_request_probe() {
  local url="$1" host="$2"
  shift 2
  cg_try cg_py request --url "${url}" --host "${host}" --initialize --protocol "${MCP_PROTOCOL_VERSION}" "$@"
}

# Poll probe: one tool call through the harness's adapter proxy, which holds
# the session and certificate issued earlier in the run. It is never
# re-enrolled here, and the harness's own retry helper is not used because it
# rebuilds port-forwards the parent shell owns.
cg_session_call_probe() {
  cg_try cg_py tool-call --url "${MCP_TRUST_SESSION_URL}" --protocol "${MCP_PROTOCOL_VERSION}" --tool aaa-ping --expect-text pong
}

# Poll probe: no pod of the server is left.
cg_no_pods_probe() {
  local pods
  pods="$(cg_kubectl get pods -n "${CG_SERVER_NAMESPACE}" -l "app=$1" -o name)" || { CG_LAST="cannot list the pods of $1"; return 1; }
  CG_LAST="still present: ${pods//$'\n'/ }"
  [[ -z "${pods}" ]]
}

# Poll probe: cg_trace_logged TRACE_ID FILE NAMESPACE SELECTOR CONTAINER PATTERN
# The logs go to a file first: grep -q on a pipe would end kubectl early and
# fail the pipeline.
cg_trace_logged() {
  local trace_id="$1" file="$2" namespace="$3" selector="$4" container="$5" pattern="$6"
  cg_kubectl logs -n "${namespace}" -l "${selector}" -c "${container}" --since=10m --tail=5000 >"${file}" 2>/dev/null || {
    CG_LAST="cannot read ${container} logs in ${namespace}"; return 1; }
  CG_LAST="no ${container} log line carries trace id ${trace_id} with ${pattern}"
  grep -F "${trace_id}" "${file}" | grep -q "${pattern}"
}

cg_deploy_fixture() {
  local name="$1" metadata="${CG_DIR}/${1}-metadata.yaml" manifests="${CG_DIR}/${1}-manifests"
  cat >"${metadata}" <<EOF
version: v1
servers:
  - name: ${name}
    image: ${SERVER_IMAGE%:*}
    imageTag: ${SERVER_IMAGE##*:}
    route: /${name}/mcp
    publicPathPrefix: ${name}
    port: 8090
    namespace: ${CG_SERVER_NAMESPACE}
    resources:
      requests:
        cpu: 1m
        memory: 32Mi
    envVars:
      - name: PORT
        value: "8090"
      - name: MCP_PATH
        value: "/${name}/mcp"
    tools:
      - name: aaa-ping
        requiredTrust: low
        sideEffect: read
    policy:
      mode: allow-list
      defaultDecision: deny
      policyVersion: v1
    session:
      required: true
    gateway:
      enabled: true
      resources:
        requests:
          cpu: 1m
          memory: 32Mi
    analytics:
      ingestURL: "http://mcp-ingest.mcp-observability.svc.cluster.local:8081/events"
      apiKeySecretRef:
        name: ${SERVER_SECRET_NAME}
        key: api-key
EOF
  cg_cli server generate --metadata-file "${metadata}" --output "${manifests}"
  CG_B_CREATED=1
  cg_cli server --use-kube apply --file "${manifests}/${name}.yaml"
  cg_kubectl wait --for=create "deployment/${name}" -n "${CG_SERVER_NAMESPACE}" --timeout=120s >/dev/null
  cg_rollout "${CG_SERVER_NAMESPACE}" "${name}" "${MCP_DEPLOYMENT_TIMEOUT:-300s}"
  wait_for_named_server_ready "${name}" "${CG_SERVER_NAMESPACE}"
}

cg_diagnostics() {
  local name
  echo "[central-gateway] diagnostics (also under ${CG_DIR}/diag)" >&2
  mkdir -p "${CG_DIR}/diag"
  e2e_diag_capture "workloads" "${CG_DIR}/diag/gateway-workloads.json" \
    get deployment,pod -n "${CG_GATEWAY_NAMESPACE}" -l "app=${CG_GATEWAY_NAME}" -o json
  e2e_diag_capture "service-logs" "${CG_DIR}/diag/central-gateway.log" \
    logs -n "${CG_GATEWAY_NAMESPACE}" -l "app=${CG_GATEWAY_NAME}" -c "${CG_GATEWAY_CONTAINER}" --prefix --since=15m --tail=80
  e2e_diag_capture "operator-logs" "${CG_DIR}/diag/operator.log" \
    logs -n "${CG_OPERATOR_NAMESPACE}" "deployment/${CG_OPERATOR_NAME}" --since=15m --tail=120
  e2e_diag_capture "pod-names" "${CG_DIR}/diag/routes.txt" \
    get "configmap/${CG_ROUTES_CONFIGMAP}" -n "${CG_GATEWAY_NAMESPACE}" -o "jsonpath={.metadata.annotations}{'\n'}{.data.routes\.json}{'\n'}"
  e2e_diag_capture "pod-names" "${CG_DIR}/diag/ingress-objects.txt" \
    get ingress,ingressroutes.traefik.io -A -o name
  for name in "$@"; do
    e2e_diag_capture "mcpserver" "${CG_DIR}/diag/mcpserver-${name}.json" \
      get mcpserver "${name}" -n "${CG_SERVER_NAMESPACE}" -o json
  done
  local file
  for file in "${CG_DIR}"/diag/*; do
    echo "--- ${file##*/}" >&2
    cat "${file}" >&2 || true
  done
}

# cg_restore STATUS: EXIT trap. Puts back everything this
# scenario changed, in the order that restores traffic first. A failed restore
# fails the scenario even when every check passed.
cg_restore() {
  local status="$1" server_a="${CG_SERVER_A}" server_b="${CG_SERVER_B}" patch
  trap - EXIT
  set +e
  cg_stop_port_forward
  if [[ "${status}" -ne 0 ]]; then
    cg_diagnostics "${server_a}" "${server_b}"
  fi
  if [[ "${CG_OPERATOR_OFF}" == "1" ]]; then
    echo "[central-gateway] restoring MCP_CENTRAL_GATEWAY=true on the operator" >&2
    if ! cg_kubectl set env "deployment/${CG_OPERATOR_NAME}" -n "${CG_OPERATOR_NAMESPACE}" MCP_CENTRAL_GATEWAY=true >/dev/null ||
      ! cg_rollout "${CG_OPERATOR_NAMESPACE}" "${CG_OPERATOR_NAME}" 180s >&2; then
      echo "[central-gateway] RESTORE FAILED: the operator may still have MCP_CENTRAL_GATEWAY=false" >&2
      [[ "${status}" -ne 0 ]] || status=1
    fi
  fi
  if [[ "${CG_LIMIT_CHANGED}" == "1" ]]; then
    echo "[central-gateway] restoring TENANT_MAX_IN_FLIGHT on ${CG_GATEWAY_NAME}" >&2
    if ! cg_restore_limit; then
      echo "[central-gateway] RESTORE FAILED: ${CG_GATEWAY_NAME} may still run with the lowered tenant limit" >&2
      [[ "${status}" -ne 0 ]] || status=1
    fi
  fi
  if [[ "${CG_B_SCALED}" == "1" && "${CG_B_CREATED}" != "1" ]]; then
    echo "[central-gateway] restoring the replica count of ${server_b}" >&2
    patch="{\"spec\":{\"replicas\":${CG_B_REPLICAS_ORIGINAL:-null}}}"
    if ! cg_cli server --use-kube patch "${server_b}" --namespace "${CG_SERVER_NAMESPACE}" --type merge --patch "${patch}" >&2; then
      echo "[central-gateway] RESTORE FAILED: ${server_b} may still be scaled to zero" >&2
      [[ "${status}" -ne 0 ]] || status=1
    fi
  fi
  if [[ "${CG_B_CREATED}" == "1" ]]; then
    echo "[central-gateway] deleting the second server ${server_b}" >&2
    if ! cg_cli server --use-kube delete "${server_b}" --namespace "${CG_SERVER_NAMESPACE}" >&2; then
      echo "[central-gateway] fixture retirement failed; retry: mcp-runtime server --use-kube delete ${server_b} --namespace ${CG_SERVER_NAMESPACE}" >&2
      [[ "${status}" -ne 0 ]] || status=1
    fi
  fi
  exit "${status}"
}

cg_restore_limit() {
  local assignment="TENANT_MAX_IN_FLIGHT-"
  [[ -z "${CG_LIMIT_ORIGINAL}" ]] || assignment="TENANT_MAX_IN_FLIGHT=${CG_LIMIT_ORIGINAL}"
  cg_kubectl set env "deployment/${CG_GATEWAY_NAME}" -n "${CG_GATEWAY_NAMESPACE}" -c "${CG_GATEWAY_CONTAINER}" "${assignment}" >/dev/null || return 1
  cg_rollout "${CG_GATEWAY_NAMESPACE}" "${CG_GATEWAY_NAME}" 180s >&2
}

# The port-forwards are started here, in the harness's own shell, so it keeps
# tracking and cleaning them up; everything else runs in a subshell whose EXIT
# trap restores the cluster.
run_e2e_central_gateway_scenario() {
  [[ "$(KUBECONFIG="${KUBECONFIG_FILE}" kubectl config current-context)" == "kind-${CLUSTER_NAME}" ]] || {
    echo "central-gateway E2E requires its explicit Kind target" >&2; return 1; }
  ensure_traefik_port_forward
  if [[ "$(cg_env_value "${CG_OPERATOR_NAMESPACE}" "${CG_OPERATOR_NAME}" MCP_ADAPTER_CERTIFICATES)" == "true" ]]; then
    ensure_traefik_tls_port_forward
  fi
  cg_run_checks
}

cg_run_checks() (
  set -euo pipefail
  local context_name
  context_name="$(KUBECONFIG="${KUBECONFIG_FILE}" kubectl config current-context)"
  [[ "${context_name}" == "kind-${CLUSTER_NAME}" ]] || { echo "central-gateway E2E requires its explicit Kind target" >&2; return 1; }

  CG_DIR="${WORKDIR}/central-gateway"
  CG_ADMIN_LOCAL_PORT="${CENTRAL_GATEWAY_ADMIN_LOCAL_PORT:-19104}"
  mkdir -p "${CG_DIR}"
  local server_a="${SERVER_NAME}" server_b="${CENTRAL_GATEWAY_SECOND_SERVER:-central-gw-b}"
  local switch replicas ready_count pods pod
  local tenant host_a host_b url_a url_b unknown_url baseline_b
  local -a origin_args=(--http-origin "http://127.0.0.1:${TRAEFIK_PORT}")
  local replica_count streams trace_id traceparent log_file services have_session=0
  local latency_samples="${CENTRAL_GATEWAY_LATENCY_SAMPLES:-200}" measure_streams="${CENTRAL_GATEWAY_STREAMS:-20}"
  local max_p50_delta_ms="${CENTRAL_GATEWAY_MAX_P50_DELTA_MS:-100}" measure_limit measure_replicas measure_summary
  local -a metric_args=()

  # The trap reads globals: locals are already out of scope when errexit
  # ends the subshell on bash 3.2.
  CG_SERVER_A="${server_a}"
  CG_SERVER_B="${server_b}"
  trap 'cg_restore "$?"' EXIT

  # --- Servers and public origin ------------------------------------------
  if scenario_selected "oauth" && [[ -n "$(cg_kubectl get mcpserver "${OAUTH_SERVER_NAME}" -n "${CG_SERVER_NAMESPACE}" --ignore-not-found -o name)" ]]; then
    server_b="${OAUTH_SERVER_NAME}"
    CG_SERVER_B="${server_b}"
    log_line info "[central-gateway] servers: A=${server_a}, B=${server_b} (both already deployed by the harness)"
  else
    log_line info "[central-gateway] servers: A=${server_a}; deploying B=${server_b} through the CLI (the OAuth server is not part of this run)"
    cg_deploy_fixture "${server_b}"
  fi

  # A route on Traefik's websecure entry point (adapter certificates) is
  # called through the TLS port-forward, any other through the HTTP one. The
  # direct route that replaces a central route keeps its entry points.
  if [[ -n "${TRAEFIK_TLS_PORT_FORWARD_PID:-}" ]]; then
    origin_args+=(--https-origin "https://127.0.0.1:${TRAEFIK_TLS_PORT}")
  fi

  # --- 1. Routing through the central gateway -----------------------------
  cg_step 1 "servers are routed through the central gateway"
  switch="$(cg_env_value "${CG_OPERATOR_NAMESPACE}" "${CG_OPERATOR_NAME}" MCP_CENTRAL_GATEWAY)"
  [[ "${switch}" == "true" ]] || cg_fail "operator env MCP_CENTRAL_GATEWAY is '${switch}', want 'true' (setup must enable the central gateway)"

  cg_rollout "${CG_GATEWAY_NAMESPACE}" "${CG_GATEWAY_NAME}" 180s ||
    cg_fail "deployment/${CG_GATEWAY_NAME} in ${CG_GATEWAY_NAMESPACE} is not rolled out"
  cg_poll 120 2 gateway-settled "the central gateway pods did not settle" cg_gateway_settled_probe
  replicas="$(cg_kubectl get deployment "${CG_GATEWAY_NAME}" -n "${CG_GATEWAY_NAMESPACE}" -o jsonpath='{.spec.replicas}')"
  ready_count="$(cg_kubectl get deployment "${CG_GATEWAY_NAME}" -n "${CG_GATEWAY_NAMESPACE}" -o jsonpath='{.status.readyReplicas}')"
  if [[ ${#TEST_MODE_REPLICA_ARGS[@]} -gt 0 ]]; then
    [[ "${replicas}" == "2" && "${ready_count}" == "2" ]] ||
      cg_fail "the central gateway has ${ready_count:-0} ready of ${replicas:-0} replicas, want 2 ready replicas"
    log_line info "[central-gateway] 2 of 2 central gateway replicas are ready"
  else
    # setup --test-mode renders every platform Deployment with one replica
    # unless E2E_TEST_MULTI_REPLICA is set, and the harness asserts that.
    [[ -n "${replicas}" && "${ready_count}" == "${replicas}" ]] ||
      cg_fail "the central gateway has ${ready_count:-0} ready of ${replicas:-0} replicas"
    log_line info "[central-gateway] ${ready_count} of ${replicas} central gateway replicas ready; the 2-replica assertion needs E2E_TEST_MULTI_REPLICA=1 (single-replica test profile)"
  fi

  cg_poll 300 2 central-state "the servers are not routed through the central gateway" \
    cg_central_state_probe "${server_a}" "${server_b}"
  cg_poll 90 3 served-table "the central gateway pods do not serve the route table of the ConfigMap" cg_served_probe
  log_line info "[central-gateway] $(cg_py routes --configmap "${CG_DIR}/routes-configmap.json"); central IngressRoutes present, direct routes absent, CentralRouteReady=True"

  tenant="$(cg_py route-field --configmap "${CG_DIR}/routes-configmap.json" --server "${CG_SERVER_NAMESPACE}/${server_a}" --field tenant)"
  url_a="$(cg_py route-url --configmap "${CG_DIR}/routes-configmap.json" --ingressroutes "${CG_DIR}/central-ingressroutes.json" \
    "${origin_args[@]}" --server "${CG_SERVER_NAMESPACE}/${server_a}")"
  url_b="$(cg_py route-url --configmap "${CG_DIR}/routes-configmap.json" --ingressroutes "${CG_DIR}/central-ingressroutes.json" \
    "${origin_args[@]}" --server "${CG_SERVER_NAMESPACE}/${server_b}")"
  host_a="$(cg_py route-field --configmap "${CG_DIR}/routes-configmap.json" --server "${CG_SERVER_NAMESPACE}/${server_a}" --field host)"
  host_b="$(cg_py route-field --configmap "${CG_DIR}/routes-configmap.json" --server "${CG_SERVER_NAMESPACE}/${server_b}" --field host)"
  host_a="${host_a:-${SERVER_HOST}}"
  host_b="${host_b:-${SERVER_HOST}}"
  # Traefik matches the route by string prefix, the gateway by path segment:
  # this path reaches the gateway and belongs to no server.
  unknown_url="${url_a}-central-gateway-e2e-unknown"

  cg_poll 120 2 initialize-a "initialize on ${server_a} through its public route did not return 200 from the server" \
    cg_request_probe "${url_a}" "${host_a}" --expect-status 200 --expect-marker absent
  log_line mcp "[central-gateway] initialize on ${server_a}: 200 without X-MCP-Central-Gateway"
  # Server B answers 200, or 401 when it is the OAuth server: record what a
  # healthy relayed answer looks like before any fault is injected.
  cg_poll 120 2 initialize-b "${server_b} did not answer through its public route with a relayed 200 or 401" \
    cg_request_probe "${url_b}" "${host_b}" --expect-status 200 --expect-status 401 --expect-marker absent
  baseline_b="$(cg_py request --url "${url_b}" --host "${host_b}" --initialize --protocol "${MCP_PROTOCOL_VERSION}" \
    --expect-status 200 --expect-status 401 --expect-marker absent --print-status)" ||
    cg_fail "${server_b} stopped answering through its public route"
  log_line mcp "[central-gateway] initialize on ${server_b}: ${baseline_b} without X-MCP-Central-Gateway (healthy baseline)"
  cg_poll 60 2 unknown-path "an unknown path on the MCP host did not return 404 route_not_found from the central gateway" \
    cg_request_probe "${unknown_url}" "${host_a}" --expect-status 404 --expect-error route_not_found --expect-marker present
  log_line mcp "[central-gateway] unknown path: 404 route_not_found with X-MCP-Central-Gateway: 1"

  if [[ -n "${ADAPTER_PROXY_PID:-}" && -n "${MCP_TRUST_SESSION_URL:-}" ]] && kill -0 "${ADAPTER_PROXY_PID}" 2>/dev/null && cg_session_call_probe; then
    have_session=1
    log_line mcp "[central-gateway] the harness's enrolled adapter session calls aaa-ping through the central route"
  else
    log_line info "[central-gateway] no usable pre-issued adapter session in this run; the rollback step checks unauthenticated initialize only"
  fi

  # --- 2. Tenant limit shared across two servers --------------------------
  cg_step 2 "one tenant limit is shared by ${server_a} and ${server_b} (tenant ${tenant})"
  replica_count="$(cg_env_value "${CG_GATEWAY_NAMESPACE}" "${CG_GATEWAY_NAME}" REPLICA_COUNT)"
  [[ "${replica_count}" =~ ^[1-9][0-9]*$ ]] || cg_fail "deployment/${CG_GATEWAY_NAME} has REPLICA_COUNT='${replica_count}', want a positive integer"
  CG_LIMIT_ORIGINAL="$(cg_env_value "${CG_GATEWAY_NAMESPACE}" "${CG_GATEWAY_NAME}" TENANT_MAX_IN_FLIGHT)"
  # Each replica enforces ceil(limit / REPLICA_COUNT): this leaves one
  # in-flight request per tenant per replica.
  log_line info "[mutation] kubectl set env deployment/${CG_GATEWAY_NAME} TENANT_MAX_IN_FLIGHT=${replica_count} (was '${CG_LIMIT_ORIGINAL:-unset}'; test-only, restored below)"
  CG_LIMIT_CHANGED=1
  cg_kubectl set env "deployment/${CG_GATEWAY_NAME}" -n "${CG_GATEWAY_NAMESPACE}" -c "${CG_GATEWAY_CONTAINER}" \
    "TENANT_MAX_IN_FLIGHT=${replica_count}" >/dev/null
  cg_rollout "${CG_GATEWAY_NAMESPACE}" "${CG_GATEWAY_NAME}" 180s || cg_fail "the central gateway did not roll out with the lowered tenant limit"
  cg_poll 120 2 gateway-settled "the central gateway pods did not settle after lowering the tenant limit" cg_gateway_settled_probe
  cg_poll 90 3 served-table "the restarted central gateway pods do not serve the route table" cg_served_probe
  cg_poll 60 2 initialize-a "${server_a} does not answer through the restarted central gateway" \
    cg_request_probe "${url_a}" "${host_a}" --expect-status 200 --expect-marker absent

  pods="$(cg_gateway_pods)"
  ready_count="$(printf '%s\n' "${pods}" | grep -c . || true)"
  # The example server has no slow tool, so the in-flight share is held with
  # the server's long-lived GET event streams: three per replica plus two fill
  # every replica even when Traefik does not spread them evenly.
  streams=$((3 * ready_count + 2))
  log_line info "[central-gateway] opening ${streams} event streams on ${server_a}, then probing ${server_a}, ${server_b} and every other tenant in the route table"
  cg_py shared-limit --configmap "${CG_DIR}/routes-configmap.json" --ingressroutes "${CG_DIR}/central-ingressroutes.json" \
    "${origin_args[@]}" --default-host "${SERVER_HOST}" \
    --server-a "${CG_SERVER_NAMESPACE}/${server_a}" --server-b "${CG_SERVER_NAMESPACE}/${server_b}" \
    --protocol "${MCP_PROTOCOL_VERSION}" --streams "${streams}" --probes 6 --out "${CG_DIR}/shared-limit.json" ||
    cg_fail "the tenant limit was not enforced across ${server_a} and ${server_b} (see ${CG_DIR}/shared-limit.json)"

  # Read the limit decisions back per tenant from each replica before the
  # restore restarts them and resets the counters.
  for pod in ${pods}; do
    cg_gateway_admin "${pod}" /metrics "${CG_DIR}/metrics-${pod}.txt" || cg_fail "cannot read /metrics of central gateway pod ${pod}"
    metric_args+=(--file "${CG_DIR}/metrics-${pod}.txt")
  done
  cg_py metrics --tenant "${tenant}" --outcome tenant_limit_exceeded "${metric_args[@]}" ||
    cg_fail "mcp_central_gateway_requests_total does not attribute the limit to tenant ${tenant} only"
  if [[ "$(python3 -c 'import json,sys; print(len(json.load(open(sys.argv[1]))["other_tenant_servers"]))' "${CG_DIR}/shared-limit.json")" == "0" ]]; then
    log_line info "[central-gateway] LIMITATION: the route table holds one tenant, so no other tenant's server was called; isolation is asserted only through the gateway metric's tenant label"
  else
    log_line info "[central-gateway] servers of other tenants were called during the limit and were not limited"
  fi

  cg_restore_limit || cg_fail "could not restore TENANT_MAX_IN_FLIGHT on deployment/${CG_GATEWAY_NAME}"
  CG_LIMIT_CHANGED=0
  cg_poll 120 2 gateway-settled "the central gateway pods did not settle after restoring the tenant limit" cg_gateway_settled_probe
  cg_poll 90 3 served-table "the central gateway pods do not serve the route table after the restore" cg_served_probe
  cg_poll 60 2 initialize-a "${server_a} is still limited after the tenant limit was restored" \
    cg_request_probe "${url_a}" "${host_a}" --expect-status 200 --expect-marker absent
  cg_poll 60 2 initialize-b "${server_b} is still limited after the tenant limit was restored" \
    cg_request_probe "${url_b}" "${host_b}" --expect-status "${baseline_b}" --expect-marker absent

  # --- 3. Unhealthy target isolation --------------------------------------
  cg_step 3 "an unavailable ${server_b} does not affect ${server_a}"
  CG_B_REPLICAS_ORIGINAL="$(cg_kubectl get mcpserver "${server_b}" -n "${CG_SERVER_NAMESPACE}" -o jsonpath='{.spec.replicas}')"
  [[ "${CG_B_REPLICAS_ORIGINAL}" =~ ^[1-9][0-9]*$ ]] || CG_B_REPLICAS_ORIGINAL=""
  log_line info "[mutation] server patch ${server_b} spec.replicas=0 (was '${CG_B_REPLICAS_ORIGINAL:-unset}'; test-only, restored below)"
  CG_B_SCALED=1
  cg_cli server --use-kube patch "${server_b}" --namespace "${CG_SERVER_NAMESPACE}" --type merge --patch '{"spec":{"replicas":0}}'
  cg_kubectl wait --for=jsonpath='{.spec.replicas}'=0 "deployment/${server_b}" -n "${CG_SERVER_NAMESPACE}" --timeout=120s >/dev/null ||
    cg_fail "the operator did not scale deployment/${server_b} to zero"
  cg_poll 180 2 scaled-to-zero "the pods of ${server_b} did not terminate" cg_no_pods_probe "${server_b}"
  cg_py isolation --url-a "${url_a}" --host-a "${host_a}" --url-b "${url_b}" --host-b "${host_b}" \
    --protocol "${MCP_PROTOCOL_VERSION}" --deadline 150 --interval 1 --out "${CG_DIR}/isolation.json" ||
    cg_fail "target isolation failed with ${server_b} scaled to zero (see ${CG_DIR}/isolation.json)"

  cg_cli server --use-kube patch "${server_b}" --namespace "${CG_SERVER_NAMESPACE}" --type merge \
    --patch "{\"spec\":{\"replicas\":${CG_B_REPLICAS_ORIGINAL:-null}}}"
  CG_B_SCALED=0
  cg_kubectl wait --for=jsonpath='{.status.readyReplicas}'="${CG_B_REPLICAS_ORIGINAL:-1}" "deployment/${server_b}" -n "${CG_SERVER_NAMESPACE}" --timeout=300s >/dev/null ||
    cg_fail "deployment/${server_b} did not get a ready pod after the restore"
  cg_rollout "${CG_SERVER_NAMESPACE}" "${server_b}" 300s || cg_fail "deployment/${server_b} did not roll out after the restore"
  cg_poll 180 2 initialize-b "${server_b} did not answer again through the central gateway after it was scaled back" \
    cg_request_probe "${url_b}" "${host_b}" --expect-status "${baseline_b}" --expect-marker absent
  log_line mcp "[central-gateway] ${server_b} answers ${baseline_b} again after the restore"

  # --- 4. Forged identity -------------------------------------------------
  cg_step 4 "a caller-supplied ${CG_FORGED_HEADER} is not trusted"
  cg_py forged --url "${url_a}" --host "${host_a}" --protocol "${MCP_PROTOCOL_VERSION}" \
    --header-name "${CG_FORGED_HEADER}" --header-value "${CG_FORGED_VALUE}" ||
    cg_fail "a forged ${CG_FORGED_HEADER} changed the sidecar's decision on ${server_a}"

  # --- 5. Trace correlation -----------------------------------------------
  cg_step 5 "one trace id is kept from the edge to the sidecar"
  trace_id="$(python3 -c 'import secrets; print(secrets.token_hex(16))')"
  traceparent="00-${trace_id}-$(python3 -c 'import secrets; print(secrets.token_hex(8))')-01"
  cg_py request --url "${url_a}" --host "${host_a}" --initialize --protocol "${MCP_PROTOCOL_VERSION}" \
    --header "traceparent=${traceparent}" --expect-status 200 --expect-marker absent --expect-header "X-Trace-ID=${trace_id}" ||
    cg_fail "a forwarded request did not answer with X-Trace-ID ${trace_id} from its traceparent"
  cg_py request --url "${unknown_url}" --host "${host_a}" --initialize --protocol "${MCP_PROTOCOL_VERSION}" \
    --header "traceparent=${traceparent}" --expect-status 404 --expect-marker present --expect-header "X-Trace-ID=${trace_id}" ||
    cg_fail "a central gateway denial did not answer with X-Trace-ID ${trace_id} from its traceparent"
  # Container logs are the cheapest reliable evidence: the sidecar logs every
  # request and the gateway logs every edge denial, both with trace_id, and
  # there is no ingestion delay or dependency on the observability scenario.
  log_file="$(mktemp "${CG_DIR}/trace-logs.XXXXXX")"
  cg_poll 45 3 trace-sidecar "the sidecar of ${server_a} did not log the request under the caller's trace id" \
    cg_trace_logged "${trace_id}" "${log_file}" "${CG_SERVER_NAMESPACE}" "app=${server_a}" mcp-gateway trace_id
  cg_poll 45 3 trace-edge "the central gateway did not log its denial under the caller's trace id" \
    cg_trace_logged "${trace_id}" "${log_file}" "${CG_GATEWAY_NAMESPACE}" "app=${CG_GATEWAY_NAME}" "${CG_GATEWAY_CONTAINER}" route_not_found
  rm -f "${log_file}"
  log_line info "[central-gateway] trace ${trace_id}: X-Trace-ID on both answers, sidecar request log and central gateway denial log"
  if port_is_listening "${TEMPO_PORT}" && curl -fsS --max-time 10 "http://127.0.0.1:${TEMPO_PORT}/api/traces/${trace_id}" >"${CG_DIR}/tempo-trace.json" 2>/dev/null &&
    services="$(cg_py trace-services --file "${CG_DIR}/tempo-trace.json" 2>/dev/null)"; then
    log_line info "[central-gateway] Tempo (informational, not gating) already holds trace ${trace_id} from: ${services:-no service}"
  else
    log_line info "[central-gateway] Tempo not consulted or trace not ingested yet (informational, not gating)"
  fi

  # --- 6. Streaming -------------------------------------------------------
  cg_step 6 "an event stream through the central route stays open"
  cg_py stream --url "${url_a}" --host "${host_a}" --protocol "${MCP_PROTOCOL_VERSION}" --hold 5 --out "${CG_DIR}/stream.json" ||
    cg_fail "the GET event stream of ${server_a} was not delivered and held open through the central gateway"

  # --- Measurement: central route -----------------------------------------
  # Taken here because the tenant limit lowered in step 2 and server B scaled
  # down in step 3 are both restored, and the rollback of step 7 follows at
  # once, which keeps the two latency sets as close in time as the switch
  # allows. Recorded on Kind; not a capacity result.
  measure_limit="$(cg_env_value "${CG_GATEWAY_NAMESPACE}" "${CG_GATEWAY_NAME}" TENANT_MAX_IN_FLIGHT)"
  [[ "${measure_limit}" == "${CG_LIMIT_ORIGINAL}" ]] ||
    cg_fail "TENANT_MAX_IN_FLIGHT is '${measure_limit}', want the restored '${CG_LIMIT_ORIGINAL:-unset}' before measuring"
  # An unset or non-numeric limit is recorded as unknown, not guessed.
  [[ "${measure_limit}" =~ ^[0-9]+$ ]] || measure_limit=-1
  cg_poll 120 2 gateway-settled "the central gateway pods are not settled before the measurement" cg_gateway_settled_probe
  measure_replicas="$(cg_gateway_pods | grep -c . || true)"
  [[ "${measure_replicas}" =~ ^[1-9][0-9]*$ ]] || cg_fail "cannot count the ready central gateway pods before the measurement"
  log_line info "[central-gateway] measurement: ${latency_samples} sequential initialize requests on ${server_a} through the central route (${measure_replicas} gateway replica(s))"
  cg_py latency --route central --url "${url_a}" --host "${host_a}" --protocol "${MCP_PROTOCOL_VERSION}" \
    --samples "${latency_samples}" --out "${CG_DIR}/latency-central.json" ||
    cg_fail "the central route latency was not measured: every request must be a relayed 200 and CENTRAL_GATEWAY_LATENCY_SAMPLES at least 100"
  log_line info "[central-gateway] measurement: ${measure_streams} concurrent event streams on ${server_a} through the central route"
  cg_py stream-concurrency --url "${url_a}" --host "${host_a}" --protocol "${MCP_PROTOCOL_VERSION}" \
    --streams "${measure_streams}" --hold 5 --tenant-max-in-flight "${measure_limit}" --replica-count "${replica_count}" \
    --out "${CG_DIR}/stream-concurrency.json" ||
    cg_fail "${measure_streams} concurrent event streams were not all admitted and held through the central gateway (see ${CG_DIR}/stream-concurrency.json)"

  # --- 7. Rollback switch -------------------------------------------------
  cg_step 7 "MCP_CENTRAL_GATEWAY=false returns the servers to direct routes, true brings the central routes back"
  log_line info "[mutation] kubectl set env deployment/${CG_OPERATOR_NAME} MCP_CENTRAL_GATEWAY=false (the documented rollback; restored below)"
  CG_OPERATOR_OFF=1
  cg_kubectl set env "deployment/${CG_OPERATOR_NAME}" -n "${CG_OPERATOR_NAMESPACE}" MCP_CENTRAL_GATEWAY=false >/dev/null
  cg_rollout "${CG_OPERATOR_NAMESPACE}" "${CG_OPERATOR_NAME}" 180s || cg_fail "the operator did not roll out with MCP_CENTRAL_GATEWAY=false"
  cg_poll 420 3 direct-state "the rollback switch did not return the servers to direct routes" \
    cg_direct_state_probe "${server_a}" "${server_b}"
  cg_poll 90 3 served-table "the central gateway pods still serve routes after the rollback" cg_served_probe
  cg_poll 300 2 initialize-a-direct "initialize on ${server_a} does not succeed on its direct route" \
    cg_request_probe "${url_a}" "${host_a}" --expect-status 200 --expect-marker absent
  cg_poll 300 2 initialize-b-direct "${server_b} does not answer on its direct route" \
    cg_request_probe "${url_b}" "${host_b}" --expect-status "${baseline_b}" --expect-marker absent
  # Polled like every other request here: one request right after Traefik drops
  # the central routers timed out once in CI. A gateway that keeps answering
  # still fails, because the marker never goes away within the window.
  cg_poll 60 2 unknown-path-direct "the central gateway still answers on the MCP host after the rollback" \
    cg_request_probe "${unknown_url}" "${host_a}" --expect-marker absent
  if [[ "${have_session}" == "1" ]]; then
    cg_poll 120 3 session-direct "the pre-issued adapter session does not work on the direct route" cg_session_call_probe
    log_line mcp "[central-gateway] the pre-issued adapter session still calls aaa-ping on the direct route"
  fi
  # Measurement: the same requests on the direct route, which serves only
  # inside this window. The unknown-path check above showed that the central
  # gateway no longer answers on the MCP host.
  log_line info "[central-gateway] measurement: ${latency_samples} sequential initialize requests on ${server_a} through the direct route"
  cg_py latency --route direct --url "${url_a}" --host "${host_a}" --protocol "${MCP_PROTOCOL_VERSION}" \
    --samples "${latency_samples}" --out "${CG_DIR}/latency-direct.json" ||
    cg_fail "the direct route latency was not measured: every request must be a relayed 200"
  log_line info "[central-gateway] rollback: direct routes present, central routes and route table empty, calls succeed without the gateway"

  cg_kubectl set env "deployment/${CG_OPERATOR_NAME}" -n "${CG_OPERATOR_NAMESPACE}" MCP_CENTRAL_GATEWAY=true >/dev/null
  cg_rollout "${CG_OPERATOR_NAMESPACE}" "${CG_OPERATOR_NAME}" 180s || cg_fail "the operator did not roll out with MCP_CENTRAL_GATEWAY=true"
  CG_OPERATOR_OFF=0
  cg_poll 420 3 central-state "the central routes were not restored after MCP_CENTRAL_GATEWAY=true" \
    cg_central_state_probe "${server_a}" "${server_b}"
  cg_poll 90 3 served-table "the central gateway pods do not serve the restored route table" cg_served_probe
  cg_poll 300 2 initialize-a "initialize on ${server_a} does not succeed after the central route was restored" \
    cg_request_probe "${url_a}" "${host_a}" --expect-status 200 --expect-marker absent
  cg_poll 300 2 initialize-b "${server_b} does not answer after the central route was restored" \
    cg_request_probe "${url_b}" "${host_b}" --expect-status "${baseline_b}" --expect-marker absent
  cg_poll 120 2 unknown-path "the central gateway does not answer on the MCP host after the central route was restored" \
    cg_request_probe "${unknown_url}" "${host_a}" --expect-status 404 --expect-error route_not_found --expect-marker present
  if [[ "${have_session}" == "1" ]]; then
    cg_poll 120 3 session-restored "the pre-issued adapter session does not work after the central route was restored" cg_session_call_probe
    log_line mcp "[central-gateway] the pre-issued adapter session calls aaa-ping through the restored central route"
  fi

  # The result is written before the ceiling is judged, and only after the
  # rollback drill has put the central routes back.
  measure_summary="$(cg_py measurement --central "${CG_DIR}/latency-central.json" --direct "${CG_DIR}/latency-direct.json" \
    --streams "${CG_DIR}/stream-concurrency.json" --gateway-replicas "${measure_replicas}" --replica-count "${replica_count}" \
    --tenant-max-in-flight "${measure_limit}" --max-p50-delta-ms "${max_p50_delta_ms}" --out "${CG_DIR}/measurement.json")" ||
    cg_fail "measurement failed (CENTRAL_GATEWAY_MAX_P50_DELTA_MS=${max_p50_delta_ms}; see ${CG_DIR}/measurement.json): ${measure_summary:-no result}"
  log_line info "[central-gateway] measurement: ${measure_summary}"

  log_line info "[central-gateway] all seven checks passed; measurement recorded in ${CG_DIR}/measurement.json"
)
