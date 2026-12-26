#!/usr/bin/env bash
# Offline contract for the event-driven Kubernetes waits: fake kubectl/curl/sleep,
# no cluster, no Docker.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "${TMP}"' EXIT
mkdir -p "${TMP}/bin"
export KUBECONFIG=/dev/null
export FAKE_LOG="${TMP}/calls.log"
export PATH="${TMP}/bin:${PATH}"
: >"${FAKE_LOG}"

printf '#!/usr/bin/env bash\necho "sleep $*" >>"${FAKE_LOG}"\n' >"${TMP}/bin/sleep"
cat >"${TMP}/bin/kubectl" <<'SH'
#!/usr/bin/env bash
echo "kubectl $*" >>"${FAKE_LOG}"
case "$1" in
  wait) exit "${FAKE_WAIT_RC:-0}" ;;
  get) [[ "$*" == *"{.metadata.generation}"* ]] && echo 7; exit 0 ;;
esac
SH
cat >"${TMP}/bin/curl" <<'SH'
#!/usr/bin/env bash
echo "curl" >>"${FAKE_LOG}"
n="$(grep -c '^curl$' "${FAKE_LOG}")"
IFS=, read -r -a seq <<<"${FAKE_CURL_STATUSES}"
idx=$((n - 1)); ((idx < ${#seq[@]})) || idx=$((${#seq[@]} - 1))
printf '%s' "${seq[idx]}"
SH
chmod +x "${TMP}/bin/"*

# shellcheck source=lib/k8s-wait.sh
source "${SCRIPT_DIR}/lib/k8s-wait.sh"
# shellcheck source=lib/rollout-diagnostics.sh
source "${SCRIPT_DIR}/lib/rollout-diagnostics.sh"
# shellcheck source=scenarios/port-transition.sh
source "${SCRIPT_DIR}/scenarios/port-transition.sh"
export SERVER_NAME=demo

fail() { echo "[fail] $*" >&2; exit 1; }
reset() { : >"${FAKE_LOG}"; }

# 1. delete-wait: success, and a timeout must propagate instead of being masked.
FAKE_WAIT_RC=0 e2e_wait_deleted mcpserver/demo ns 5s
grep -qF 'kubectl wait --for=delete mcpserver/demo -n ns --timeout=5s' "${FAKE_LOG}" || fail "delete wait args"
if FAKE_WAIT_RC=1 e2e_wait_deleted mcpserver/demo ns 5s 2>"${TMP}/err"; then fail "delete-wait timeout was masked"; fi
grep -q 'not deleted within 5s' "${TMP}/err" || fail "delete-wait failure message missing"

# 2. unauthenticated registry catalog: 2xx fails on the very first attempt.
reset
if FAKE_CURL_STATUSES=200 e2e_registry_unauth_denied http://x 12 2>"${TMP}/err"; then fail "2xx accepted"; fi
[[ "$(grep -c '^curl$' "${FAKE_LOG}")" == 1 ]] || fail "2xx was retried"
grep -q 'returned 200' "${TMP}/err" || fail "2xx message"
reset
FAKE_CURL_STATUSES=401 e2e_registry_unauth_denied http://x 12 || fail "401 rejected"
reset
FAKE_CURL_STATUSES=403 e2e_registry_unauth_denied http://x 12 || fail "403 rejected"
# 000/404/502 are retried until 401.
reset
FAKE_CURL_STATUSES=000,404,502,401 e2e_registry_unauth_denied http://x 12 >/dev/null || fail "transient statuses not retried"
[[ "$(grep -c '^curl$' "${FAKE_LOG}")" == 4 ]] || fail "wrong retry count"
# Never converging exhausts exactly the attempt budget and fails.
reset
if FAKE_CURL_STATUSES=404 e2e_registry_unauth_denied http://x 3 >/dev/null 2>&1; then fail "404 forever passed"; fi
[[ "$(grep -c '^curl$' "${FAKE_LOG}")" == 3 ]] || fail "attempt budget"

# 3. workload readiness predicate: evaluated once from one JSON document.
python3 - "${TMP}/ready.json" "${TMP}/notready.json" <<'PY'
import json, sys, copy
req = [("Deployment","registry","registry"),("Deployment","mcp-runtime","mcp-runtime-operator-controller-manager"),
("Deployment","traefik","traefik"),("Deployment","mcp-platform","mcp-platform-api"),("Deployment","mcp-platform","mcp-runtime-api"),
("Deployment","mcp-observability","mcp-analytics-api"),("Deployment","mcp-platform","mcp-platform-gateway"),("Deployment","mcp-platform","mcp-ui"),
("StatefulSet","mcp-platform","mcp-postgres"),("Deployment","mcp-observability","mcp-ingest"),("Deployment","mcp-observability","mcp-processor"),
("StatefulSet","mcp-observability","clickhouse"),("StatefulSet","mcp-observability","kafka"),("DaemonSet","mcp-log-collector","promtail"),
("StatefulSet","mcp-observability","loki"),("StatefulSet","mcp-observability","tempo")]
items = []
for kind, ns, name in req:
    item = {"kind": kind, "metadata": {"namespace": ns, "name": name, "generation": 3}}
    if kind == "DaemonSet":
        item["status"] = {"observedGeneration": 3, "desiredNumberScheduled": 1, "updatedNumberScheduled": 1, "numberReady": 1}
    else:
        item["spec"] = {"replicas": 1}
        item["status"] = {"observedGeneration": 3, "replicas": 1, "readyReplicas": 1, "updatedReplicas": 1}
    items.append(item)
items.append({"kind":"Job","metadata":{"namespace":"mcp-observability","name":"kafka-topic-init"},"status":{"succeeded":1}})
json.dump({"items": items}, open(sys.argv[1], "w"))
bad = copy.deepcopy(items)
bad[3]["status"]["readyReplicas"] = 0
json.dump({"items": bad}, open(sys.argv[2] + ".ready", "w"))
stale = copy.deepcopy(items); stale[0]["status"]["observedGeneration"] = 2
json.dump({"items": stale}, open(sys.argv[2] + ".stale", "w"))
nojob = copy.deepcopy(items)[:-1]
json.dump({"items": nojob}, open(sys.argv[2] + ".nojob", "w"))
unfinished = copy.deepcopy(items); unfinished[-1]["status"] = {"active": 1}
json.dump({"items": unfinished}, open(sys.argv[2] + ".unfinished", "w"))
PY
e2e_workloads_ready_from_json 1 <"${TMP}/ready.json" || fail "ready fixture rejected"
if e2e_workloads_ready_from_json 3 <"${TMP}/ready.json"; then fail "kafka replica mismatch accepted"; fi
for variant in ready stale nojob unfinished; do
  if e2e_workloads_ready_from_json 1 <"${TMP}/notready.json.${variant}"; then fail "not-ready fixture ${variant} accepted"; fi
done
if echo 'not json' | e2e_workloads_ready_from_json 1; then fail "garbage accepted"; fi

# 4. port-transition waits keep their ceilings and propagate timeouts.
reset
FAKE_WAIT_RC=0 port_transition_wait_deployment_ready False 120
grep -qF 'observedGeneration}=7 mcpserver/demo -n mcp-servers-org --timeout=120s' "${FAKE_LOG}" || fail "generation wait"
grep -qF 'status}=False mcpserver/demo' "${FAKE_LOG}" || fail "status wait"
if FAKE_WAIT_RC=1 port_transition_wait_deployment_ready True 180; then fail "readiness timeout masked"; fi
reset
FAKE_WAIT_RC=0 port_transition_wait_target_port 8101 180
grep -qF 'targetPort}=8101 service/demo -n mcp-servers-org --timeout=180s' "${FAKE_LOG}" || fail "target port wait"
if FAKE_WAIT_RC=1 port_transition_wait_target_port 8101 180; then fail "target-port timeout masked"; fi

# 5. deployment existence wait keeps the tries x 2s ceiling and fails on timeout.
reset
FAKE_WAIT_RC=0 wait_for_deployment_exists ns dep 60
grep -qF 'wait --for=create deployment/dep -n ns --timeout=120s' "${FAKE_LOG}" || fail "existence wait ceiling"
export WORKDIR="${TMP}/work" CLUSTER_NAME=test KUBECONFIG_FILE=/nonexistent
if FAKE_WAIT_RC=1 wait_for_deployment_exists ns dep 60 2>/dev/null >/dev/null; then fail "existence timeout masked"; fi

# 6. OAuth issuer endpoints: the Endpoints object may not exist yet, so the
# jsonpath wait must be preceded by --for=create, share one ceiling, and a
# missing object must fail the wait (not pass, not hang).
reset
FAKE_WAIT_RC=0 e2e_wait_service_endpoint oauth-issuer mcp-servers-org 120
create_line="$(grep -nF 'wait --for=create endpoints/oauth-issuer -n mcp-servers-org --timeout=120s' "${FAKE_LOG}" | cut -d: -f1)"
jsonpath_line="$(grep -nF 'wait --for=jsonpath={.subsets[0].addresses[0].ip} endpoints/oauth-issuer -n mcp-servers-org' "${FAKE_LOG}" | cut -d: -f1)"
[[ -n "${create_line}" && -n "${jsonpath_line}" ]] || fail "endpoints wait missing create or jsonpath step"
((create_line < jsonpath_line)) || fail "jsonpath endpoints wait ran before --for=create"
grep -Eq 'endpoints/oauth-issuer -n mcp-servers-org --timeout=([1-9][0-9]?|1[01][0-9]|120)s' "${FAKE_LOG}" || fail "jsonpath wait timeout outside the shared 120s ceiling"
# Endpoints never created: fail at the create step and never reach jsonpath.
reset
if FAKE_WAIT_RC=1 e2e_wait_service_endpoint oauth-issuer mcp-servers-org 120 2>"${TMP}/err"; then fail "missing Endpoints accepted"; fi
grep -q 'oauth-issuer' "${TMP}/err" || fail "endpoints failure message missing"
grep -q -- '--for=jsonpath' "${FAKE_LOG}" && fail "jsonpath wait attempted after create timed out"
# Created but never populated: the jsonpath wait fails the call.
reset
cat >"${TMP}/bin/kubectl" <<'SH'
#!/usr/bin/env bash
echo "kubectl $*" >>"${FAKE_LOG}"
[[ "$*" == *"--for=create"* ]] && exit 0
[[ "$*" == *"--for=jsonpath"* ]] && exit 1
exit 0
SH
if e2e_wait_service_endpoint oauth-issuer mcp-servers-org 120 2>/dev/null; then fail "unpopulated Endpoints accepted"; fi

# 7. cross-team analytics wait: a persistent curl failure must still fail the
# wait at the deadline (old behaviour: abort) with the last error printed, and
# never retry past that bound; a transient failure converges.
source "${SCRIPT_DIR}/scenarios/cross-team.sh"
VCLOCK=0
_poll_now() { printf '%s' "${VCLOCK}"; }
_poll_sleep() { VCLOCK=$(awk -v c="${VCLOCK}" -v s="$1" 'BEGIN { printf "%d", c + s + 0.999 }'); }
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
export PROJECT_ROOT PLATFORM_PORT=1 WORKDIR="${TMP}/work-ct"
mkdir -p "${WORKDIR}"
cat >"${TMP}/bin/curl" <<'SH'
#!/usr/bin/env bash
echo "curl" >>"${FAKE_LOG}"
n="$(grep -c '^curl$' "${FAKE_LOG}")"
if ((n <= ${FAKE_CURL_FAILS:-0})); then
  echo "curl: (22) The requested URL returned error: 503 attempt-${n}" >&2
  exit 22
fi
cat "${FAKE_EVENTS_JSON}"
SH
chmod +x "${TMP}/bin/curl"
cat >"${TMP}/events.json" <<'JSON'
{"events":[
 {"server":"s","session_id":"sess","tool_name":"aaa-ping","decision":"allow","subject_team_id":"b","resource_team_id":"a"},
 {"server":"s","session_id":"sess","tool_name":"echo","decision":"deny","subject_team_id":"b","resource_team_id":"a"}]}
JSON
export FAKE_EVENTS_JSON="${TMP}/events.json"
reset; VCLOCK=0
if FAKE_CURL_FAILS=100000 cross_team_wait_attribution admin 120 s sess b a 2>"${TMP}/err"; then fail "persistent curl failure passed"; fi
grep -q 'did not arrive' "${TMP}/err" || fail "timeout message missing"
grep -q 'returned error: 503 attempt-' "${TMP}/err" || fail "last curl error not surfaced"
((VCLOCK >= 120)) || fail "gave up before the 120s deadline (virtual ${VCLOCK}s)"
((VCLOCK < 125)) || fail "kept retrying past the deadline (virtual ${VCLOCK}s)"
((VCLOCK >= 120 && $(grep -c '^curl$' "${FAKE_LOG}") > 5)) || fail "did not keep retrying until the deadline"
reset; VCLOCK=0
FAKE_CURL_FAILS=2 cross_team_wait_attribution admin 120 s sess b a || fail "transient curl failure did not converge"
[[ "$(grep -c '^curl$' "${FAKE_LOG}")" == 3 ]] || fail "wrong attempt count after transient failure"
# Events that never carry the expected decisions time out and say why.
reset; VCLOCK=0
if FAKE_CURL_FAILS=0 cross_team_wait_attribution admin 120 other sess b a 2>"${TMP}/err"; then fail "missing attribution passed"; fi
grep -q 'waiting for the granted and ungranted' "${TMP}/err" || fail "assertion reason not surfaced"

# 8. MCPServer readiness poll: 1s interval, deadline still tries x 2s, and the
# wait never returns before the status reports core readiness.
cat >"${TMP}/bin/kubectl" <<'SH'
#!/usr/bin/env bash
echo "kubectl $*" >>"${FAKE_LOG}"
if [[ "$1" == get && "$*" == *"deploymentReady"* ]]; then
  n="$(grep -c 'deploymentReady' "${FAKE_LOG}")"
  if ((n >= ${FAKE_READY_AFTER:-100000})); then echo "true/true/true/Ready"; else echo "true/false/true/Pending"; fi
fi
exit 0
SH
reset; VCLOCK=0; : >"${TMP}/sleeps"
_poll_sleep() { echo "$1" >>"${TMP}/sleeps"; VCLOCK=$(awk -v c="${VCLOCK}" -v s="$1" 'BEGIN { printf "%d", c + s + 0.999 }'); }
FAKE_READY_AFTER=4 wait_for_named_server_ready demo ns 60 || fail "readiness wait failed after becoming ready"
[[ "$(grep -c deploymentReady "${FAKE_LOG}")" == 4 ]] || fail "readiness wait returned before/after the condition"
sort -u "${TMP}/sleeps" | grep -qx 1 && [[ "$(sort -u "${TMP}/sleeps" | wc -l | tr -d ' ')" == 1 ]] || fail "readiness interval is not 1s"
reset; VCLOCK=0; : >"${TMP}/sleeps"
if wait_for_named_server_ready demo ns 60 2>/dev/null; then fail "never-ready server accepted"; fi
((VCLOCK >= 120 && VCLOCK <= 121)) || fail "readiness deadline changed: virtual ${VCLOCK}s, want 120s (60 tries x 2s)"
[[ "$(sort -u "${TMP}/sleeps")" == 1 ]] || fail "readiness polled at a non-1s interval"

echo "[pass] kubernetes state wait helpers"
