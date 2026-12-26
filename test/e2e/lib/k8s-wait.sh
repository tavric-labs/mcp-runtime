#!/usr/bin/env bash
# Event-driven Kubernetes-state waits for the disposable Kind QA harness.
# Helpers here only read cluster state (kubectl get/wait) and fail loudly;
# none of them mask a timeout. Offline contract: k8s_wait_helpers_test.sh.

# e2e_wait_deleted <kind/name> <namespace> <timeout>
# kubectl treats an already-absent object as deleted, so success means gone.
e2e_wait_deleted() {
  local resource="$1" namespace="$2" timeout="${3:-120s}"
  if ! kubectl wait --for=delete "${resource}" -n "${namespace}" --timeout="${timeout}"; then
    echo "[wait][fail] ${resource} in ${namespace} was not deleted within ${timeout}" >&2
    return 1
  fi
}

# e2e_wait_service_endpoint <name> <namespace> <timeout-seconds>
# Waits until Endpoints/<name> has a ready address. The object may not exist
# yet (the controller creates it after the Service gets a selected Pod), and
# `kubectl wait --for=jsonpath` errors immediately on a missing object, so wait
# for creation first. Both waits share one ceiling.
e2e_wait_service_endpoint() {
  local name="$1" namespace="$2" timeout="${3:-120}" end remaining
  end=$((SECONDS + timeout))
  if ! kubectl wait --for=create "endpoints/${name}" -n "${namespace}" --timeout="${timeout}s"; then
    echo "[wait][fail] endpoints/${name} in ${namespace} was not created within ${timeout}s" >&2
    return 1
  fi
  remaining=$((end - SECONDS))
  ((remaining >= 1)) || remaining=1
  if ! kubectl wait --for=jsonpath='{.subsets[0].addresses[0].ip}' "endpoints/${name}" -n "${namespace}" --timeout="${remaining}s"; then
    echo "[wait][fail] endpoints/${name} in ${namespace} had no ready address within ${timeout}s" >&2
    return 1
  fi
}

# e2e_workloads_ready_from_json <expected-kafka-replicas> < `kubectl get deploy,sts,ds,job -A -o json`
# Evaluates every platform workload once with the rollout-status predicate:
# observedGeneration == generation and replicas == readyReplicas ==
# updatedReplicas == spec.replicas (DaemonSet: desired == updated == ready),
# plus the kafka-topic-init Job having succeeded. Any missing workload or
# unparsable input is "not ready".
e2e_workloads_ready_from_json() {
  python3 -c '
import json, sys
kafka_replicas = int(sys.argv[1])
try:
    items = json.load(sys.stdin)["items"]
except Exception:
    raise SystemExit(1)
index = {(i["kind"], i["metadata"]["namespace"], i["metadata"]["name"]): i for i in items}
required = [
    ("Deployment", "registry", "registry"),
    ("Deployment", "mcp-runtime", "mcp-runtime-operator-controller-manager"),
    ("Deployment", "traefik", "traefik"),
    ("Deployment", "mcp-platform", "mcp-platform-api"),
    ("Deployment", "mcp-platform", "mcp-runtime-api"),
    ("Deployment", "mcp-observability", "mcp-analytics-api"),
    ("Deployment", "mcp-platform", "mcp-platform-gateway"),
    ("Deployment", "mcp-platform", "mcp-ui"),
    ("StatefulSet", "mcp-platform", "mcp-postgres"),
    ("Deployment", "mcp-observability", "mcp-ingest"),
    ("Deployment", "mcp-observability", "mcp-processor"),
    ("StatefulSet", "mcp-observability", "clickhouse"),
    ("StatefulSet", "mcp-observability", "kafka"),
    ("DaemonSet", "mcp-log-collector", "promtail"),
    ("StatefulSet", "mcp-observability", "loki"),
    ("StatefulSet", "mcp-observability", "tempo"),
]
def num(status, key):
    return status.get(key, 0) or 0
for key in required:
    item = index.get(key)
    if item is None:
        raise SystemExit(1)
    status = item.get("status", {})
    if status.get("observedGeneration", 0) != item["metadata"].get("generation", 0):
        raise SystemExit(1)
    if key[0] == "DaemonSet":
        desired = num(status, "desiredNumberScheduled")
        if not desired == num(status, "updatedNumberScheduled") == num(status, "numberReady"):
            raise SystemExit(1)
        continue
    want = item.get("spec", {}).get("replicas", 1)
    if key[2] == "kafka" and key[0] == "StatefulSet" and want != kafka_replicas:
        raise SystemExit(1)
    if not want == num(status, "replicas") == num(status, "readyReplicas") == num(status, "updatedReplicas"):
        raise SystemExit(1)
job = index.get(("Job", "mcp-observability", "kafka-topic-init"))
if job is None or num(job.get("status", {}), "succeeded") < 1:
    raise SystemExit(1)
' "$1"
}

# e2e_registry_unauth_denied <url> [attempts]
# The unauthenticated public registry catalog must be 401/403. A 2xx is a
# security failure and fails on the first attempt; 000/404/5xx (route or
# port-forward still converging) are retried.
e2e_registry_unauth_denied() {
  local url="$1" attempts="${2:-12}" attempt status=""
  for ((attempt = 1; attempt <= attempts; attempt++)); do
    if declare -F recover_traefik_port_forward_if_needed >/dev/null; then
      recover_traefik_port_forward_if_needed || true
    fi
    status="$(curl -sS -o /dev/null -w '%{http_code}' -H "Host: registry.local" "${url}" || true)"
    case "${status}" in
      401 | 403) return 0 ;;
      2??)
        echo "[registry][fail] unauthenticated public registry catalog returned ${status}, want 401 or 403" >&2
        return 1
        ;;
    esac
    echo "[registry] unauthenticated public registry catalog returned ${status:-empty} on attempt ${attempt}/${attempts}; retrying"
    sleep 2
  done
  echo "[registry][fail] unauthenticated public registry catalog returned ${status:-empty}, want 401 or 403" >&2
  return 1
}
