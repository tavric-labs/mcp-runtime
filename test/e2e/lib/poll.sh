#!/usr/bin/env bash
# Shared bounded poll helpers for the QA E2E runner and scenarios.
#
#   poll_until DEADLINE_S START_INTERVAL_S MAX_INTERVAL_S cmd...
#   poll_until_stable N DEADLINE_S START_INTERVAL_S MAX_INTERVAL_S cmd...
#
# poll_until returns 0 on the first successful attempt and 1 when the deadline
# passes (the last attempt is logged to stderr), so a timeout is never silent.
# The interval doubles from START up to MAX; intervals may be fractional.
# poll_until_stable needs N consecutive successes; any failure resets the streak.
#
# The deadline is measured with bash's SECONDS counter (monotonic, whole
# seconds, works on bash 3.2 as shipped with macOS). Tests override _poll_now
# and _poll_sleep to run on a virtual clock.

_poll_now() { printf '%s' "${SECONDS}"; }
_poll_sleep() { sleep "$1"; }

# _poll_next_interval CURRENT MAX -> min(CURRENT*2, MAX), fractional-safe.
_poll_next_interval() {
  awk -v c="$1" -v m="$2" 'BEGIN { n = c * 2; if (n > m) n = m; printf "%g", n }'
}

_poll_validate_number() {
  case "$1" in
    '' | *[!0-9.]* | *.*.*) return 1 ;;
  esac
  return 0
}

_poll_loop() {
  local need="$1" deadline="$2" interval="$3" max="$4"
  shift 4
  local label rc streak=0 attempt=0 start now end
  if [ "$#" -eq 0 ]; then
    echo "poll: no command given" >&2
    return 2
  fi
  local v
  for v in "${need}" "${deadline}" "${interval}" "${max}"; do
    if ! _poll_validate_number "${v}"; then
      echo "poll: invalid numeric argument '${v}'" >&2
      return 2
    fi
  done
  label="$*"
  start="$(_poll_now)"
  end=$((start + ${deadline%%.*}))
  while :; do
    attempt=$((attempt + 1))
    if "$@"; then
      streak=$((streak + 1))
      if [ "${streak}" -ge "${need}" ]; then
        return 0
      fi
    else
      rc=$?
      streak=0
    fi
    now="$(_poll_now)"
    if [ "${now}" -ge "${end}" ]; then
      echo "poll: deadline of ${deadline}s exceeded after ${attempt} attempt(s) (streak ${streak}/${need}, last rc=${rc:-0}): ${label}" >&2
      return 1
    fi
    _poll_sleep "${interval}"
    interval="$(_poll_next_interval "${interval}" "${max}")"
  done
}

poll_until() {
  if [ "$#" -lt 4 ]; then
    echo "usage: poll_until DEADLINE_S START_INTERVAL_S MAX_INTERVAL_S cmd..." >&2
    return 2
  fi
  local deadline="$1" start="$2" max="$3"
  shift 3
  _poll_loop 1 "${deadline}" "${start}" "${max}" "$@"
}

poll_until_stable() {
  if [ "$#" -lt 5 ]; then
    echo "usage: poll_until_stable N DEADLINE_S START_INTERVAL_S MAX_INTERVAL_S cmd..." >&2
    return 2
  fi
  local need="$1" deadline="$2" start="$3" max="$4"
  shift 4
  if [ "${need}" -lt 1 ] 2>/dev/null; then
    echo "poll: N must be >= 1" >&2
    return 2
  fi
  _poll_loop "${need}" "${deadline}" "${start}" "${max}" "$@"
}
