#!/usr/bin/env bash
# Offline automation gate: no Docker daemon, SSH target or Kubernetes context required.
# Also runs every offline test under test/e2e (python unittest, *_test.sh and,
# when node exists, *_test.cjs). scenarios_test.sh and staging_lib_test.sh are
# skipped here because ci.yaml runs them in their own steps. KUBECONFIG is
# pointed at an empty temp file so no test can reach a real cluster.
set -euo pipefail
KUBECONFIG="$(mktemp)"
export KUBECONFIG
trap 'rm -f "$KUBECONFIG"' EXIT
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"
for tool in python3 shellcheck; do
  command -v "$tool" >/dev/null || { echo "Missing prerequisite: $tool" >&2; exit 1; }
done
python3 -m unittest discover -s hack/tests -p '*_test.py'
python3 hack/deploy/pkgsite/deploy_remote_test.py
bash hack/qa/approval-policy-rehearsal_test.sh
python3 -m unittest discover -s test/e2e -p '*_test.py'
for t in test/e2e/*_test.sh; do
  [ -e "$t" ] || continue
  case "$(basename "$t")" in
    scenarios_test.sh | staging_lib_test.sh) continue ;;
  esac
  bash "$t"
done
if command -v node >/dev/null; then
  for t in test/e2e/*_test.cjs; do
    [ -e "$t" ] || continue
    node --test "$t"
  done
else
  echo 'node not found: skipping test/e2e/*_test.cjs' >&2
fi
(cd test/e2e && shellcheck -x lib/poll.sh poll_test.sh lib/image-pull-watchdog.sh image_pull_watchdog_test.sh)
sh -n install.sh
shellcheck install.sh
while IFS= read -r -d '' script; do
  bash -n "$script"
  shellcheck -x "$script"
done < <(find hack -type f -name '*.sh' -print0)
echo 'PASS: automation behavior, offline E2E tests, pkgsite rollback, shell syntax and ShellCheck'
