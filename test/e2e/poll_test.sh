#!/usr/bin/env bash
# shellcheck disable=SC2015 # assertions use the "cond && cond || fail" idiom on purpose.
# Offline tests for lib/poll.sh using a fake clock (POLL_CLOCK_CMD) and a fake
# sleep (POLL_SLEEP_CMD), so nothing here waits for real seconds except the
# per-probe timeout case. Runs under bash 3.2 and 5.
set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/poll.sh
source "${SCRIPT_DIR}/lib/poll.sh"

# Virtual time in milliseconds. The clock hook runs in a $(...) subshell and
# only reads VNOW_MS; the sleep hook runs in this shell and advances it.
VNOW_MS=0
SLEEPS=()
fake_clock() { printf '%s' "${VNOW_MS}"; }
fake_sleep() {
  SLEEPS+=("$1")
  VNOW_MS=$(awk -v c="${VNOW_MS}" -v s="$1" 'BEGIN { printf "%d", c + s * 1000 + 0.5 }')
}
export POLL_CLOCK_CMD=fake_clock POLL_SLEEP_CMD=fake_sleep

fail() { echo "FAIL: $*" >&2; exit 1; }
reset() {
  VNOW_MS=0
  SLEEPS=()
  CALLS=0
  unset POLL_BACKOFF POLL_MAX_INTERVAL_S POLL_MIN_ATTEMPTS POLL_JITTER POLL_LABEL POLL_FAST_FAIL STAGE_LOG_DIR
}

CALLS=0
SEQ=""
seq_cmd() {
  local idx=$((CALLS))
  CALLS=$((CALLS + 1))
  [ "${SEQ:$idx:1}" = "1" ]
}

# first-try success: no sleep
reset; SEQ="1"
poll_until 10 1 -- seq_cmd 2>/dev/null || fail "first-try success returned non-zero"
[ "${CALLS}" -eq 1 ] && [ "${#SLEEPS[@]}" -eq 0 ] || fail "first try: calls=${CALLS} sleeps=${#SLEEPS[@]}"

# third-try success at a fixed interval
reset; SEQ="001"
poll_until 30 1 -- seq_cmd 2>/dev/null || fail "third-try success returned non-zero"
[ "${CALLS}" -eq 3 ] || fail "expected 3 calls, got ${CALLS}"
[ "${SLEEPS[*]}" = "1.000 1.000" ] || fail "fixed interval expected sleeps '1.000 1.000', got '${SLEEPS[*]}'"

# deadline expiry returns 1 and logs the last attempt
reset; SEQ=""
out="$(poll_until 5 1 -- seq_cmd 2>&1)"; rc=$?
[ "${rc}" -eq 1 ] || fail "deadline expiry rc=${rc}, want 1"
case "${out}" in *"result=timeout"*"timeout_s=5"*) ;; *) fail "missing timeout log: ${out}" ;; esac

# zero deadline still probes exactly once
reset; SEQ=""
poll_until 0 1 -- seq_cmd 2>/dev/null; rc=$?
[ "${rc}" -eq 1 ] && [ "${CALLS}" -eq 1 ] || fail "zero deadline: rc=${rc} calls=${CALLS}, want rc=1 calls=1"
reset; SEQ="1"
poll_until 0 1 -- seq_cmd 2>/dev/null || fail "zero deadline with passing probe must succeed (at least one probe)"

# leading-dot and fractional numbers never abort a set -e shell (arithmetic syntax error regression)
reset
( set -euo pipefail; rc=0; poll_until .5 1 -- false 2>/dev/null || rc=$?; [ "${rc}" -eq 1 ] || [ "${rc}" -eq 2 ]; echo survived ) >/dev/null \
  || fail "leading-dot deadline aborted the shell"
for d in .5 0.5 5. 1.25; do
  reset; SEQ=""
  poll_until "${d}" .25 -- seq_cmd 2>/dev/null; rc=$?
  [ "${rc}" -eq 1 ] || fail "deadline '${d}' accepted? rc=${rc}, want 1"
done
reset; SEQ="01"
poll_until 5 .5 -- seq_cmd 2>/dev/null || fail "leading-dot interval failed"
[ "${SLEEPS[*]}" = "0.500" ] || fail "leading-dot interval sleep: '${SLEEPS[*]}'"

# sub-millisecond digits round the budget up, never down
[ "$(_poll_to_ms 1.0001)" = "1001" ] && [ "$(_poll_to_ms .5)" = "500" ] && [ "$(_poll_to_ms 5.)" = "5000" ] \
  && [ "$(_poll_to_ms 1.0000)" = "1000" ] || fail "_poll_to_ms rounding"

# bad numbers are rc 2 and never kill a set -e caller
for bad in 1e3 -1 "" abc 1.2.3 .; do
  reset
  ( set -euo pipefail; rc=0; poll_until "${bad}" 1 -- true 2>/dev/null || rc=$?; [ "${rc}" -eq 2 ] ) \
    || fail "deadline '${bad}' not rejected with rc 2"
  ( set -euo pipefail; rc=0; poll_until 5 "${bad}" -- true 2>/dev/null || rc=$?; [ "${rc}" -eq 2 ] ) \
    || fail "interval '${bad}' not rejected with rc 2"
done
poll_until 5 1 2>/dev/null; [ "$?" -eq 2 ] || fail "missing -- and command not rc 2"
poll_until 5 1 -- 2>/dev/null; [ "$?" -eq 2 ] || fail "missing command not rc 2"
poll_until 5 1 4 true 2>/dev/null; [ "$?" -eq 2 ] || fail "missing -- separator not rc 2"
POLL_MIN_ATTEMPTS=0 poll_until 5 1 -- true 2>/dev/null; [ "$?" -eq 2 ] || fail "POLL_MIN_ATTEMPTS=0 not rc 2"

# last sleep is clamped to the remaining budget: 2s deadline finishes at 2s, not 3s
reset
poll_until 2 1 4 -- false 2>/dev/null; rc=$?
[ "${rc}" -eq 1 ] || fail "clamp case rc=${rc}"
[ "${VNOW_MS}" -eq 2000 ] || fail "deadline 2 finished at ${VNOW_MS}ms, want 2000"
reset
poll_until 2 1.5 -- false 2>/dev/null
[ "${SLEEPS[*]}" = "1.500 0.500" ] || fail "clamped sleeps: '${SLEEPS[*]}'"
[ "${VNOW_MS}" -eq 2000 ] || fail "deadline 2/1.5 finished at ${VNOW_MS}ms, want 2000"

# backoff 1,2,4,8,8 capped; first retry at the base interval
reset
POLL_BACKOFF=1 poll_until 40 1 -- false 2>/dev/null
[ "${SLEEPS[0]}" = "1.000" ] && [ "${SLEEPS[1]}" = "2.000" ] && [ "${SLEEPS[2]}" = "4.000" ] \
  && [ "${SLEEPS[3]}" = "8.000" ] && [ "${SLEEPS[4]}" = "8.000" ] || fail "backoff sequence: ${SLEEPS[*]}"
reset
POLL_BACKOFF=1 POLL_MAX_INTERVAL_S=3 poll_until 40 1 -- false 2>/dev/null
if ! { [ "${SLEEPS[0]}" = "1.000" ] && [ "${SLEEPS[1]}" = "2.000" ] && [ "${SLEEPS[2]}" = "3.000" ] && [ "${SLEEPS[3]}" = "3.000" ]; }; then
  fail "backoff with custom cap: ${SLEEPS[*]}"
fi
reset
poll_until 10 1 -- false 2>/dev/null
for s in "${SLEEPS[@]}"; do [ "${s}" = "1.000" ] || [ "${s}" = "0.500" ] || fail "unset POLL_BACKOFF must keep a fixed interval, got ${SLEEPS[*]}"; done

# POLL_MIN_ATTEMPTS: probes continue past the deadline until the minimum is reached
reset; SEQ=""
POLL_MIN_ATTEMPTS=4 poll_until 1 1 -- seq_cmd 2>/dev/null; rc=$?
if ! { [ "${rc}" -eq 1 ] && [ "${CALLS}" -eq 4 ]; }; then fail "POLL_MIN_ATTEMPTS=4: rc=${rc} calls=${CALLS}"; fi
reset; SEQ="0001"
POLL_MIN_ATTEMPTS=4 poll_until 1 1 -- seq_cmd 2>/dev/null || fail "late success within min attempts not honored"

# fast-fail predicate returns 3 without exhausting the deadline
fastfail() { [ "$1" -eq 7 ]; }
rc7() { return 7; }
reset
POLL_FAST_FAIL=fastfail poll_until 30 1 -- rc7 2>/dev/null; rc=$?
[ "${rc}" -eq 3 ] || fail "fast-fail rc=${rc}, want 3"
[ "${VNOW_MS}" -eq 0 ] || fail "fast-fail should not sleep"

# convergence log: stderr line and waits.jsonl
reset; SEQ="001"
logdir="$(mktemp -d)"
out="$(STAGE_LOG_DIR="${logdir}" POLL_LABEL=demo poll_until 30 1 -- seq_cmd 2>&1)"
case "${out}" in *"poll label=demo result=ok attempts=3 elapsed_ms=2000 timeout_s=30"*) ;; *) fail "stderr line: ${out}" ;; esac
[ "$(wc -l <"${logdir}/waits.jsonl" | tr -d ' ')" = "1" ] || fail "waits.jsonl line count"
[ "$(cat "${logdir}/waits.jsonl")" = '{"label":"demo","attempts":3,"elapsed_ms":2000,"timeout_s":30,"result":"ok"}' ] \
  || fail "waits.jsonl content: $(cat "${logdir}/waits.jsonl")"
reset; SEQ=""
STAGE_LOG_DIR="${logdir}" POLL_LABEL='we"ird' poll_until .5 .25 -- seq_cmd 2>/dev/null
tail -n 1 "${logdir}/waits.jsonl" | python3 -c 'import json,sys; d=json.loads(sys.stdin.read()); assert d["result"]=="timeout" and d["timeout_s"]==0.5 and d["label"]=="we\"ird" and d["attempts"]>=2, d' \
  || fail "timeout waits.jsonl line invalid: $(tail -n 1 "${logdir}/waits.jsonl")"
reset; SEQ="1"
poll_until 5 1 -- seq_cmd >/dev/null 2>&1
[ ! -e "$(pwd)/waits.jsonl" ] || fail "waits.jsonl written without STAGE_LOG_DIR"
# an unwritable log dir never fails the poll
reset; SEQ="1"
STAGE_LOG_DIR="${logdir}/missing/dir" poll_until 5 1 -- seq_cmd 2>/dev/null || fail "log failure failed the poll"
rm -rf "${logdir}"

# poll_until_stable resets the streak on failure: 1,1,0,1,1,1 needs 3 in a row
reset; SEQ="110111"
poll_until_stable 3 60 1 -- seq_cmd 2>/dev/null || fail "stable did not succeed"
[ "${CALLS}" -eq 6 ] || fail "stable streak reset: expected 6 calls, got ${CALLS}"
reset; SEQ="10101010101010101010"
poll_until_stable 3 10 1 -- seq_cmd 2>/dev/null && fail "stable succeeded on alternating sequence"
poll_until_stable 0 10 1 -- true 2>/dev/null; [ "$?" -eq 2 ] || fail "stable N=0 not rc 2"

# per-probe timeout (real clock/sleep): a hung probe is killed and does not eat the budget
unset POLL_CLOCK_CMD POLL_SLEEP_CMD
reset
hang() { sleep 5; }
t0=$SECONDS
POLL_MIN_ATTEMPTS=2 poll_until 1 .2 .3 -- hang 2>/dev/null; rc=$?
[ "${rc}" -eq 1 ] || fail "probe timeout rc=${rc}"
[ $((SECONDS - t0)) -lt 4 ] || fail "hung probe not killed, took $((SECONDS - t0))s"

# real clock: sub-second deadline finishes quickly and does a probe
reset
t0=$SECONDS
poll_until .5 .1 -- false 2>/dev/null; rc=$?
if ! { [ "${rc}" -eq 1 ] && [ $((SECONDS - t0)) -le 2 ]; }; then fail "real-clock .5s deadline: rc=${rc}"; fi

echo "poll_test.sh: ok"
