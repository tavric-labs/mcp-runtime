#!/usr/bin/env bash
# Fail-fast guard for image pulls that cannot recover in the disposable Kind QA
# harness. `mcp-runtime setup` waits out its whole rollout deadline when a pod
# sits in ImagePullBackOff, so a registry rate limit (429), an authorization
# refusal (401/403) or a missing image costs about twenty minutes before the
# run fails anyway. The watchdog only reads cluster state (kubectl get) and
# stops the wrapped command once the same pod, container and image has shown
# the same unrecoverable registry error for a bounded number of consecutive
# polls. A pull that recovers in between resets the count; network errors,
# timeouts and 5xx responses are never counted.
#
# Inputs:
#   E2E_IMAGE_PULL_FAIL_FAST     1 (default) enables the guard, 0 disables it
#   E2E_IMAGE_PULL_POLL_SECONDS  seconds between polls (default 10)
#   E2E_IMAGE_PULL_FAIL_POLLS    consecutive failing polls before stopping (default 9)
#
# Offline contract: image_pull_watchdog_test.sh. Classification lives in
# image_pull_failures.py.

E2E_IMAGE_PULL_LIB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

e2e_image_pull_positive_int() {
  local name="$1" value="$2"
  if ! [[ "${value}" =~ ^[0-9]+$ ]] || [[ "${value}" -lt 1 ]]; then
    echo "${name} must be a positive integer" >&2
    return 2
  fi
}

# e2e_image_pull_poll <scratch-dir> <polls>
# Prints the failures that reached <polls> consecutive polls. A failed kubectl
# read (API server still starting) leaves the counts untouched.
e2e_image_pull_poll() {
  local scratch="$1" polls="$2"
  if ! kubectl get pods -A -o json --request-timeout=20s >"${scratch}/pods.json" 2>/dev/null; then
    return 0
  fi
  if ! kubectl get events -A --field-selector reason=Failed -o json --request-timeout=20s \
    >"${scratch}/events.json" 2>/dev/null; then
    : >"${scratch}/events.json"
  fi
  python3 "${E2E_IMAGE_PULL_LIB_DIR}/../image_pull_failures.py" \
    --pods "${scratch}/pods.json" --events "${scratch}/events.json" \
    --state "${scratch}/state.json" --polls "${polls}" 2>/dev/null || true
}

# e2e_image_pull_watch <target-pid> <scratch-dir> <interval> <polls>
# Polls while the target runs. On a persistent unrecoverable pull it writes
# <scratch-dir>/fatal.tsv and terminates the target.
e2e_image_pull_watch() {
  local target="$1" scratch="$2" interval="$3" polls="$4"
  while kill -0 "${target}" 2>/dev/null; do
    # Poll into a file, not a command substitution: stopping the watcher must
    # not leave a nested shell behind that keeps reading the cluster.
    e2e_image_pull_poll "${scratch}" "${polls}" >"${scratch}/poll.tsv"
    if [[ -s "${scratch}/poll.tsv" ]]; then
      kill -0 "${target}" 2>/dev/null || return 0
      mv "${scratch}/poll.tsv" "${scratch}/fatal.tsv"
      kill "${target}" 2>/dev/null || true
      return 0
    fi
    sleep "${interval}"
  done
}

e2e_image_pull_report() {
  local fatal_file="$1" interval="$2" polls="$3" pod container image class message
  while IFS=$'\t' read -r pod container image class message; do
    [[ -n "${pod}" ]] || continue
    echo "[image-pull][fail] ${pod} (container ${container}) cannot pull image ${image}: ${class}" >&2
    echo "[image-pull][fail]   registry error: ${message}" >&2
  done <"${fatal_file}"
  echo "[image-pull][fail] the error persisted for ${polls} consecutive polls (${interval}s apart); stopped the wait instead of running out the rollout deadline" >&2
  echo "[image-pull][fail] mirror the image through mirror_upstream_images_parallel in test/e2e/qa-e2e.sh or fix its registry credentials; E2E_IMAGE_PULL_FAIL_FAST=0 disables this guard" >&2
}

# e2e_run_with_image_pull_watchdog <external command> [args...]
# Runs the command and returns its exit status, or 1 when the watchdog stopped
# it. The command is exec'd, so it must be an external program, not a function.
e2e_run_with_image_pull_watchdog() {
  local interval="${E2E_IMAGE_PULL_POLL_SECONDS:-10}"
  local polls="${E2E_IMAGE_PULL_FAIL_POLLS:-9}"
  local scratch target watcher status=0

  if [[ "${E2E_IMAGE_PULL_FAIL_FAST:-1}" != "1" ]]; then
    "$@"
    return "$?"
  fi
  e2e_image_pull_positive_int E2E_IMAGE_PULL_POLL_SECONDS "${interval}" || return "$?"
  e2e_image_pull_positive_int E2E_IMAGE_PULL_FAIL_POLLS "${polls}" || return "$?"

  scratch="$(mktemp -d)" || return 1
  # Background workers must not inherit the caller's EXIT trap.
  ( trap - EXIT; exec "$@" ) &
  target="$!"
  ( trap - EXIT; e2e_image_pull_watch "${target}" "${scratch}" "${interval}" "${polls}" ) >/dev/null 2>&1 &
  watcher="$!"
  # Background commands ignore an interactive interrupt; let the harness
  # cleanup stop them with its other workers.
  if declare -p PIDS >/dev/null 2>&1; then
    PIDS+=("${target}" "${watcher}")
  fi

  wait "${target}" || status="$?"
  kill "${watcher}" >/dev/null 2>&1 || true
  wait "${watcher}" 2>/dev/null || true

  # A command that finished on its own keeps its status; only a stopped one
  # is reported as an image pull failure.
  if [[ -s "${scratch}/fatal.tsv" && "${status}" -ne 0 ]]; then
    e2e_image_pull_report "${scratch}/fatal.tsv" "${interval}" "${polls}"
    status=1
  fi
  rm -rf "${scratch}"
  return "${status}"
}
