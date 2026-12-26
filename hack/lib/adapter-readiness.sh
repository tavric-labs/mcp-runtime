#!/usr/bin/env bash

# shellcheck source=../../test/e2e/lib/poll.sh
source "$(dirname "${BASH_SOURCE[0]}")/../../test/e2e/lib/poll.sh"

# Only a freshly enrolled session's missing policy is transient. Other auth
# failures remain fatal; the caller bounds retries with its initialize deadline.
mcpruntime_adapter_initialize_pending() {
  local status="$1" body="$2"
  case "${status}" in
    000 | 404 | 502 | 503) return 0 ;;
    401) jq -e '.error == "session_not_found"' "${body}" >/dev/null 2>&1 ;;
    *) return 1 ;;
  esac
}

# Reject an existing listener without mistaking closed HTTP connections for one.
mcpruntime_adapter_require_free_port() {
  python3 - "${1##*:}" <<'PORT'
import socket, sys
with socket.socket() as listener:
    listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    try:
        listener.bind(("127.0.0.1", int(sys.argv[1])))
        listener.listen(1)
    except OSError:
        raise SystemExit("Adapter port is occupied; choose a free port. Existing processes are never killed.")
PORT
}

_MCPRUNTIME_NOTIFY_STATUS=""
_mcpruntime_adapter_notify_once() {
  local url="$1" session="$2" body="$3"
  _MCPRUNTIME_NOTIFY_STATUS="$(
    curl -sS -o "${body}" -w '%{http_code}' \
      -H "content-type: application/json" \
      -H "Mcp-Session-Id: ${session}" \
      --data '{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}' \
      "${url}" 2>/dev/null || true
  )"
  [[ "${_MCPRUNTIME_NOTIFY_STATUS}" =~ ^[0-9]{3}$ ]] || _MCPRUNTIME_NOTIFY_STATUS="000"
  case "${_MCPRUNTIME_NOTIFY_STATUS}" in 200 | 202 | 204) return 0 ;; *) return 1 ;; esac
}

# Send notifications/initialized for a freshly initialized adapter session,
# retrying until the adapter accepts it (200/202/204) or DEADLINE_S passes.
# Replaces a fixed 10s sleep: the observable condition is acceptance itself,
# and the deadline (default 30s) is never shorter than the sleep it replaced.
# Prints the last HTTP status; returns 0 when accepted, 1 otherwise.
mcpruntime_adapter_wait_initialized_accepted() {
  local url="$1" session="$2" body="$3" deadline="${4:-30}" rc=0
  POLL_BACKOFF=1 POLL_MAX_INTERVAL_S=3 POLL_LABEL=adapter-notifications-initialized \
    poll_until "${deadline}" 1 -- _mcpruntime_adapter_notify_once "${url}" "${session}" "${body}" || rc=$?
  printf '%s' "${_MCPRUNTIME_NOTIFY_STATUS}"
  [[ "${rc}" -eq 0 ]]
}
