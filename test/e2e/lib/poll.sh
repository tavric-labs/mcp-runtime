#!/usr/bin/env bash
# Shared bounded poll helpers for the QA E2E runner and scenarios.
#
#   poll_until DEADLINE_S INTERVAL_S [PROBE_TIMEOUT_S] -- cmd args...
#   poll_until_stable N DEADLINE_S INTERVAL_S [PROBE_TIMEOUT_S] -- cmd args...
#
# This is the single supported signature; the `--` separator is mandatory.
# DEADLINE_S, INTERVAL_S and PROBE_TIMEOUT_S accept integers or decimals,
# including a leading dot (.5) or trailing dot (5.). Exponents and signs are
# rejected.
#
# Return codes:
#   0 satisfied   1 deadline reached   2 usage error (never aborts the caller)
#   3 fast-fail predicate matched (POLL_FAST_FAIL)
#
# Behavior:
# - At least POLL_MIN_ATTEMPTS (default 1) probes always run, even past the
#   deadline, so a slow probe cannot consume the whole budget in one attempt.
# - The last sleep is clamped to the time remaining, so the loop ends at the
#   deadline instead of overshooting by up to one interval.
# - POLL_BACKOFF=1 doubles the interval after each retry up to
#   POLL_MAX_INTERVAL_S (default 8); the first retry uses the base interval.
#   POLL_JITTER=1 adds up to 25% random delay (off by default).
# - PROBE_TIMEOUT_S kills a hung probe (background kill; works without GNU
#   timeout, so it also runs on macOS). A killed probe counts as a failure.
# - POLL_FAST_FAIL=<command> is called with the probe's exit status after each
#   failed probe; when it returns 0 the poll stops with rc 3.
# - POLL_LABEL names the wait in logs (default: the command name).
# - On every exit past argument validation it prints
#     poll label=<name> result=<ok|timeout|fastfail> attempts=N elapsed_ms=M timeout_s=T
#   to stderr and, when STAGE_LOG_DIR is set, appends a JSON line
#   {label,attempts,elapsed_ms,timeout_s,result} to $STAGE_LOG_DIR/waits.jsonl.
#   Logging failures never fail the poll.
#
# Time comes from a monotonic sub-second clock: python3 time.monotonic, then
# `date +%s%N`, then bash SECONDS. Tests inject POLL_CLOCK_CMD (prints elapsed
# milliseconds) and POLL_SLEEP_CMD (receives seconds); both run in the caller's
# shell. Bash 3.2 and 5 compatible.

_POLL_CLOCK_KIND=""

_poll_detect_clock() {
  if command -v python3 >/dev/null 2>&1 && python3 -c 'import time; time.monotonic()' >/dev/null 2>&1; then
    _POLL_CLOCK_KIND=python
  else
    local probe
    probe="$(date +%s%N 2>/dev/null)" || probe=""
    case "${probe}" in
      '' | *[!0-9]*) _POLL_CLOCK_KIND=seconds ;;
      *) _POLL_CLOCK_KIND="date" ;;
    esac
  fi
}

# _poll_now_ms prints a monotonic millisecond reading.
_poll_now_ms() {
  if [ -n "${POLL_CLOCK_CMD:-}" ]; then
    "${POLL_CLOCK_CMD}"
    return
  fi
  [ -n "${_POLL_CLOCK_KIND}" ] || _poll_detect_clock
  case "${_POLL_CLOCK_KIND}" in
    python) python3 -c 'import time; print(int(time.monotonic() * 1000))' ;;
    date) printf '%s' "$(($(date +%s%N) / 1000000))" ;;
    *) printf '%s' "$((SECONDS * 1000))" ;;
  esac
}

_poll_sleep() {
  if [ -n "${POLL_SLEEP_CMD:-}" ]; then
    "${POLL_SLEEP_CMD}" "$1"
  else
    sleep "$1"
  fi
}

# _poll_int_part V prints the integer part of a validated decimal; a leading
# dot (".5") has an empty integer part, which defaults to 0. Validation and
# arithmetic both go through this so they cannot disagree.
_poll_int_part() {
  local v="$1" x
  x="${v%%.*}"
  printf '%s' "${x:-0}"
}

_poll_validate_number() {
  case "$1" in
    '' | . | *[!0-9.]* | *.*.*) return 1 ;;
  esac
  # Guard shell arithmetic against overflow.
  [ "${#1}" -le 9 ] || return 1
  return 0
}

# _poll_to_ms V prints V (validated decimal seconds) in whole milliseconds,
# rounded up so a budget is never short.
_poll_to_ms() {
  local v="$1" ip fp rest
  ip="$(_poll_int_part "${v}")"
  case "${v}" in
    *.*) fp="${v#*.}" ;;
    *) fp="" ;;
  esac
  rest="${fp:3}"
  fp="${fp}000"
  fp="${fp:0:3}"
  local ms=$((10#${ip} * 1000 + 10#${fp}))
  case "${rest}" in
    '' | *[!0]*) [ -z "${rest}" ] || ms=$((ms + 1)) ;;
  esac
  printf '%s' "${ms}"
}

# _poll_fmt_s MS prints seconds as an integer when whole, else with 3 decimals.
_poll_fmt_s() {
  local ms="$1"
  if [ $((ms % 1000)) -eq 0 ]; then
    printf '%s' "$((ms / 1000))"
  else
    printf '%d.%03d' "$((ms / 1000))" "$((ms % 1000))"
  fi
}

_poll_json_escape() {
  printf '%s' "$1" | LC_ALL=C tr -d '\000-\037' | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g'
}

# _poll_emit LABEL RESULT ATTEMPTS ELAPSED_MS TIMEOUT_MS
_poll_emit() {
  local label="$1" result="$2" attempts="$3" elapsed="$4" tmo
  tmo="$(_poll_fmt_s "$5")"
  echo "poll label=${label} result=${result} attempts=${attempts} elapsed_ms=${elapsed} timeout_s=${tmo}" >&2
  if [ -n "${STAGE_LOG_DIR:-}" ]; then
    {
      printf '{"label":"%s","attempts":%s,"elapsed_ms":%s,"timeout_s":%s,"result":"%s"}\n' \
        "$(_poll_json_escape "${label}")" "${attempts}" "${elapsed}" "${tmo}" "${result}" \
        >>"${STAGE_LOG_DIR}/waits.jsonl"
    } 2>/dev/null || true
  fi
  return 0
}

# _poll_probe TIMEOUT_MS cmd... runs one probe, killing it after TIMEOUT_MS
# (0 = no limit). Prints nothing; returns the probe status (124 on timeout).
_poll_probe() {
  local tmo_ms="$1" pid wd rc=0
  shift
  if [ "${tmo_ms}" -le 0 ]; then
    "$@" || rc=$?
    return "${rc}"
  fi
  "$@" &
  pid=$!
  # The watchdog owns its sleep and traps TERM so the normal path (probe
  # finished first) needs no pkill: a TERM to the subshell kills the sleep and
  # exits at once. Without the trap a subshell defers TERM until its foreground
  # sleep ends, and pkill -P can take seconds on a loaded macOS host.
  (
    sleep "$(_poll_fmt_s "${tmo_ms}")" &
    sp=$!
    trap 'kill "${sp}" 2>/dev/null; exit 0' TERM
    wait "${sp}" 2>/dev/null || exit 0
    pkill -TERM -P "${pid}" 2>/dev/null || true
    kill -TERM "${pid}" 2>/dev/null || true
  ) >/dev/null 2>&1 &
  wd=$!
  wait "${pid}" 2>/dev/null || rc=$?
  kill -TERM "${wd}" 2>/dev/null || true
  wait "${wd}" 2>/dev/null || true
  [ "${rc}" -lt 128 ] || rc=124
  return "${rc}"
}

_poll_loop() {
  local need="$1" deadline="$2" interval="$3" ptmo="$4"
  shift 4
  local label deadline_ms interval_ms ptmo_ms max_ms min_attempts
  local streak=0 attempt=0 rc=0 start now elapsed remaining wait_ms jitter
  if [ "$#" -eq 0 ]; then
    echo "poll: no command given" >&2
    return 2
  fi
  local v
  for v in "${deadline}" "${interval}" "${ptmo:-0}"; do
    if ! _poll_validate_number "${v}"; then
      echo "poll: invalid numeric argument '${v}'" >&2
      return 2
    fi
  done
  min_attempts="${POLL_MIN_ATTEMPTS:-1}"
  case "${min_attempts}" in
    '' | *[!0-9]* | 0 | 0[0-9]*)
      echo "poll: POLL_MIN_ATTEMPTS must be a positive integer, got '${min_attempts}'" >&2
      return 2
      ;;
  esac
  [ "${#min_attempts}" -le 6 ] || { echo "poll: POLL_MIN_ATTEMPTS too large" >&2; return 2; }
  deadline_ms="$(_poll_to_ms "${deadline}")"
  interval_ms="$(_poll_to_ms "${interval}")"
  ptmo_ms="$(_poll_to_ms "${ptmo:-0}")"
  max_ms=8000
  if [ -n "${POLL_MAX_INTERVAL_S:-}" ]; then
    if ! _poll_validate_number "${POLL_MAX_INTERVAL_S}"; then
      echo "poll: invalid POLL_MAX_INTERVAL_S '${POLL_MAX_INTERVAL_S}'" >&2
      return 2
    fi
    max_ms="$(_poll_to_ms "${POLL_MAX_INTERVAL_S}")"
  fi
  label="${POLL_LABEL:-$1}"
  start="$(_poll_now_ms)"
  while :; do
    attempt=$((attempt + 1))
    rc=0
    _poll_probe "${ptmo_ms}" "$@" || rc=$?
    now="$(_poll_now_ms)"
    elapsed=$((now - start))
    if [ "${rc}" -eq 0 ]; then
      streak=$((streak + 1))
      if [ "${streak}" -ge "${need}" ]; then
        _poll_emit "${label}" ok "${attempt}" "${elapsed}" "${deadline_ms}"
        return 0
      fi
    else
      streak=0
      if [ -n "${POLL_FAST_FAIL:-}" ] && "${POLL_FAST_FAIL}" "${rc}"; then
        _poll_emit "${label}" fastfail "${attempt}" "${elapsed}" "${deadline_ms}"
        return 3
      fi
    fi
    remaining=$((deadline_ms - elapsed))
    wait_ms="${interval_ms}"
    if [ "${remaining}" -le 0 ]; then
      if [ "${attempt}" -ge "${min_attempts}" ]; then
        _poll_emit "${label}" timeout "${attempt}" "${elapsed}" "${deadline_ms}"
        echo "poll: deadline of $(_poll_fmt_s "${deadline_ms}")s exceeded after ${attempt} attempt(s) (streak ${streak}/${need}, last rc=${rc}): $*" >&2
        return 1
      fi
    elif [ "${wait_ms}" -gt "${remaining}" ] && [ "${attempt}" -ge "${min_attempts}" ]; then
      wait_ms="${remaining}"
    fi
    if [ "${POLL_JITTER:-0}" = "1" ] && [ "${wait_ms}" -gt 3 ]; then
      jitter=$((RANDOM % (wait_ms / 4 + 1)))
      wait_ms=$((wait_ms + jitter))
      if [ "${remaining}" -gt 0 ] && [ "${attempt}" -ge "${min_attempts}" ] && [ "${wait_ms}" -gt "${remaining}" ]; then
        wait_ms="${remaining}"
      fi
    fi
    _poll_sleep "$(_poll_fmt_s_dec "${wait_ms}")"
    if [ "${POLL_BACKOFF:-0}" = "1" ]; then
      interval_ms=$((interval_ms * 2))
      [ "${interval_ms}" -le "${max_ms}" ] || interval_ms="${max_ms}"
      # A base interval above the cap stays at the base, never shrinks.
      local base_ms
      base_ms="$(_poll_to_ms "${interval}")"
      [ "${interval_ms}" -ge "${base_ms}" ] || interval_ms="${base_ms}"
    fi
  done
}

# _poll_fmt_s_dec MS always prints a decimal (sleep argument), e.g. 1.000.
_poll_fmt_s_dec() {
  printf '%d.%03d' "$(($1 / 1000))" "$(($1 % 1000))"
}

# _poll_parse_args then run: shared by poll_until and poll_until_stable.
_poll_dispatch() {
  local need="$1" deadline="$2" interval="$3" ptmo=""
  shift 3
  if [ "${1:-}" = "--" ]; then
    shift
  elif [ "$#" -ge 2 ] && [ "${2}" = "--" ]; then
    ptmo="$1"
    shift 2
  else
    echo "usage: poll_until DEADLINE_S INTERVAL_S [PROBE_TIMEOUT_S] -- cmd args..." >&2
    return 2
  fi
  _poll_loop "${need}" "${deadline}" "${interval}" "${ptmo}" "$@"
}

poll_until() {
  if [ "$#" -lt 3 ]; then
    echo "usage: poll_until DEADLINE_S INTERVAL_S [PROBE_TIMEOUT_S] -- cmd args..." >&2
    return 2
  fi
  local deadline="$1" interval="$2"
  shift 2
  _poll_dispatch 1 "${deadline}" "${interval}" "$@"
}

poll_until_stable() {
  if [ "$#" -lt 4 ]; then
    echo "usage: poll_until_stable N DEADLINE_S INTERVAL_S [PROBE_TIMEOUT_S] -- cmd args..." >&2
    return 2
  fi
  local need="$1" deadline="$2" interval="$3"
  shift 3
  case "${need}" in
    '' | *[!0-9]* | 0 | 0[0-9]*)
      echo "poll: N must be a positive integer" >&2
      return 2
      ;;
  esac
  _poll_dispatch "${need}" "${deadline}" "${interval}" "$@"
}
