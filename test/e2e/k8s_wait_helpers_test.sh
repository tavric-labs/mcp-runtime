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

# 3. port-transition waits keep their ceilings and propagate timeouts.
reset
FAKE_WAIT_RC=0 port_transition_wait_deployment_ready False 120
grep -qF 'observedGeneration}=7 mcpserver/demo -n mcp-servers-org --timeout=120s' "${FAKE_LOG}" || fail "generation wait"
grep -qF 'status}=False mcpserver/demo' "${FAKE_LOG}" || fail "status wait"
if FAKE_WAIT_RC=1 port_transition_wait_deployment_ready True 180; then fail "readiness timeout masked"; fi
reset
FAKE_WAIT_RC=0 port_transition_wait_target_port 8101 180
grep -qF 'targetPort}=8101 service/demo -n mcp-servers-org --timeout=180s' "${FAKE_LOG}" || fail "target port wait"
if FAKE_WAIT_RC=1 port_transition_wait_target_port 8101 180; then fail "target-port timeout masked"; fi

# 4. deployment existence wait keeps the tries x 2s ceiling and fails on timeout.
reset
FAKE_WAIT_RC=0 wait_for_deployment_exists ns dep 60
grep -qF 'wait --for=create deployment/dep -n ns --timeout=120s' "${FAKE_LOG}" || fail "existence wait ceiling"
export WORKDIR="${TMP}/work" CLUSTER_NAME=test KUBECONFIG_FILE=/nonexistent
if FAKE_WAIT_RC=1 wait_for_deployment_exists ns dep 60 2>/dev/null >/dev/null; then fail "existence timeout masked"; fi

# 5. OAuth issuer endpoints: the Endpoints object may not exist yet, so the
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

# 6. cross-team analytics wait: a persistent curl failure must still fail the
# wait at the deadline (old behaviour: abort) with the last error printed, and
# never retry past that bound; a transient failure converges.
source "${SCRIPT_DIR}/scenarios/cross-team.sh"
# Virtual clock for poll.sh (milliseconds): the clock runs in a subshell and
# only reads VCLOCK_MS; the sleep hook runs in this shell and advances it.
VCLOCK_MS=0
fake_clock() { printf '%s' "${VCLOCK_MS}"; }
fake_sleep() { echo "$1" >>"${TMP}/sleeps"; VCLOCK_MS=$(awk -v c="${VCLOCK_MS}" -v s="$1" 'BEGIN { printf "%d", c + s * 1000 }'); }
export POLL_CLOCK_CMD=fake_clock POLL_SLEEP_CMD=fake_sleep
: >"${TMP}/sleeps"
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
reset; VCLOCK_MS=0
if FAKE_CURL_FAILS=100000 cross_team_wait_attribution admin 120 s sess b a 2>"${TMP}/err"; then fail "persistent curl failure passed"; fi
grep -q 'did not arrive' "${TMP}/err" || fail "timeout message missing"
grep -q 'returned error: 503 attempt-' "${TMP}/err" || fail "last curl error not surfaced"
((VCLOCK_MS >= 120000)) || fail "gave up before the 120s deadline (virtual ${VCLOCK_MS}ms)"
((VCLOCK_MS <= 121000)) || fail "kept retrying past the deadline (virtual ${VCLOCK_MS}ms)"
(($(grep -c '^curl$' "${FAKE_LOG}") > 5)) || fail "did not keep retrying until the deadline"
reset; VCLOCK_MS=0
FAKE_CURL_FAILS=2 cross_team_wait_attribution admin 120 s sess b a || fail "transient curl failure did not converge"
[[ "$(grep -c '^curl$' "${FAKE_LOG}")" == 3 ]] || fail "wrong attempt count after transient failure"
# Events that never carry the expected decisions time out and say why.
reset; VCLOCK_MS=0
if FAKE_CURL_FAILS=0 cross_team_wait_attribution admin 120 other sess b a 2>"${TMP}/err"; then fail "missing attribution passed"; fi
grep -q 'waiting for the granted and ungranted' "${TMP}/err" || fail "assertion reason not surfaced"

# 7. MCPServer readiness poll: 1s interval, deadline still tries x 2s, and the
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
reset; VCLOCK_MS=0; : >"${TMP}/sleeps"
FAKE_READY_AFTER=4 wait_for_named_server_ready demo ns 60 || fail "readiness wait failed after becoming ready"
[[ "$(grep -c deploymentReady "${FAKE_LOG}")" == 4 ]] || fail "readiness wait returned before/after the condition"
sort -u "${TMP}/sleeps" | grep -qx 1.000 && [[ "$(sort -u "${TMP}/sleeps" | wc -l | tr -d ' ')" == 1 ]] || fail "readiness interval is not 1s"
reset; VCLOCK_MS=0; : >"${TMP}/sleeps"
if wait_for_named_server_ready demo ns 60 2>/dev/null; then fail "never-ready server accepted"; fi
((VCLOCK_MS >= 120000 && VCLOCK_MS <= 121000)) || fail "readiness deadline changed: virtual ${VCLOCK_MS}ms, want 120s (60 tries x 2s)"
[[ "$(sort -u "${TMP}/sleeps")" == 1.000 ]] || fail "readiness polled at a non-1s interval"

# 8. multitenancy `sleep 10` after the adapter initialize: replaced by retrying
# notifications/initialized until it is accepted (200/202/204). It must not
# return before acceptance, must not stop retrying before 10s of virtual time,
# and must report the last status when the deadline passes.
# shellcheck source=../../hack/lib/adapter-readiness.sh
source "${SCRIPT_DIR}/../../hack/lib/adapter-readiness.sh"
cat >"${TMP}/bin/curl" <<'SH'
#!/usr/bin/env bash
echo "curl" >>"${FAKE_LOG}"
n="$(grep -c '^curl$' "${FAKE_LOG}")"
IFS=, read -r -a seq <<<"${FAKE_NOTIFY_STATUSES}"
idx=$((n - 1)); ((idx < ${#seq[@]})) || idx=$((${#seq[@]} - 1))
printf '%s' "${seq[idx]}"
SH
chmod +x "${TMP}/bin/curl"
reset; VCLOCK_MS=0; : >"${TMP}/sleeps"
status="$(FAKE_NOTIFY_STATUSES=503,404,202 mcpruntime_adapter_wait_initialized_accepted http://x sess "${TMP}/notify.body" 30 2>/dev/null)" || fail "accepted notification reported as failure"
[[ "${status}" == 202 ]] || fail "wrong status returned: ${status}"
[[ "$(grep -c '^curl$' "${FAKE_LOG}")" == 3 ]] || fail "notification wait returned before acceptance (calls: $(grep -c '^curl$' "${FAKE_LOG}"))"
reset; VCLOCK_MS=0; : >"${TMP}/sleeps"
status="$(FAKE_NOTIFY_STATUSES=200 mcpruntime_adapter_wait_initialized_accepted http://x sess "${TMP}/notify.body" 30 2>/dev/null)" || fail "first-try acceptance failed"
[[ "${status}" == 200 && ! -s "${TMP}/sleeps" ]] || fail "an immediately accepted notification must not sleep"
reset; VCLOCK_MS=0; : >"${TMP}/sleeps"
# Never accepted: fails with the last status, but only after at least the old 10s.
# The poll runs in the current shell (no command substitution) so VCLOCK_MS persists.
if FAKE_NOTIFY_STATUSES=503 mcpruntime_adapter_wait_initialized_accepted http://x sess "${TMP}/notify.body" 30 >"${TMP}/status.out" 2>/dev/null; then fail "never-accepted notification passed"; fi
[[ "$(cat "${TMP}/status.out")" == 503 ]] || fail "last status not reported"
((VCLOCK_MS >= 10000)) || fail "gave up after ${VCLOCK_MS}ms, less than the replaced sleep 10"
((VCLOCK_MS >= 30000 && VCLOCK_MS <= 31000)) || fail "notification deadline is not the requested 30s: ${VCLOCK_MS}ms"
# A non-2xx that the old single call treated as fatal still ends in a failing status.
reset; VCLOCK_MS=0
if FAKE_NOTIFY_STATUSES=401 mcpruntime_adapter_wait_initialized_accepted http://x sess "${TMP}/notify.body" 12 >/dev/null 2>&1; then fail "401 forever passed"; fi

echo "[pass] kubernetes state wait helpers"
