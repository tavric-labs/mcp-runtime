#!/usr/bin/env bash
# Offline contract for the image pull fail-fast guard: fake kubectl and sleep,
# no cluster, no Docker. The wrapped command is a real background process.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "${TMP}"' EXIT
mkdir -p "${TMP}/bin"
export KUBECONFIG=/dev/null
export FAKE_LOG="${TMP}/calls.log"
export FAKE_DIR="${TMP}/fixtures"
REAL_SLEEP="$(command -v sleep)"
export REAL_SLEEP
export PATH="${TMP}/bin:${PATH}"
mkdir -p "${FAKE_DIR}"
: >"${FAKE_LOG}"

# The watchdog's poll interval is instant; the wrapped command paces the test.
# shellcheck disable=SC2016
printf '#!/usr/bin/env bash\nexec "${REAL_SLEEP}" 0.02\n' >"${TMP}/bin/sleep"
# kubectl serves pods-<n>.json for the n-th pod read, repeating the last one.
cat >"${TMP}/bin/kubectl" <<'SH'
#!/usr/bin/env bash
echo "kubectl $*" >>"${FAKE_LOG}"
case "$*" in
  "get pods "*)
    [[ "${FAKE_PODS_RC:-0}" == 0 ]] || exit "${FAKE_PODS_RC}"
    n="$(grep -c '^kubectl get pods ' "${FAKE_LOG}")"
    while [[ ! -e "${FAKE_DIR}/pods-${n}.json" && "${n}" -gt 1 ]]; do n=$((n - 1)); done
    cat "${FAKE_DIR}/pods-${n}.json"
    ;;
  "get events "*) cat "${FAKE_DIR}/events.json" 2>/dev/null || echo '{"items":[]}' ;;
esac
SH
# Runs until the watchdog stops it, or exits with $2 after $1 pod reads.
cat >"${TMP}/bin/fake-setup" <<'SH'
#!/usr/bin/env bash
for _ in $(seq 1 500); do
  if [[ "$(grep -c '^kubectl get pods ' "${FAKE_LOG}")" -ge "$1" ]]; then exit "$2"; fi
  "${REAL_SLEEP}" 0.02
done
exit 99
SH
chmod +x "${TMP}/bin/"*

# shellcheck source=lib/image-pull-watchdog.sh
source "${SCRIPT_DIR}/lib/image-pull-watchdog.sh"

fail() { echo "[fail] $*" >&2; exit 1; }
pod_reads() { grep -c '^kubectl get pods ' "${FAKE_LOG}" || true; }
reset() {
  : >"${FAKE_LOG}"
  rm -f "${FAKE_DIR}"/*.json
}
# pods <n> <reason> <message>: the n-th read shows mcp-postgres-0 waiting.
pods() {
  python3 - "$2" "$3" >"${FAKE_DIR}/pods-$1.json" <<'PY'
import json, sys
state = {'running': {}} if sys.argv[1] == 'Running' else {'waiting': {'reason': sys.argv[1], 'message': sys.argv[2]}}
print(json.dumps({'items': [{
    'metadata': {'namespace': 'mcp-platform', 'name': 'mcp-postgres-0'},
    'status': {'containerStatuses': [{'name': 'postgres', 'image': 'postgres:16-alpine', 'state': state}]},
}]}))
PY
}

RATE_LIMIT='Back-off pulling image "postgres:16-alpine": ErrImagePull: failed to pull and unpack image "docker.io/library/postgres:16-alpine": failed to resolve reference "docker.io/library/postgres:16-alpine": unexpected status from HEAD request to https://registry-1.docker.io/v2/library/postgres/manifests/16-alpine: 429 Too Many Requests'
export E2E_IMAGE_PULL_FAIL_POLLS=4 E2E_IMAGE_PULL_POLL_SECONDS=1

# 1. A persistent 429 stops the command after exactly the poll budget and
#    names the pod, the image and the registry error.
reset
pods 1 ImagePullBackOff "${RATE_LIMIT}"
if e2e_run_with_image_pull_watchdog fake-setup 400 0 2>"${TMP}/err"; then fail "persistent 429 was not fatal"; fi
[[ "$(pod_reads)" == 4 ]] || fail "429 stopped after $(pod_reads) polls, want 4"
grep -qF 'mcp-platform/mcp-postgres-0 (container postgres) cannot pull image postgres:16-alpine: 429 Too Many Requests' "${TMP}/err" || fail "429 message: $(cat "${TMP}/err")"
grep -qF 'registry-1.docker.io/v2/library/postgres/manifests/16-alpine: 429 Too Many Requests' "${TMP}/err" || fail "registry error not shown"
grep -qF 'persisted for 4 consecutive polls' "${TMP}/err" || fail "persistence not shown"

# 2. The stopped command reports exit 1, the status a failed setup returns.
reset
pods 1 ErrImagePull "${RATE_LIMIT}"
status=0
e2e_run_with_image_pull_watchdog fake-setup 400 0 2>/dev/null || status=$?
[[ "${status}" == 1 ]] || fail "stopped command returned ${status}, want 1"

# 3. A pull that recovers before the budget must not fail the run, and the
#    count restarts: three failing polls, one healthy, three failing again.
reset
for n in 1 2 3 5 6 7; do pods "${n}" ImagePullBackOff "${RATE_LIMIT}"; done
pods 4 Running ""
pods 8 Running ""
e2e_run_with_image_pull_watchdog fake-setup 10 0 2>"${TMP}/err" || fail "recovered pull failed the run: $(cat "${TMP}/err")"
[[ ! -s "${TMP}/err" ]] || fail "recovered pull printed a failure"

# 4. Errors that recover on their own are never counted, however long they
#    last, and the command's own exit status is returned unchanged.
for message in \
  'failed to pull and unpack image "x": dial tcp 10.0.0.1:443: i/o timeout' \
  'failed to do request: Head "https://registry.local/v2/x": dial tcp: lookup registry.local: no such host' \
  'unexpected status from HEAD request to https://registry.local/v2/x: 503 Service Unavailable' \
  'Back-off pulling image "postgres:16-alpine"'; do
  reset
  pods 1 ImagePullBackOff "${message}"
  status=0
  e2e_run_with_image_pull_watchdog fake-setup 12 7 2>"${TMP}/err" || status=$?
  [[ "${status}" == 7 ]] || fail "transient error '${message}' returned ${status}, want the command's 7"
  [[ ! -s "${TMP}/err" ]] || fail "transient error '${message}' was reported"
done

# 5. Authorization refusals and missing images are fatal too.
while IFS='|' read -r message class; do
  reset
  pods 1 ImagePullBackOff "${message}"
  if e2e_run_with_image_pull_watchdog fake-setup 400 0 2>"${TMP}/err"; then fail "'${message}' was not fatal"; fi
  grep -qF "cannot pull image postgres:16-alpine: ${class}" "${TMP}/err" || fail "'${message}' class: $(cat "${TMP}/err")"
done <<'CASES'
failed to authorize: failed to fetch anonymous token: unexpected status: 401 Unauthorized|registry refused access (401/403)
pull access denied, repository does not exist or may require authorization: server message: insufficient_scope: authorization failed|registry refused access (401/403)
unexpected status from HEAD request to https://ghcr.io/v2/x/manifests/y: 403 Forbidden|registry refused access (401/403)
failed to resolve reference "docker.io/library/postgres:16-alpine": docker.io/library/postgres:16-alpine: not found|image or manifest not found
rpc error: code = NotFound desc = manifest unknown: manifest unknown|image or manifest not found
CASES

# 6. A kubelet that reports only the back-off still fails fast when the pod's
#    Failed event carries the registry error.
reset
pods 1 ImagePullBackOff 'Back-off pulling image "postgres:16-alpine"'
cat >"${FAKE_DIR}/events.json" <<'JSON'
{"items": [{"involvedObject": {"kind": "Pod", "namespace": "mcp-platform", "name": "mcp-postgres-0"},
  "lastTimestamp": "2026-12-27T11:24:00Z",
  "message": "Failed to pull image \"postgres:16-alpine\": unexpected status from HEAD request: 429 Too Many Requests"}]}
JSON
if e2e_run_with_image_pull_watchdog fake-setup 400 0 2>"${TMP}/err"; then fail "event-only 429 was not fatal"; fi
grep -qF '429 Too Many Requests (registry rate limit)' "${TMP}/err" || fail "event-only message"

# 7. An unreachable API server is not evidence: nothing is counted.
reset
pods 1 ImagePullBackOff "${RATE_LIMIT}"
FAKE_PODS_RC=1 e2e_run_with_image_pull_watchdog fake-setup 12 0 2>"${TMP}/err" || fail "kubectl read failure stopped the command"

# 8. A command that already succeeded is never turned into a failure.
reset
pods 1 ImagePullBackOff "${RATE_LIMIT}"
E2E_IMAGE_PULL_FAIL_POLLS=1 e2e_run_with_image_pull_watchdog true 2>"${TMP}/err" || fail "finished command was failed"

# 9. The guard can be disabled, and bad tuning is rejected before running.
reset
pods 1 ImagePullBackOff "${RATE_LIMIT}"
# A fresh call log: a poll from the previous case may still be finishing.
export FAKE_LOG="${TMP}/disabled.log"
: >"${FAKE_LOG}"
status=0
E2E_IMAGE_PULL_FAIL_FAST=0 e2e_run_with_image_pull_watchdog fake-setup 0 5 2>/dev/null || status=$?
[[ "${status}" == 5 ]] || fail "disabled guard returned ${status}, want the command's 5"
[[ ! -s "${FAKE_LOG}" ]] || fail "disabled guard still polled"
if E2E_IMAGE_PULL_FAIL_POLLS=0 e2e_run_with_image_pull_watchdog fake-setup 0 0 2>"${TMP}/err"; then fail "zero polls accepted"; fi
grep -q 'E2E_IMAGE_PULL_FAIL_POLLS must be a positive integer' "${TMP}/err" || fail "tuning message"

echo "PASS: image pull watchdog stops persistent rate-limit, authorization and missing-image pulls only"
