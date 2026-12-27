#!/usr/bin/env bash
# Offline test for the Traefik port-forward and header-proxy reuse logic in
# qa-e2e.sh. The functions are extracted from the script and run against fake
# lsof/curl shims on a temp PATH; no cluster or kubectl is used.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
TMP="$(mktemp -d)"
# Clean up only from the top-level shell, never from a forked subshell.
trap '(( BASH_SUBSHELL == 0 )) && rm -rf "${TMP}"' EXIT
mkdir -p "${TMP}/bin"

fail() { echo "[fail] $*" >&2; exit 1; }

# Extract named top-level functions from qa-e2e.sh.
extract() {
  local name
  for name in "$@"; do
    awk -v n="${name}() {" '$0 == n {p=1} p {print} p && $0 == "}" {exit}' "${SCRIPT_DIR}/qa-e2e.sh"
  done
}
extract port_is_listening port_has_no_listener wait_port_released wait_port \
  traefik_forward_healthy note_traefik_forward_recovery \
  restart_traefik_port_forward_force mcp_header_proxy_serving \
  start_mcp_ingress_header_proxies stop_listener_on_port \
  wait_for_traefik_http_response wait_for_traefik_tls_response > "${TMP}/funcs.sh"
[[ "$(grep -c '^[a-z_]*() {$' "${TMP}/funcs.sh")" == 12 ]] || fail "could not extract all functions"

# shellcheck source=lib/poll.sh
source "${SCRIPT_DIR}/lib/poll.sh"
# shellcheck disable=SC1091
source "${TMP}/funcs.sh"

# Fake lsof, a shell function so probes cost no process exec (a spawn takes
# ~1s on a loaded runner and would eat the helper's 3s deadline). A listener is
# reported while the marker file exists. If ${TMP}/release_after holds N, the
# marker is removed on the Nth call, so release timing depends on probe count,
# not wall-clock races. Counters live in files because probes run in subshells.
lsof() {
  local n=0 limit
  if [[ -f "${TMP}/release_after" ]]; then
    [[ -f "${TMP}/calls" ]] && read -r n < "${TMP}/calls"
    n=$((n + 1))
    echo "${n}" > "${TMP}/calls"
    read -r limit < "${TMP}/release_after"
    if (( n >= limit )); then rm -f "${TMP}/listener"; fi
  fi
  [[ -f "${TMP}/listener" ]] && echo 4242
  return 0
}
PATH="${TMP}/bin:${PATH}"

# --- wait_port_released polls lsof until empty and never sleeps a fixed 1-2s.
# The listener disappears on the 3rd probe. Wall-clock bounds flake on loaded
# runners (a single process spawn can take ~1s), so assert on what the helper
# actually did: it returned success without the 3s-deadline warning (it did not
# run out the deadline), and every interval it slept was <= 0.25s, summing to
# well under the 1s of the old fixed sleep.
SLEPT_MAX=0
SLEPT_TOTAL=0
_poll_sleep() {
  SLEPT_MAX="$(awk -v a="${SLEPT_MAX}" -v b="$1" 'BEGIN { print (b > a) ? b : a }')"
  SLEPT_TOTAL="$(awk -v a="${SLEPT_TOTAL}" -v b="$1" 'BEGIN { print a + b }')"
  sleep "$1"
}
touch "${TMP}/listener"
echo 3 > "${TMP}/release_after"
rm -f "${TMP}/calls"
wait_port_released 1 2>"${TMP}/err"
rm -f "${TMP}/release_after"
! grep -q "result=timeout" "${TMP}/err" || fail "released listener should not hit the poll deadline: $(cat "${TMP}/err")"
grep -q "result=ok" "${TMP}/err" || fail "released listener should log a successful poll: $(cat "${TMP}/err")"
[[ "$(cat "${TMP}/calls")" == 3 ]] || fail "expected exactly 3 probes, got $(cat "${TMP}/calls")"
awk -v m="${SLEPT_MAX}" -v t="${SLEPT_TOTAL}" 'BEGIN { exit !(m > 0 && m <= 0.25 && t < 1) }' \
  || fail "poll intervals must be short (max ${SLEPT_MAX}s, total ${SLEPT_TOTAL}s)"

# --- a stuck listener times out after ~3s with exactly one warning, without failing.
touch "${TMP}/listener"
wait_port_released 1 2>"${TMP}/err"
grep -q "port_has_no_listener 1" "${TMP}/err" || fail "missing stuck-listener warning: $(cat "${TMP}/err")"
[[ "$(grep -c 'deadline of' "${TMP}/err")" == 1 ]] || fail "timeout must log exactly one deadline warning: $(cat "${TMP}/err")"
[[ "$(grep -c 'result=timeout' "${TMP}/err")" == 1 ]] || fail "timeout must log exactly one timeout result: $(cat "${TMP}/err")"
rm -f "${TMP}/listener"

# --- wait_port fails the run on timeout.
port_is_listening() { return 1; }
wait_port 1 1 2>/dev/null && fail "wait_port must fail on timeout"
port_is_listening() { return 0; }
wait_port 1 1 || fail "wait_port must succeed when listening"

# --- restart_traefik_port_forward_force reuse semantics.
TRAEFIK_PORT=18080
TRAEFIK_TLS_PORT=18443
restarts=0
stop_listener_on_port() { :; }
ensure_traefik_port_forward() {
  restarts=$((restarts + 1))
  sleep 60 &
  LIVE_PID=$!
  disown "${LIVE_PID}" 2>/dev/null || true # no "Terminated" job noise when the trap kills it
  SLEEPERS+=("${LIVE_PID}")
  TRAEFIK_PORT_FORWARD_PID="${LIVE_PID}"
}
ensure_traefik_tls_port_forward() { :; }
traefik_http_responding() { return 0; }
traefik_tls_responding() { return 0; }
port_is_listening() { return 0; }

SLEEPERS=()
sleep 60 & LIVE_PID=$!
disown "${LIVE_PID}" 2>/dev/null || true
SLEEPERS+=("${LIVE_PID}")
trap '(( BASH_SUBSHELL == 0 )) || exit 0; kill "${SLEEPERS[@]}" 2>/dev/null || true; rm -rf "${TMP}"' EXIT
TRAEFIK_PORT_FORWARD_PID="${LIVE_PID}"
TRAEFIK_TLS_PORT_FORWARD_PID=""
TRAEFIK_FORWARD_RECOVERIES=0

restart_traefik_port_forward_force 2>"${TMP}/err"
(( restarts == 0 )) || fail "healthy forward must not be restarted"
[[ ! -s "${TMP}/err" ]] || fail "reuse must not log a recovery"

# Dead PID restarts.
dead_pid=999999
TRAEFIK_PORT_FORWARD_PID="${dead_pid}"
restart_traefik_port_forward_force 2>"${TMP}/err"
(( restarts == 1 )) || fail "dead PID must restart the forward (restarts=${restarts})"
grep -q '^\[recover\] traefik-forward n=1$' "${TMP}/err" || fail "recovery not logged: $(cat "${TMP}/err")"

# Port not listening restarts.
port_is_listening() { return 1; }
restart_traefik_port_forward_force 2>/dev/null
(( restarts == 2 )) || fail "unbound port must restart the forward"
port_is_listening() { return 0; }

# Not answering HTTP restarts.
traefik_http_responding() { return 1; }
restart_traefik_port_forward_force 2>/dev/null
(( restarts == 3 )) || fail "unresponsive forward must restart"
traefik_http_responding() { return 0; }

# Unhealthy TLS forward restarts.
TRAEFIK_TLS_PORT_FORWARD_PID="${dead_pid}"
restart_traefik_port_forward_force 2>/dev/null
(( restarts == 4 )) || fail "dead TLS forward must restart"
TRAEFIK_TLS_PORT_FORWARD_PID=""

# --force always restarts even when healthy.
restart_traefik_port_forward_force --force 2>"${TMP}/err"
(( restarts == 5 )) || fail "--force must always restart"
grep -q '^\[recover\] traefik-forward n=5$' "${TMP}/err" || fail "force recovery not counted: $(cat "${TMP}/err")"

# --- header proxies: reuse only for same generation and serving proxies.
MCP_CURL_ANON_PORT=19001
MCP_CURL_IDENTITY_PORT=19002
MCP_CURL_SESSION_PORT=19003
MCP_CURL_BAD_SESSION_PORT=19004
MCP_PROTOCOL_VERSION=x
SERVER_HOST=h
WORKDIR="${TMP}"
started=0
e2e_adapter_certificates_enabled() { return 1; }
start_header_proxy_bg() { started=$((started + 1)); }
proxy_status=200
mcp_header_proxy_serving() { [[ "${proxy_status}" != 502 ]]; }

MCP_HEADER_PROXY_KEY=""
start_mcp_ingress_header_proxies >/dev/null 2>&1
(( started == 4 )) || fail "first call must start 4 proxies (started=${started})"
started=0
start_mcp_ingress_header_proxies >/dev/null 2>&1
(( started == 0 )) || fail "healthy proxies must be reused"
proxy_status=502
start_mcp_ingress_header_proxies >/dev/null 2>&1
(( started == 4 )) || fail "proxies answering 502 must be recycled"
proxy_status=200
started=0
start_mcp_ingress_header_proxies --force >/dev/null 2>&1
(( started == 4 )) || fail "--force must recycle proxies via the new forward generation"

# The 502/503/504 fallback still triggers in the MCP retry loop and forces recovery.
python3 - "${SCRIPT_DIR}/qa-e2e.sh" <<'PY'
from pathlib import Path
import sys
text = Path(sys.argv[1]).read_text(encoding="utf-8")
assert '"504" || "${last_init_status}" == "502" || "${last_init_status}" == "503"' in text, "5xx fallback missing"
start = text.index("recover_ingress_mcp_path() {")
body = text[start:text.index("\n}\n", start)]
assert "restart_traefik_port_forward_force --force" in body, "recovery must force the restart"
PY

echo "[pass] Traefik port-forward and header-proxy reuse"
