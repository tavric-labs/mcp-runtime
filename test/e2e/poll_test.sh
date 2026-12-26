#!/usr/bin/env bash
# Offline tests for lib/poll.sh using a virtual clock and fake commands.
set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/poll.sh
source "${SCRIPT_DIR}/lib/poll.sh"

VCLOCK=0
SLEEPS=()
_poll_now() { printf '%s' "${VCLOCK}"; }
_poll_sleep() {
  SLEEPS+=("$1")
  VCLOCK=$(awk -v c="${VCLOCK}" -v s="$1" 'BEGIN { printf "%d", c + s + 0.999 }')
}

fail() { echo "FAIL: $*" >&2; exit 1; }
reset() { VCLOCK=0; SLEEPS=(); CALLS=0; }

CALLS=0
SEQ=""
seq_cmd() {
  local idx=$((CALLS))
  CALLS=$((CALLS + 1))
  [ "${SEQ:$idx:1}" = "1" ]
}

# success on first try: no sleep
reset; SEQ="1"
poll_until 10 1 4 seq_cmd 2>/dev/null || fail "first-try success returned non-zero"
[ "${CALLS}" -eq 1 ] && [ "${#SLEEPS[@]}" -eq 0 ] || fail "first try: calls=${CALLS} sleeps=${#SLEEPS[@]}"

# success on 3rd try
reset; SEQ="001"
poll_until 30 1 4 seq_cmd 2>/dev/null || fail "third-try success returned non-zero"
[ "${CALLS}" -eq 3 ] || fail "expected 3 calls, got ${CALLS}"
[ "${SLEEPS[*]}" = "1 2" ] || fail "expected sleeps '1 2', got '${SLEEPS[*]}'"

# deadline expiry never returns 0, logs the last attempt
reset; SEQ=""
out="$(poll_until 5 1 2 seq_cmd 2>&1)"; rc=$?
[ "${rc}" -ne 0 ] || fail "deadline expiry returned 0"
case "${out}" in *"deadline of 5s exceeded"*"seq_cmd"*) ;; *) fail "missing deadline log: ${out}" ;; esac

# command that always succeeds late: success after deadline is still bounded
reset; SEQ=""
poll_until 0 1 1 seq_cmd 2>/dev/null && fail "zero deadline with failing cmd returned 0"

# backoff caps at MAX, fractional intervals work
reset; SEQ=""
poll_until 20 0.5 2 seq_cmd 2>/dev/null
[ "${SLEEPS[0]}" = "0.5" ] && [ "${SLEEPS[1]}" = "1" ] && [ "${SLEEPS[2]}" = "2" ] && [ "${SLEEPS[3]}" = "2" ] \
  || fail "backoff sequence wrong: ${SLEEPS[*]}"
for s in "${SLEEPS[@]}"; do
  awk -v s="${s}" 'BEGIN { exit !(s <= 2) }' || fail "interval ${s} exceeds max"
done

# poll_until_stable resets streak on failure: 1,1,0,1,1,1 needs 3 in a row
reset; SEQ="110111"
poll_until_stable 3 60 1 1 seq_cmd 2>/dev/null || fail "stable did not succeed"
[ "${CALLS}" -eq 6 ] || fail "stable streak reset: expected 6 calls, got ${CALLS}"

# stable never succeeds on an alternating sequence
reset; SEQ="10101010101010101010"
poll_until_stable 3 10 1 1 seq_cmd 2>/dev/null && fail "stable succeeded on alternating sequence"

# argument validation
poll_until 5 1 2 2>/dev/null && fail "missing command accepted"
poll_until abc 1 2 true 2>/dev/null && fail "non-numeric deadline accepted"

echo "poll_test.sh: ok"
