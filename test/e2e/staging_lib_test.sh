#!/usr/bin/env bash
# Offline tests for test/e2e/lib/staging.sh: the disposable-target guard, the
# marker check, and the stage runner/summary. No network or cluster needed;
# DNS is replaced by a static table through STAGING_RESOLVE_TABLE.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
bash "${SCRIPT_DIR}/namespace_placement_test.sh"
bash "${SCRIPT_DIR}/staging_issuer_test.sh"
# shellcheck source=test/e2e/lib/staging.sh
source "${SCRIPT_DIR}/lib/staging.sh"
# shellcheck source=test/e2e/lib/k3s-installer.sh
source "${SCRIPT_DIR}/lib/k3s-installer.sh"
# shellcheck source=test/e2e/lib/staging-vm-clean.sh
source "${SCRIPT_DIR}/lib/staging-vm-clean.sh"
# shellcheck source=hack/lib/adapter-readiness.sh
source "${SCRIPT_DIR}/../../hack/lib/adapter-readiness.sh"

TMP="$(mktemp -d)"
trap 'rm -rf "${TMP}"' EXIT
FAILURES=0

pass() { echo "[pass] $1"; }
failed() {
  echo "[fail] $1" >&2
  FAILURES=$((FAILURES + 1))
}
expect_ok() {
  local name="$1"
  shift
  if "$@" >"${TMP}/out" 2>&1; then pass "${name}"; else
    failed "${name}"
    cat "${TMP}/out" >&2
  fi
}
expect_fail() {
  local name="$1"
  shift
  if "$@" >"${TMP}/out" 2>&1; then
    failed "${name} (expected refusal)"
    cat "${TMP}/out" >&2
  else pass "${name}"; fi
}
expect_eq() {
  if [[ "$2" == "$3" ]]; then pass "$1"; else failed "$1: got '$2', want '$3'"; fi
}

identity_diagnostic_case() (
  local fixture_exit="$1" fixture_message="$2"
  BIN=identity_fixture_cli
  identity_fixture_cli() {
    [[ "$*" == 'cluster identity status --server mcp-servers-org/fixture' ]] || return 97
    printf '%s\n' "${fixture_message}" 'Remedy: reconcile workload trust'
    return "${fixture_exit}"
  }
  staging_identity_expect_failure mcp-servers-org/fixture 'workload CA expires within 30 days' "${TMP}/identity-output"
)
identity_cleanup_case() (
  local cleanup_status="$1" original_status="$2"
  cleanup_identity_probe() { return "${cleanup_status}"; }
  trap 'staging_identity_finish "$?"' EXIT
  exit "${original_status}"
)
expect_ok 'identity cleanup retains successful acceptance' identity_cleanup_case 0 0
expect_fail 'identity cleanup failure fails otherwise successful acceptance' identity_cleanup_case 1 0
expect_fail 'identity successful cleanup preserves original diagnostic failure' identity_cleanup_case 0 2
expect_ok 'identity diagnostic requires nonzero status and exact public reason' identity_diagnostic_case 1 'workload CA expires within 30 days'
expect_fail 'identity diagnostic rejects a zero exit despite warning text' identity_diagnostic_case 0 'workload CA expires within 30 days'
expect_fail 'identity diagnostic rejects an unrelated failure' identity_diagnostic_case 1 'connection refused'
expect_fail 'identity diagnostic rejects private key output' identity_diagnostic_case 1 $'workload CA expires within 30 days\n-----BEGIN EC PRIVATE KEY-----'
expect_fail 'identity diagnostic rejects unused Secret field output' identity_diagnostic_case 1 $'workload CA expires within 30 days\ne2e-private-field-sentinel'
expect_fail 'identity diagnostic rejects full certificate output' identity_diagnostic_case 1 $'workload CA expires within 30 days\n-----BEGIN CERTIFICATE-----'

registry_token_case() (
  WORK_DIR="${TMP}"
  PLATFORM_URL=https://platform.e2e.mcpruntime.org
  local scenario="$1"
  curl() {
    local request_args="$*"
    [[ "${request_args}" == *'--data-urlencode service=mcp-runtime-registry'* && "${request_args}" == *'scope=repository:demo:pull'* && "${request_args}" == *'https://platform.e2e.mcpruntime.org/api/v1/registry/token'* ]] || return 1
    case "${scenario}" in
      success) printf '{"token":"signed.test.token"}' >"${WORK_DIR}/registry-token-response.json"; printf 200 ;;
      denied) printf '{"error":"forbidden"}' >"${WORK_DIR}/registry-token-response.json"; printf 403 ;;
      malformed) printf '{"token":"unsafe token"}' >"${WORK_DIR}/registry-token-response.json"; printf 200 ;;
    esac
  }
  staging_registry_bearer_config "${TMP}/basic-config" "${TMP}/bearer-config" repository:demo:pull
)
expect_ok "registry probe exchanges scoped bearer token" registry_token_case success
expect_eq "registry probe uses bearer auth" "$(cat "${TMP}/bearer-config")" 'header = "Authorization: Bearer signed.test.token"'
expect_fail "registry probe refuses denied token exchange" registry_token_case denied
expect_fail "registry probe refuses malformed bearer token" registry_token_case malformed

adapter_pull_scope_case() (
  local calls="${TMP}/adapter-pull-calls"
  : >"${calls}"
  PLATFORM_URL=https://platform.e2e.mcpruntime.org
  BIN=fake_registry_cli
  fake_registry_cli() {
    [[ "${MCP_PLATFORM_API_PROFILE}" == e2e && "$*" == 'registry enable-auth --realm https://platform.e2e.mcpruntime.org/api/v1/registry/token --pull-namespace mcp-servers-org --allow-bundled-broker' ]] || return 1
    printf 'rotate\n' >>"${calls}"
  }
  kubectl() {
    case "$*" in
      '-n mcp-servers-org get deploy fixture'|'-n mcp-servers-org get deploy other') return 0 ;;
      '-n mcp-servers-org get secret mcp-runtime-registry-pull -o json')
        [[ "$(cat "${calls}")" == rotate ]] || return 1
        printf '{"apiVersion":"v1","kind":"Secret","type":"kubernetes.io/dockerconfigjson","data":{}}'
        ;;
      'apply -f -') jq -e '.metadata.namespace == "mcp-servers-org" and .metadata.name == "fixture-pull"' >/dev/null ;;
      *) return 1 ;;
    esac
  }
  staging_adapter_provision_pull mcp-servers-org fixture-pull fixture other
)
expect_ok "adapter fixture rotates and copies its own namespace credential" adapter_pull_scope_case

# --- flags and URL parsing --------------------------------------------------
installer_download_case() (
  local scenario="$1" calls=0
  curl() {
    calls=$((calls + 1))
    case "${scenario}:${calls}" in
      primary:1|fallback:2) printf '#!/bin/sh\nexit 0\n' >"${TMP}/installer.sh"; return 0 ;;
      empty:*) : >"${TMP}/installer.sh"; return 0 ;;
      invalid:*) printf 'if\n' >"${TMP}/installer.sh"; return 0 ;;
      *) printf 'partial download\n' >"${TMP}/installer.sh"; return 22 ;;
    esac
  }
  if staging_download_k3s_installer "${TMP}/installer.sh"; then
    case "${scenario}" in
      primary) [[ "${calls}" == 1 ]] ;;
      fallback) [[ "${calls}" == 2 ]] ;;
      *) return 1 ;;
    esac
  else
    [[ "${calls}" == 2 && ! -e "${TMP}/installer.sh" && "${scenario}" != primary && "${scenario}" != fallback ]]
  fi
)
for scenario in primary fallback failure empty invalid; do
  expect_ok "k3s installer download: ${scenario}" installer_download_case "${scenario}"
done

printf '%s\n' '{"error":"session_not_found"}' >"${TMP}/session-pending.json"
printf '%s\n' '{"error":"invalid_token"}' >"${TMP}/invalid-token.json"
printf '%s\n' '{"error":"missing_identity","detail":"session_not_found"}' >"${TMP}/missing-identity.json"
printf '%s\n' 'not json session_not_found' >"${TMP}/invalid-json.txt"
expect_ok "initialize waits for a newly enrolled session" mcpruntime_adapter_initialize_pending 401 "${TMP}/session-pending.json"
expect_fail "initialize rejects invalid token immediately" mcpruntime_adapter_initialize_pending 401 "${TMP}/invalid-token.json"
expect_fail "initialize rejects missing identity despite matching detail" mcpruntime_adapter_initialize_pending 401 "${TMP}/missing-identity.json"
expect_fail "initialize rejects malformed auth error" mcpruntime_adapter_initialize_pending 401 "${TMP}/invalid-json.txt"
expect_fail "initialize rejects a policy denial" mcpruntime_adapter_initialize_pending 403 "${TMP}/session-pending.json"
expect_fail "initialize does not retry success" mcpruntime_adapter_initialize_pending 200 "${TMP}/session-pending.json"
for status in 000 404 502 503; do
  expect_ok "initialize waits for route HTTP ${status}" mcpruntime_adapter_initialize_pending "${status}" "${TMP}/session-pending.json"
done

expect_ok "flag true" staging_flag_enabled true
expect_ok "flag 1" staging_flag_enabled 1
expect_ok "flag YES" staging_flag_enabled YES
expect_fail "flag false" staging_flag_enabled false
expect_fail "flag empty" staging_flag_enabled ""
expect_eq "url host https" "$(staging_url_host https://Platform.E2E.mcpruntime.org/api/v1)" platform.e2e.mcpruntime.org
expect_eq "url host with port" "$(staging_url_host registry.e2e.mcpruntime.org:443)" registry.e2e.mcpruntime.org
expect_eq "url host trailing dot" "$(staging_url_host https://mcp.e2e.mcpruntime.org./x)" mcp.e2e.mcpruntime.org

# --- suffix rules -------------------------------------------------------------
expect_ok "suffix match" staging_host_has_suffix platform.e2e.mcpruntime.org e2e.mcpruntime.org
expect_ok "suffix match nested" staging_host_has_suffix run-abc.e2e.mcpruntime.org .e2e.mcpruntime.org
expect_fail "suffix apex itself" staging_host_has_suffix e2e.mcpruntime.org e2e.mcpruntime.org
expect_fail "suffix production host" staging_host_has_suffix platform.mcpruntime.org e2e.mcpruntime.org
expect_fail "suffix lookalike label" staging_host_has_suffix evil-e2e.mcpruntime.org e2e.mcpruntime.org
expect_fail "suffix embedded" staging_host_has_suffix platform.e2e.mcpruntime.org.attacker.test e2e.mcpruntime.org
expect_ok "safe suffix" staging_suffix_is_safe e2e.mcpruntime.org mcpruntime.org
expect_ok "safe foreign suffix" staging_suffix_is_safe e2e.example.test mcpruntime.org
expect_fail "unsafe suffix equals production" staging_suffix_is_safe mcpruntime.org mcpruntime.org
expect_fail "unsafe suffix parent of production" staging_suffix_is_safe org mcpruntime.org
expect_fail "unsafe single-label suffix" staging_suffix_is_safe example.org mcpruntime.org

# --- guard with a fake resolver ------------------------------------------------
cat >"${TMP}/dns" <<'EOF'
platform.mcpruntime.org 198.51.100.14
registry.mcpruntime.org 198.51.100.14
mcp.mcpruntime.org 198.51.100.14
auth.mcpruntime.org 198.51.100.14
platform.e2e.mcpruntime.org 198.51.100.81
registry.e2e.mcpruntime.org 198.51.100.81
mcp.e2e.mcpruntime.org 198.51.100.81
auth.e2e.mcpruntime.org 198.51.100.81
hijacked.e2e.mcpruntime.org 198.51.100.14
vm.example.test 198.51.100.81
EOF
export STAGING_RESOLVE_TABLE="${TMP}/dns"
HOSTS=(platform.e2e.mcpruntime.org registry.e2e.mcpruntime.org mcp.e2e.mcpruntime.org auth.e2e.mcpruntime.org)

expect_ok "guard accepts the disposable VM by IP" staging_guard_hosts 198.51.100.81 "${HOSTS[@]}"
expect_ok "guard accepts the disposable VM by name" staging_guard_hosts vm.example.test "${HOSTS[@]}"
expect_ok "guard accepts on-VM run without VM host" staging_guard_hosts "" "${HOSTS[@]}"
expect_fail "guard refuses the production VM address" staging_guard_hosts 198.51.100.14 "${HOSTS[@]}"
expect_fail "guard refuses a production hostname as VM" staging_guard_hosts platform.mcpruntime.org "${HOSTS[@]}"
expect_fail "guard refuses a production hostname in the E2E host list" staging_guard_hosts 198.51.100.81 platform.mcpruntime.org
expect_fail "guard refuses an E2E host resolving to production" staging_guard_hosts 198.51.100.81 hijacked.e2e.mcpruntime.org
expect_fail "guard refuses an unresolvable E2E host" staging_guard_hosts 198.51.100.81 missing.e2e.mcpruntime.org
expect_fail "guard refuses a VM the E2E hosts do not point at" staging_guard_hosts 203.0.113.9 "${HOSTS[@]}"
expect_fail "guard refuses with no hosts" staging_guard_hosts 198.51.100.81
expect_fail "guard refuses a suffix override to production" \
  env E2E_DISPOSABLE_DOMAIN_SUFFIX=mcpruntime.org bash -c "source '${SCRIPT_DIR}/lib/staging.sh'; staging_guard_hosts 198.51.100.81 platform.mcpruntime.org"
grep -v '^platform.mcpruntime.org\|^registry.mcpruntime.org\|^mcp.mcpruntime.org\|^auth.mcpruntime.org' \
  "${TMP}/dns" >"${TMP}/dns-noprod"
expect_fail "guard fails closed when production does not resolve" \
  env STAGING_RESOLVE_TABLE="${TMP}/dns-noprod" bash -c "source '${SCRIPT_DIR}/lib/staging.sh'; staging_guard_hosts 198.51.100.81 platform.e2e.mcpruntime.org"
expect_ok "local ips distinct from production" staging_guard_local_ips 10.0.0.5 198.51.100.81
expect_fail "local ips include production" staging_guard_local_ips 10.0.0.5 198.51.100.14
expect_eq "no IP literal is hardcoded for production" \
  "$(grep -cE '([0-9]{1,3}\.){3}[0-9]{1,3}' "${SCRIPT_DIR}/lib/staging.sh" || true)" 0

# A per-run OAuth enable switch must override a disabled VM setting without
# turning off a previously enabled provider or touching the preserved file.
(E2E_WITH_MCP_AUTH=0; staging_enable_mcp_auth_for_run true; [[ "${E2E_WITH_MCP_AUTH}" == 1 ]]) && pass "run enables configured-off mcp-auth" || failed "run enables configured-off mcp-auth"
(E2E_WITH_MCP_AUTH=1; staging_enable_mcp_auth_for_run false; [[ "${E2E_WITH_MCP_AUTH}" == 1 ]]) && pass "default preserves configured-on mcp-auth" || failed "default preserves configured-on mcp-auth"
(E2E_WITH_MCP_AUTH=0; staging_enable_mcp_auth_for_run false; [[ "${E2E_WITH_MCP_AUTH}" == 0 ]]) && pass "default preserves configured-off mcp-auth" || failed "default preserves configured-off mcp-auth"
(E2E_WITH_MCP_AUTH=1; staging_enable_mcp_auth_for_run disabled; [[ "${E2E_WITH_MCP_AUTH}" == 0 ]]) && pass "matrix explicitly disables configured-on mcp-auth" || failed "matrix explicitly disables configured-on mcp-auth"
(E2E_WITH_MCP_AUTH=0; staging_enable_mcp_auth_for_run enabled; [[ "${E2E_WITH_MCP_AUTH}" == 1 ]]) && pass "matrix explicitly enables configured-off mcp-auth" || failed "matrix explicitly enables configured-off mcp-auth"

auth_fixture_case() (
  local enabled="$1" restored="$2"
  export E2E_WITH_MCP_AUTH="${enabled}" E2E_MCP_AUTH_SIGNING_KEY_SECRET=mcp-auth-signing-key
  export E2E_BACKUP_DIR="${TMP}/auth-key-${enabled}-${restored}"
  mkdir -p "${E2E_BACKUP_DIR}"
  kubectl() {
    if [[ "$*" == *'get secret'* ]]; then [[ "${restored}" == yes ]]; return; fi
    printf '%s\n' "$*" >>"${E2E_BACKUP_DIR}/calls"
    if [[ "$*" == apply* ]]; then cat >/dev/null; else echo '{}'; fi
  }
  openssl() {
    printf '%s\n' "$*" >>"${E2E_BACKUP_DIR}/openssl-calls"
    local previous='' arg
    for arg in "$@"; do
      if [[ "${previous}" == -out ]]; then printf 'private fixture key' >"${arg}"; fi
      previous="${arg}"
    done
  }
  staging_prepare_mcp_auth_signing_key || return
  if [[ "${enabled}" == 0 || "${restored}" == yes ]]; then
    [[ ! -e "${E2E_BACKUP_DIR}/calls" && ! -e "${E2E_BACKUP_DIR}/openssl-calls" ]]
  else
    [[ -s "${E2E_BACKUP_DIR}/mcp-auth-signing-key.pem" ]] || return
    grep -q 'create secret generic mcp-auth-signing-key' "${E2E_BACKUP_DIR}/calls" || return
    staging_prepare_mcp_auth_signing_key || return
    [[ "$(wc -l <"${E2E_BACKUP_DIR}/openssl-calls" | tr -d ' ')" == 1 ]]
  fi
)
expect_ok "auth-off staging does not provision a signing key" auth_fixture_case 0 no
expect_ok "auth-on staging preserves a restored signing key" auth_fixture_case 1 yes
expect_ok "auth-on staging provisions and reuses a private fixture key" auth_fixture_case 1 no

oidc_path_case() (
  E2E_WITH_MCP_AUTH=1
  AUTH_URL=https://auth.e2e.mcpruntime.org
  MCP_URL=https://mcp.e2e.mcpruntime.org
  E2E_MCP_AUTH_ISSUER_URL=${AUTH_URL}/mcp-auth
  STAGING_ARTIFACT_DIR=${TMP}/oidc-path
  mkdir -p "${STAGING_ARTIFACT_DIR}"
  E2E_MCP_AUTH_CONNECTORS_FILE=${STAGING_ARTIFACT_DIR}/connectors.json
  E2E_MCP_AUTH_CONNECTOR=keycloak
  printf '%s' '{"keycloak":{"issuer":"https://keycloak.example.test/realms/e2e"}}' >"${E2E_MCP_AUTH_CONNECTORS_FILE}"
  kubectl() { echo https://accounts.google.com; }
  BIN=oidc_fixture_cli
  oidc_fixture_cli() {
    [[ "$*" == 'auth provider-check --issuer-url https://keycloak.example.test/realms/e2e' ]]
  }
  curl() {
    local arg url=''
    for arg in "$@"; do
      url="${arg}"
    done
    case "${url}" in
      "${AUTH_URL}/.well-known/openid-configuration/mcp-auth"|"${AUTH_URL}/.well-known/oauth-authorization-server/mcp-auth")
        printf '%s' '{"issuer":"https://auth.e2e.mcpruntime.org/mcp-auth","jwks_uri":"https://auth.e2e.mcpruntime.org/mcp-auth/jwks"}' ;;
      "${AUTH_URL}/mcp-auth/jwks") echo '{"keys":[{}]}' ;;
      "${MCP_URL}/") echo 'www-authenticate: Bearer' ;;
      *) return 91 ;;
    esac
  }
  unset E2E_OIDC_TEST_USERNAME E2E_OIDC_TEST_PASSWORD E2E_OIDC_TEST_CLIENT_ID
  staging_check_oidc
)
expect_ok "OIDC probes use the bundled issuer path and upstream connector issuer" oidc_path_case
expect_fail "unknown auth matrix mode fails closed" staging_enable_mcp_auth_for_run typo
(E2E_PLATFORM_MODE=public; E2E_WITH_MCP_AUTH=0; kubectl() { [[ "$*" == *configmap* ]] && echo public; return 0; }; staging_check_release_profile) && pass "installed public/auth-off cell verified" || failed "installed public/auth-off cell verified"
(E2E_PLATFORM_MODE=public; E2E_WITH_MCP_AUTH=1; kubectl() { if [[ "$*" == *configmap* ]]; then echo public; else echo deployment.apps/mcp-auth-server; fi; }; staging_check_release_profile) && pass "installed public/auth-on cell verified" || failed "installed public/auth-on cell verified"
if (E2E_PLATFORM_MODE=public; kubectl() { echo org; }; staging_check_release_profile); then failed "wrong installed mode refused"; else pass "wrong installed mode refused"; fi
if (E2E_PLATFORM_MODE=org; E2E_WITH_MCP_AUTH=0; kubectl() { if [[ "$*" == *configmap* ]]; then echo org; else echo deployment.apps/mcp-auth-server; fi; }; staging_check_release_profile); then failed "auth-off cell refuses leftover auth deployment"; else pass "auth-off cell refuses leftover auth deployment"; fi

# --- marker --------------------------------------------------------------------
staging_marker_content vm-e2e-01 >"${TMP}/marker"
expect_ok "marker valid" staging_marker_valid "${TMP}/marker" vm-e2e-01
expect_fail "marker missing" staging_marker_valid "${TMP}/absent" vm-e2e-01
expect_fail "marker for another host" staging_marker_valid "${TMP}/marker" other-vm
printf 'something else\nhostname=vm-e2e-01\nsuffix=e2e.mcpruntime.org\n' >"${TMP}/bad-magic"
expect_fail "marker bad magic" staging_marker_valid "${TMP}/bad-magic" vm-e2e-01
printf '%s\nhostname=vm-e2e-01\nsuffix=e2e.other.test\n' "${STAGING_MARKER_MAGIC}" >"${TMP}/bad-suffix"
expect_fail "marker for another suffix" staging_marker_valid "${TMP}/bad-suffix" vm-e2e-01
staging_marker_content devbox >"${TMP}/devbox"
expect_fail "marker on a production machine name" staging_marker_valid "${TMP}/devbox" devbox

# --- stage runner and summary ----------------------------------------------------
run_stage_suite() {
  local dir="$1"
  STAGING_LOG_PREFIX="test"
  staging_stages_init "${dir}" "${dir}/state.env"
  # shellcheck disable=SC2329 # invoked indirectly through staging_run_stage
  stage_ok() { echo "hello"; staging_state_set HANDOFF "from stage"; }
  # shellcheck disable=SC2329
  stage_soft_fail() { false; echo "not reached"; }
  # shellcheck disable=SC2329
  stage_skip() { staging_skip "not configured"; }
  # shellcheck disable=SC2329
  stage_uses_handoff() { [[ "${HANDOFF}" == "from stage" ]]; }
  # shellcheck disable=SC2329
  stage_critical_fail() { return 3; }
  staging_run_stage ok soft "n/a" stage_ok
  staging_run_stage soft-fail soft "a soft check broke" stage_soft_fail
  staging_run_stage skip soft "n/a" stage_skip
  staging_run_stage handoff soft "state file not sourced" stage_uses_handoff
  staging_run_stage critical critical "setup broke" stage_critical_fail
  staging_run_stage after-critical soft "n/a" stage_ok
  if staging_finish test-run >"${dir}/finish.out" 2>&1; then
    return 1
  fi
  return 0
}
STAGE_DIR="${TMP}/stages"
# Not inside `if`/`||`: bash ignores errexit for everything run from a
# conditional context, including the stage subshells, and the runners never
# call staging_run_stage that way either.
set +e
(run_stage_suite "${STAGE_DIR}") >"${TMP}/suite.out" 2>&1
suite_rc=$?
set -e
if [[ ${suite_rc} -eq 0 ]]; then
  pass "stage runner reports overall failure"
else
  failed "stage runner reports overall failure"
  cat "${TMP}/suite.out" >&2
fi
statuses="$(jq -r '[.stages[] | "\(.stage)=\(.status)"] | join(",")' "${STAGE_DIR}/summary.json")"
expect_eq "stage statuses" "${statuses}" \
  "ok=passed,soft-fail=failed,skip=skipped,handoff=passed,critical=failed,after-critical=skipped"
expect_eq "summary result" "$(jq -r .result "${STAGE_DIR}/summary.json")" failed
expect_eq "summary counts" "$(jq -c .counts "${STAGE_DIR}/summary.json")" '{"failed":2,"passed":2,"skipped":2}'
expect_eq "skip reason recorded" "$(jq -r '.stages[] | select(.stage=="skip") | .detail' "${STAGE_DIR}/summary.json")" "not configured"
expect_ok "stage log written" grep -q hello "${STAGE_DIR}/stages/01-ok.log"
expect_ok "errexit stops a stage body" bash -c "! grep -q 'not reached' '${STAGE_DIR}/stages/02-soft-fail.log'"
expect_ok "summary.md names the failure and hint" grep -q 'critical.*setup broke' "${STAGE_DIR}/summary.md"
expect_ok "failure summary printed" grep -q 'FAILED critical -- likely cause: setup broke' "${STAGE_DIR}/finish.out"

# --- adapter-certificate setup environment ---------------------------------------
adapter_env() {
  (
    unset MCP_ADAPTER_CERTIFICATES MCP_TRUST_DOMAIN MCP_DEFAULT_INGRESS_TLS_SECRET_NAMESPACE \
      E2E_ADAPTER_TRUST_DOMAIN E2E_MTLS_TRUST_DOMAIN E2E_DISPOSABLE_DOMAIN_SUFFIX
    # shellcheck disable=SC2163 # NAME=VALUE pairs
    export "$@"
    staging_configure_adapter_certificates
    printf '%s|%s|%s' "${MCP_ADAPTER_CERTIFICATES:-}" "${MCP_TRUST_DOMAIN:-}" "${MCP_DEFAULT_INGRESS_TLS_SECRET_NAMESPACE:-}"
  )
}
expect_eq "adapter certificates enabled with the workload issuer" \
  "$(adapter_env E2E_MTLS_CLUSTER_ISSUER=mcp-runtime-ca)" "true|e2e.mcpruntime.org|mcp-platform"
expect_eq "adapter certificates honor an explicit trust domain" \
  "$(adapter_env E2E_MTLS_CLUSTER_ISSUER=mcp-runtime-ca E2E_ADAPTER_TRUST_DOMAIN=staging.example.test)" \
  "true|staging.example.test|mcp-platform"
expect_eq "adapter certificates off without a workload issuer" \
  "$(adapter_env E2E_MTLS_CLUSTER_ISSUER= MCP_ADAPTER_CERTIFICATES=true)" "||"
expect_eq "adapter certificates opt-out" \
  "$(adapter_env E2E_MTLS_CLUSTER_ISSUER=mcp-runtime-ca E2E_ADAPTER_CERTIFICATES=false)" "||"

staging_auth_decision_case() (
  local output="$1" status="$2" expected="$3" decision
  kubectl() { printf '%s\n' "${output}"; return "${status}"; }
  decision="$(staging_auth_can_i create certificaterequests.cert-manager.io)" || return 1
  [[ "${decision}" == "${expected}" ]]
)
expect_ok "adapter authorization accepts a denied can-i result" staging_auth_decision_case no 1 no
expect_ok "adapter authorization accepts an allowed can-i result" staging_auth_decision_case yes 0 yes
expect_fail "adapter authorization reports API errors" staging_auth_decision_case forbidden 1 no

# --- diagnostics failed-check parsing -------------------------------------------
diagnostics_before_login_case() (
  local mode="$1" out="${TMP}/diagnostics-${1}" calls="${TMP}/diagnostics-api-${1}"
  PLATFORM_URL=https://platform.example.test
  unset E2E_PLATFORM_API_TOKEN
  if [[ "${mode}" == authenticated ]]; then E2E_PLATFORM_API_TOKEN=test-only; fi
  kubectl() {
    if [[ "$*" == 'get configmap mcp-shared-config -n mcp-platform -o yaml' ]]; then
      printf 'collected after sessions\n'
    fi
    return 0
  }
  staging_api_curl() {
    [[ -n "${E2E_PLATFORM_API_TOKEN}" ]] || return 1
    printf 'called\n' >"${calls}"
    printf '{"sessions":[]}'
  }
  staging_collect_diagnostics "${out}"
  grep -q 'collected after sessions' "${out}/mcp-shared-config.yaml" || return 1
  if [[ "${mode}" == authenticated ]]; then
    [[ -f "${calls}" ]] && jq -e '.sessions == []' "${out}/sessions.json" >/dev/null
  else
    [[ ! -f "${calls}" ]] && jq -e '.skipped | contains("credentials unavailable")' "${out}/sessions.json" >/dev/null
  fi
)
expect_ok "diagnostics continue after setup fails before login" diagnostics_before_login_case missing
expect_ok "diagnostics collect sessions after login" diagnostics_before_login_case authenticated

# `kubectl logs deploy/<name>` returns ONE pod. A deployment with replicas (the
# operator runs two, one of them the standby) must have every replica collected,
# otherwise the leader's log is the one that goes missing.
replica_logs_case() (
  local mode="$1" out="${TMP}/replica-logs-${1}"
  kubectl() {
    case "$*" in
      *"get pods"*)
        if [[ "${mode}" == fallback ]]; then return 0; fi
        printf 'op-abc-1\top-abc\nop-abc-2\top-abc\nop-sidecar-xyz-1\top-sidecar-xyz\nother-q-1\tother-q\n'
        ;;
      *"logs pod/op-abc-1"*) printf 'standby replica log\n' ;;
      *"logs pod/op-abc-2"*) printf 'leader replica log\n' ;;
      *"logs pod/op-sidecar-xyz-1"*) printf 'WRONG sibling deployment\n' ;;
      *"logs pod/other-q-1"*) printf 'WRONG other deployment\n' ;;
      *"logs deploy/op"*) printf 'single pod fallback log\n' ;;
    esac
    return 0
  }
  staging_collect_deploy_logs mcp-runtime op 400 "${out}" || return 1
  if [[ "${mode}" == fallback ]]; then
    grep -q 'single pod fallback log' "${out}"
  else
    grep -q 'standby replica log' "${out}" && grep -q 'leader replica log' "${out}" && ! grep -q WRONG "${out}"
  fi
)
expect_ok "diagnostics collect every replica of a deployment" replica_logs_case replicas
expect_ok "diagnostics fall back to deployment logs when no pods match" replica_logs_case fallback

# Strict setup removes ClickHouse's plaintext port, so a bare `clickhouse-client`
# inside the pod gets "Connection refused (localhost:9000)". The staging probe
# must use the same TLS client config the init jobs use, and fall back to the
# plain client only where that config is absent.
clickhouse_probe_case() (
  local mode="$1" bin="${TMP}/ch-bin-${1}" cfg="${TMP}/ch-client-${1}.xml" out
  mkdir -p "${bin}"
  printf '#!/bin/sh\nprintf "%%s\\n" "$*"\n' >"${bin}/clickhouse-client"
  chmod +x "${bin}/clickhouse-client"
  if [[ "${mode}" == tls ]]; then : >"${cfg}"; fi
  kubectl() {
    # kubectl -n <ns> exec statefulset/clickhouse -- <command...>
    while [[ "$1" != "--" ]]; do shift; done
    shift
    PATH="${bin}:${PATH}" "$@"
  }
  STAGING_CLICKHOUSE_CLIENT_CONFIG="${cfg}"
  out="$(staging_clickhouse_query "SELECT 1")" || return 1
  if [[ "${mode}" == tls ]]; then
    [[ "${out}" == *"--config-file=${cfg}"* && "${out}" == *"--secure"* && "${out}" == *"--port=9440"* && "${out}" == *"--host=clickhouse"* && "${out}" == *"SELECT 1"* ]]
  else
    [[ "${out}" == "--query SELECT 1" ]]
  fi
)
expect_ok "clickhouse probe uses the TLS client config when present" clickhouse_probe_case tls
expect_ok "clickhouse probe falls back to the plain client without it" clickhouse_probe_case plain

printf '\033[30;42m SUCCESS \033[0m ok check — fine\n\033[30;101m  ERROR  \033[0m \033[91mplatform OIDC configuration — org mode\033[0m\n\033[30;101m         \033[0m continuation line\n  ERROR   MCPServer reconcile smoke — timed out\n' >"${TMP}/diag.log"
expect_eq "failed checks parsed" "$(staging_failed_checks "${TMP}/diag.log" | paste -sd'|' -)" \
  "MCPServer reconcile smoke|platform OIDC configuration"

# --- platform snapshot glue ----------------------------------------------------
# shellcheck source=test/e2e/lib/platform-snapshot.sh
source "${SCRIPT_DIR}/lib/platform-snapshot.sh"
snapshot_roundtrip_case() (
  local root="${TMP}/snap" backup_root
  backup_root="${root}/platform-runtime"
  mkdir -p "${root}"
  export KUBECONFIG="${root}/kubeconfig" MCP_TLS_BACKUP_DIR="${backup_root}" MCPRUNTIME_ORG_ROOT="${SCRIPT_DIR}/../.."
  : >"${KUBECONFIG}"
  kubectl() {
    case "$*" in
      *"get namespace kube-system"*) printf 'uid-1234' ;;
      *"config current-context"*) printf 'staging-ctx' ;;
    esac
  }
  # shellcheck source=hack/deploy/reference/lib/backup.sh
  source "${SCRIPT_DIR}/../../hack/deploy/reference/lib/backup.sh"
  unset MCP_EXPECTED_CLUSTER_UID MCP_KUBE_CONTEXT
  staging_snapshot_identity || return 1
  mcpruntime_org_backup_init_snapshot >/dev/null || return 1
  mcpruntime_org_backup_publish_latest platform >/dev/null || return 1
  grep -q '"clusterUID": "uid-1234"' "${MCP_TLS_SNAPSHOT_DIR}/cluster-identity.json" || return 1
  # A later run selects that snapshot for restore without the identity check.
  MCP_TLS_SNAPSHOT_DIR=""
  staging_snapshot_select_latest "${backup_root}" || return 1
  [[ -d "${MCP_TLS_SNAPSHOT_DIR}" && -f "${MCP_TLS_SNAPSHOT_DIR}/cluster-identity.json" && "${MCP_TLS_DRY_RUN}" == "0" ]]
)
expect_ok "staging snapshot records the VM cluster identity and restore selects latest" snapshot_roundtrip_case
snapshot_no_cluster_case() (
  kubectl() { return 1; }
  staging_snapshot_identity
)
expect_fail "staging snapshot refuses to run without a readable cluster identity" snapshot_no_cluster_case
snapshot_none_case() (
  staging_snapshot_select_latest "${TMP}/does-not-exist"
)
expect_fail "staging restore reports when no snapshot exists" snapshot_none_case

adapter_grant_convergence_case() (
  local scenario="$1" state="${TMP}/grant-probe-${1}" body="${TMP}/grant-probe-${1}.json"
  : >"${state}"
  STAGING_ADAPTER_POLICY_WAIT_SECONDS=30
  if [[ "${scenario}" == persistent ]]; then STAGING_ADAPTER_POLICY_WAIT_SECONDS=0; fi
  sleep() { SECONDS=$((SECONDS + 3)); }
  staging_adapter_capture_policy_status() { printf captured >>"${state}"; }
  staging_adapter_mcp_post() {
    printf call >>"${state}"
    case "${scenario}" in
      converges)
        if [[ "$(cat "${state}")" == call ]]; then
          printf '{"error":"no_matching_grant"}' >"$4"; printf 403
        else
          printf '{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"pong"}]}}' >"$4"; printf 200
        fi ;;
      persistent) printf '{"error":"no_matching_grant"}' >"$4"; printf 403 ;;
      identity) printf '{"error":"missing_identity"}' >"$4"; printf 401 ;;
      denied) printf '{"error":"tool_denied"}' >"$4"; printf 403 ;;
      malformed) printf '{"jsonrpc":"2.0","id":2,"result":{"isError":true,"content":[{"type":"text","text":"pong"}]}}' >"$4"; printf 200 ;;
      ambiguous) printf '{"jsonrpc":"2.0","id":2,"error":{"code":-1},"result":{"content":[{"type":"text","text":"pong"}]}}' >"$4"; printf 200 ;;
      wrong-id) printf '{"jsonrpc":"2.0","id":999,"result":{"content":[{"type":"text","text":"pong"}]}}' >"$4"; printf 200 ;;
    esac
  }
  local status=0
  staging_adapter_wait_granted_tool /certs https://mcp.e2e.invalid/demo/mcp "${body}" - || status=$?
  if [[ "${scenario}" == converges ]]; then
    [[ "${status}" == 0 && "$(cat "${state}")" == callcall ]]
  elif [[ "${scenario}" == persistent ]]; then
    [[ "${status}" != 0 && "$(cat "${state}")" == callcaptured ]]
  else
    [[ "${status}" != 0 && "$(cat "${state}")" == call ]]
  fi
)
expect_ok "adapter grant probe waits for grant publication" adapter_grant_convergence_case converges
expect_ok "persistent grant miss fails with active-policy diagnostics" adapter_grant_convergence_case persistent
expect_ok "adapter identity error fails without retry" adapter_grant_convergence_case identity
expect_ok "adapter explicit tool denial fails without retry" adapter_grant_convergence_case denied
expect_ok "HTTP200 MCP error is not accepted as a granted call" adapter_grant_convergence_case malformed
expect_ok "ambiguous JSON-RPC error and result fails granted probe" adapter_grant_convergence_case ambiguous
expect_ok "unrelated JSON-RPC ID fails granted probe" adapter_grant_convergence_case wrong-id

monitor_event_case() (
  local scenario="$1" mode=monitor input="${TMP}/monitor-${1}.json"
  MT_ACME_NS=team-test MT_ACME_SERVER=tools-test MT_GLOBEX_AGENT_ID=agent-test STAGING_MONITOR_SESSION=session-test
  jq -n '{events:[{trace_id:"0123456789abcdef0123456789abcdef",namespace:"team-test",server:"tools-test",agent_id:"agent-test",session_id:"session-test",tool_name:"add",decision:"allow",payload:{status:200,would_deny:true,would_deny_reason:"tool_denied"}}]}' >"${input}"
  case "${scenario}" in
    foreign-trace) jq '.events[0].trace_id="foreign"' "${input}" >"${input}.new"; mv "${input}.new" "${input}" ;;
    foreign-session) jq '.events[0].session_id="foreign"' "${input}" >"${input}.new"; mv "${input}.new" "${input}" ;;
    missing-shadow) jq 'del(.events[0].payload.would_deny)' "${input}" >"${input}.new"; mv "${input}.new" "${input}" ;;
    wrong-reason) jq '.events[0].payload.would_deny_reason="trust_denied"' "${input}" >"${input}.new"; mv "${input}.new" "${input}" ;;
    enforce|enforce-shadow)
      mode=enforce
      jq '.events[0].decision="deny" | .events[0].payload.status=403 | .events[0].payload.reason="tool_denied"' "${input}" >"${input}.new"; mv "${input}.new" "${input}"
      if [[ "${scenario}" == enforce ]]; then
        jq 'del(.events[0].payload.would_deny)' "${input}" >"${input}.new"; mv "${input}.new" "${input}"
      fi ;;
    encoded) jq '.events[0].payload |= tojson' "${input}" >"${input}.new"; mv "${input}.new" "${input}" ;;
  esac
  staging_monitor_event "${input}" 0123456789abcdef0123456789abcdef "${mode}" >/dev/null
)
expect_ok "monitor accepts exact trace and session would-deny audit" monitor_event_case monitor
expect_ok "monitor accepts JSON-encoded audit payload" monitor_event_case encoded
expect_ok "enforce accepts real denial audit" monitor_event_case enforce
expect_fail "monitor rejects foreign trace" monitor_event_case foreign-trace
expect_fail "monitor rejects foreign session" monitor_event_case foreign-session
expect_fail "monitor requires would-deny flag" monitor_event_case missing-shadow
expect_fail "monitor requires exact tool-denied reason" monitor_event_case wrong-reason
expect_fail "enforce rejects shadow-only audit" monitor_event_case enforce-shadow

monitor_ambiguous_rpc_case() (
  local dir="${TMP}/monitor-ambiguous-rpc"
  mkdir -p "${dir}"
  staging_monitor_post() {
    printf '{"jsonrpc":"2.0","id":307,"error":{"code":-1},"result":{"content":[{"type":"text","text":"12"}]}}' >"$1/response.json"
    printf 200
  }
  staging_monitor_expect_call "${dir}" /certs mcp-test monitor "${dir}/evidence.json"
)
expect_fail "monitor rejects ambiguous JSON-RPC error with forged successful result" monitor_ambiguous_rpc_case

monitor_api_profile_case() (
  STAGING_MT_CONFIG_DIR="${TMP}/monitor-config" PLATFORM_URL=https://platform.e2e.invalid BIN=monitor_fake_cli
  export KUBECONFIG=/must-not-use MCP_PLATFORM_API_TOKEN=ambient-secret
  monitor_fake_cli() {
    [[ -z "${KUBECONFIG}" && -z "${MCP_PLATFORM_API_TOKEN}" && "${MCP_RUNTIME_CONFIG_DIR}" == "${STAGING_MT_CONFIG_DIR}" &&
      "${MCP_PLATFORM_API_PROFILE}" == fixture-owner && "$*" == 'access grant get fixture --namespace fixture-team' ]]
  }
  staging_monitor_cli fixture-owner access grant get fixture --namespace fixture-team
)
expect_ok "monitor grant management uses isolated supported API CLI profile" monitor_api_profile_case

# The CLI prints sessions in the API's snake_case form. A reader of the earlier
# camelCase name fails the stage after every assertion has already passed.
monitor_session_user_case() (
  [[ "$(staging_monitor_session_user '{"name":"s","subject":{"human_id":"11111111-2222-3333-4444-555555555555","agent_id":"agt_1"}}')" == 11111111-2222-3333-4444-555555555555 ]] &&
    ! staging_monitor_session_user '{"name":"s","subject":{"agent_id":"agt_1"}}' >/dev/null 2>&1
)
expect_ok "monitor stage reads the session user from the API's snake_case subject" monitor_session_user_case

deactivation_acceptance_case() (
  local scenario="$1" flag="${TMP}/deactivated-${1}"
  WORK_DIR="${TMP}/deactivation-${1}" STAGING_ARTIFACT_DIR="${TMP}/deactivation-${1}/artifacts"
  STAGING_MT_RUN_ID=test STAGING_MT_CONFIG_DIR="${WORK_DIR}/config" PLATFORM_URL=https://platform.e2e.invalid
  STAGING_MONITOR_USER_ID=11111111-2222-3333-4444-555555555555 STAGING_MONITOR_CREDENTIAL_DIR=/certs STAGING_MONITOR_MCP_SESSION=mcp-test
  mkdir -p "${WORK_DIR}/grant-monitor" "${STAGING_ARTIFACT_DIR}/grant-monitor" "${STAGING_MT_CONFIG_DIR}"
  printf '{"accounts":{"globex-user-test":{"token":"test-token"}}}' >"${STAGING_MT_CONFIG_DIR}/config.json"
  printf session-test >"${WORK_DIR}/grant-monitor/sessions"
  staging_stage_status() { printf passed; }
  staging_mt_read_agents() { return 0; }
  sleep() { SECONDS=$((SECONDS + 10)); }
  staging_http_code() {
    if [[ "${*: -1}" != "${PLATFORM_URL}/api/v1/auth/me" || "${scenario}" == unknown-route ]]; then printf 404
    elif [[ "${scenario}" == live-token ]]; then printf 200
    else printf 401; fi
  }
  staging_monitor_post() {
    if [[ ! -f "${flag}" ]]; then
      printf '{"jsonrpc":"2.0","id":536,"result":{"content":[{"type":"text","text":"12"}]}}' >"$1/response.json"; printf 200
    else
      if [[ "${scenario}" == wrong-denial ]]; then printf '{"error":"tool_denied"}' >"$1/response.json"; else printf '{"error":"session_revoked"}' >"$1/response.json"; fi
      printf 403
    fi
  }
  staging_monitor_cli() {
    if [[ "$*" == *'--help'* || "$*" == *'access session delete'* ]]; then return 0; fi
    local already=false count=1
    if [[ -f "${flag}" ]]; then already=true count=0; fi
    : >"${flag}"
    jq -n --arg id "${STAGING_MONITOR_USER_ID}" --argjson already "${already}" --argjson count "${count}" \
      '{user_id:$id,status:"deactivated",already_deactivated:$already,revoked_sessions:$count,revoked_api_keys:0,revoked_registry_credentials:0,revoked_refresh_tokens:0,removed_memberships:0}'
  }
  staging_check_account_deactivation
)
expect_ok "deactivation verifies saved token, existing session and idempotent CLI cleanup" deactivation_acceptance_case revoked
expect_fail "deactivation cannot pass on unrelated tool denial" deactivation_acceptance_case wrong-denial
expect_fail "deactivation cannot pass while saved token remains valid" deactivation_acceptance_case live-token
expect_fail "deactivation cannot mistake an unknown token-probe route for revocation" deactivation_acceptance_case unknown-route

expect_ok "workspace browser private fixture boundary" python3 "${SCRIPT_DIR}/workspace_browser_fixture_test.py"
expect_ok "workspace browser menu check ignores server lists started before the click" node --test "${SCRIPT_DIR}/workspace_browser_menu_test.cjs"
expect_ok "workspace browser isolates Google SDK and rejects credential-bearing assets" node --test "${SCRIPT_DIR}/workspace_browser_network_test.cjs"
workspace_browser_transport_case() (
  ROOT_DIR="${SCRIPT_DIR}/../.." WORK_DIR="${TMP}/workspace-browser" STAGING_ARTIFACT_DIR="${TMP}/browser-artifacts"
  STAGING_MT_CONFIG_DIR="${TMP}/browser-config" STAGING_MT_RUN_ID=test
  PLATFORM_URL=https://platform.e2e.mcpruntime.org E2E_RUN_MULTITENANCY=1
  MCP_PLATFORM_ADMIN_EMAIL=admin@example.test MCP_PLATFORM_ADMIN_PASSWORD=private-admin-password
  WORKSPACE_BROWSER_CANDIDATE='actual-checkout-sha'
  export STAGING_MT_CONFIG_DIR STAGING_MT_RUN_ID PLATFORM_URL MCP_PLATFORM_ADMIN_EMAIL MCP_PLATFORM_ADMIN_PASSWORD WORKSPACE_BROWSER_CANDIDATE
  mkdir -p "${STAGING_MT_CONFIG_DIR}"
  printf '{"acme":"private-owner-password","globex":"private-member-password"}' >"${STAGING_MT_CONFIG_DIR}/demo-credentials-test.json"
  docker() {
    [[ " $* " == *' --interactive '* && "$*" == *'--cap-drop ALL'* && "$*" == *'dst=/repo,readonly'* && "$*" != *'private-'* ]] || return 1
    python3 -c 'import json, sys; value=json.load(sys.stdin); assert value["roles"]["owner"]["password"] == "private-owner-password"; assert value["roles"]["member"]["password"] == "private-member-password"; assert value["roles"]["admin"]["password"] == "private-admin-password"'
  }
  staging_check_workspace_browser
)
expect_ok "workspace browser passes private JSON on stdin with no credential arguments" workspace_browser_transport_case
workspace_browser_skip_case() (
  E2E_RUN_MULTITENANCY=false
  STAGING_ARTIFACT_DIR="${TMP}/browser-skip"
  mkdir -p "${STAGING_ARTIFACT_DIR}/stages"
  local status=0
  staging_check_workspace_browser || status=$?
  [[ "${status}" == "${STAGING_SKIP_RC}" ]]
)
expect_ok "workspace browser explicitly skips absent role fixtures" workspace_browser_skip_case

# --- VM hygiene: stale k3s shims and the disk guard -------------------------
STAGING_LOG_PREFIX='staging-test'
shim_fixture_table() {
  cat <<'TABLE'
  101 /var/lib/rancher/k3s/data/abc/bin/containerd-shim-runc-v2 -namespace k8s.io -id aaa -address /run/k3s/containerd/containerd.sock
  202 /usr/bin/containerd-shim-runc-v2 -namespace moby -id slashdocs -address /run/containerd/containerd.sock
  303 /usr/bin/containerd-shim-runc-v2 -namespace k8s.io -id other -address /run/containerd/containerd.sock
  404 /usr/local/bin/k3s server
TABLE
}
shim_selection_case() (
  staging_process_table() { shim_fixture_table; }
  [[ "$(staging_k3s_shim_pids | tr '\n' ' ')" == '101 ' ]]
)
expect_ok "stale shim selection matches only the k3s k8s.io shim, never moby/docker or a k3s server" shim_selection_case
shim_selfmatch_case() (
  # The filter itself and the shell that runs it carry the marker strings in
  # their own arguments; they must never be selected as shims.
  staging_process_table() {
    shim_fixture_table
    echo "  505 awk index(\$0, \"containerd-shim\") && index(\$0, \"-namespace k8s.io\") && index(\$0, \"-address /run/k3s/\") { print \$1 }"
    echo "  506 bash -c pgrep containerd-shim -namespace k8s.io -address /run/k3s/ | grep"
  }
  [[ "$(staging_k3s_shim_pids | tr '\n' ' ')" == '101 ' ]]
)
expect_ok "shim selection ignores the filter process and shells that merely mention the markers" shim_selfmatch_case
shim_live_process_table_case() (
  # Real ps, no fixture: with no k3s shim on this machine nothing may match,
  # including the awk that does the matching.
  [[ -z "$(staging_k3s_shim_pids | tr -d ' \n')" ]]
)
expect_ok "shim selection against the real process table never matches its own awk" shim_live_process_table_case
shim_kill_case() (
  STAGING_SHIM_WAIT=0
  local alive=" 101 202 303 404 " signals="${TMP}/signals"
  : >"${signals}"
  staging_process_table() { local pid; for pid in ${alive}; do grep -E "^ *${pid} " <(shim_fixture_table); done; }
  staging_signal_pid() { echo "$1 $2" >>"${signals}"; [[ "$1" == KILL ]] && alive="${alive/ $2 / }"; return 0; }
  staging_kill_stale_k3s_shims
  [[ "$(cat "${signals}")" == $'TERM 101\nKILL 101' ]]
)
expect_ok "stale shim kill escalates TERM then KILL on the k3s shim only" shim_kill_case
shim_survivor_case() (
  STAGING_SHIM_WAIT=0
  staging_process_table() { shim_fixture_table; }
  staging_signal_pid() { return 0; }
  staging_kill_stale_k3s_shims
)
expect_fail "a k3s shim that survives SIGKILL fails the cleanup" shim_survivor_case
unmount_case() (
  STAGING_MOUNTS_FILE="${TMP}/mounts"
  cat >"${STAGING_MOUNTS_FILE}" <<'MOUNTS'
overlay /var/lib/docker/overlay2/x/merged overlay rw 0 0
shm /run/k3s/containerd/io.containerd.grpc.v1.cri/sandboxes/a/shm tmpfs rw 0 0
tmpfs /var/lib/kubelet/pods/p/volumes/kubernetes.io~secret/s tmpfs rw 0 0
tmpfs /var/lib/kubelet tmpfs rw 0 0
/dev/sda1 /var/lib/rancher/k3s-other ext4 rw 0 0
MOUNTS
  : >"${TMP}/umounted"
  staging_umount() { echo "$1" >>"${TMP}/umounted"; }
  staging_unmount_k3s_mounts
  [[ "$(cat "${TMP}/umounted")" == $'/var/lib/kubelet/pods/p/volumes/kubernetes.io~secret/s\n/var/lib/kubelet\n/run/k3s/containerd/io.containerd.grpc.v1.cri/sandboxes/a/shm' ]]
)
expect_ok "k3s mounts are unmounted deepest first and docker mounts are left alone" unmount_case
clean_killall_case() (
  STAGING_SHIM_WAIT=0 STAGING_MOUNTS_FILE=/dev/null
  printf '#!/bin/sh\necho ran >"%s/killall-ran"\n' "${TMP}" >"${TMP}/killall.sh"
  chmod +x "${TMP}/killall.sh"
  STAGING_K3S_KILLALL="${TMP}/killall.sh"
  staging_process_table() { :; }
  staging_clean_k3s_leftovers
  [[ -f "${TMP}/killall-ran" ]]
)
expect_ok "leftover cleanup calls the supported k3s-killall.sh when present" clean_killall_case
disk_fixture() {
  # path -> "<avail KiB> <used%> <mountpoint>"
  case "$1" in
    /var/lib/rancher/k3s | /var/lib/docker | /var/tmp) echo "${DISK_FIXTURE_ROOT}" ;;
  esac
}
disk_short_case() (
  WORK_DIR=/var/tmp/mcp-runtime-e2e-x
  staging_df_line() { disk_fixture "$1"; }
  DISK_FIXTURE_ROOT="$1"
  staging_disk_short
)
expect_fail "disk check flags 11 GiB free / 86% used" disk_short_case "11534336 86 /"
expect_fail "disk check flags low free space despite low percentage" disk_short_case "10485760 40 /"
expect_ok "disk check passes with ample space" disk_short_case "41943040 50 /"
disk_guard_case() (
  WORK_DIR=/var/tmp/mcp-runtime-e2e-x
  local state="${TMP}/disk-state" pruned="${TMP}/pruned"
  echo low >"${state}"; rm -f "${pruned}"
  staging_df_line() { if [[ "$(cat "${state}")" == low ]]; then echo "11534336 86 /"; else echo "41943040 50 /"; fi; }
  staging_prune_suite_garbage() { echo pruned >"${pruned}"; [[ "${DISK_GUARD_PRUNE_HELPS}" == 1 ]] && echo ok >"${state}"; return 0; }
  staging_disk_guard
)
disk_guard_recovers() { DISK_GUARD_PRUNE_HELPS=1 disk_guard_case; }
disk_guard_stuck() { DISK_GUARD_PRUNE_HELPS=0 disk_guard_case; }
expect_ok "disk guard prunes then proceeds once space is recovered" disk_guard_recovers
expect_fail "disk guard fails fast when pruning does not free enough" disk_guard_stuck

# Setup timing: the filter must leave setup's output byte-for-byte intact, must
# not mask setup's exit status, and must attribute elapsed time to the step or
# image that was running. The clock is a counter file, one tick per reading.
setup_timer_fixture() {
  printf '\033[1;95mStep 5: Publish runtime images\033[0m\n'
  printf '\033[96mBuilding operator image\033[0m\n'
  printf '\033[96m[image] cache hit operator 6d153cfcdb674a88\033[0m\n'
  printf '\033[96mBuilding gateway proxy image\033[0m\n'
  printf '\033[1;95mStep 5a: Publish analytics images\033[0m\n'
  printf '\033[96mBuilding analytics ingest image: registry.e2e.example/mcp-ingest:latest\033[0m\n'
  printf 'trailing line without a newline'
}
setup_timer_case() (
  echo 100 >"${TMP}/clock"
  staging_now() {
    local now
    now="$(cat "${TMP}/clock")"
    echo "$((now + 7))" >"${TMP}/clock"
    printf '%s' "${now}"
  }
  setup_timer_fixture | staging_setup_phase_timer "${TMP}/setup-timing.tsv" >"${TMP}/timer-out"
)
expect_ok "setup timer runs over setup output" setup_timer_case
expect_eq "setup timer passes setup output through unchanged" \
  "$(grep -v 'setup timing:' "${TMP}/timer-out")" "$(setup_timer_fixture)"
expect_eq "setup timer attributes elapsed time to each step and image" \
  "$(cat "${TMP}/setup-timing.tsv")" \
  "$(printf '%s\t%s\n' 'Step 5: Publish runtime images' 7 'Building operator image' 7 'Building gateway proxy image' 7 'Step 5a: Publish analytics images' 7 'Building analytics ingest image' 7)"
expect_eq "setup timer logs one line per finished phase" \
  "$(grep -c '] setup timing: .* took 7s$' "${TMP}/timer-out")" "5"
setup_timer_status_case() (
  set -o pipefail
  (setup_timer_fixture; exit 3) | staging_setup_phase_timer "${TMP}/setup-timing-status.tsv" >/dev/null
)
setup_timer_status=0
setup_timer_status_case || setup_timer_status=$?
expect_eq "setup timer does not mask a failed setup" "${setup_timer_status}" "3"
setup_timer_unwritable_case() (
  set -o pipefail
  setup_timer_fixture | staging_setup_phase_timer "${TMP}/missing-dir/setup-timing.tsv" >"${TMP}/timer-unwritable-out" 2>/dev/null
)
expect_ok "setup timer survives an unwritable timing file" setup_timer_unwritable_case
expect_eq "setup timer still passes output through without a timing file" \
  "$(grep -v 'setup timing:' "${TMP}/timer-unwritable-out")" "$(setup_timer_fixture)"

# Diagnostics timing: the three post-setup commands are silent while they run,
# so the stage must say how long each one took without changing its verdict.
diagnostics_timing_case() (
  STAGING_ARTIFACT_DIR="${TMP}/diag-artifacts"
  mkdir -p "${STAGING_ARTIFACT_DIR}"
  BIN=diagnostics_fixture_cli
  diagnostics_fixture_cli() { echo "ran: $*"; [[ "$*" != "${DIAG_FAILING_COMMAND:-none}" ]]; }
  staging_check_diagnostics
)
expect_ok "diagnostics stage passes with healthy commands" diagnostics_timing_case
expect_eq "diagnostics stage reports per-command timing" \
  "$(grep -c 'timing: cluster diagnostics=[0-9]*s cluster doctor=[0-9]*s cluster status=[0-9]*s' "${TMP}/out")" "1"
diagnostics_status_fails() { DIAG_FAILING_COMMAND='cluster status' diagnostics_timing_case; }
expect_fail "diagnostics stage still fails when cluster status fails" diagnostics_status_fails

# --- server route lookup: per-server objects or the central route ---------------
# With the operator's MCP_CENTRAL_GATEWAY setting on, a server has no route
# objects in its own namespace: its route is one labelled IngressRoute in the
# platform namespace. CENTRAL_ROUTE_UID is the UID label of that route (empty:
# no central route); the live MCPServer always has UID uid-new.
central_route_kubectl() {
  printf '%s\n' "$*" >>"${TMP}/route-calls"
  case "$*" in
    *'get deploy mcp-runtime-operator-controller-manager'*MCP_CENTRAL_GATEWAY*) printf '%s' "${CENTRAL_SETTING:-}" ;;
    *'-n mcp-platform get ingressroutes.traefik.io -l mcpruntime.org/central-route=true,mcpruntime.org/server-name=demo,mcpruntime.org/server-namespace=team-a '*)
      if [[ -n "${CENTRAL_ROUTE_UID:-}" ]]; then printf 'mcp-route-team-a-demo-0a1b2c3d|%s\n' "${CENTRAL_ROUTE_UID}"; fi ;;
    *'-n team-a get mcpserver demo -o jsonpath={.metadata.uid}') printf 'uid-new' ;;
    *'-n mcp-platform get ingressroute.traefik.io mcp-route-team-a-demo-0a1b2c3d -o json') printf '{"route":"central"}' ;;
    *'-n team-a get ingressroute.traefik.io demo -o json')
      [[ "${DIRECT_ROUTE:-1}" == 1 ]] || return 1
      printf '{"route":"direct"}' ;;
    *'-n mcp-platform get middlewares.traefik.io/mcp-central-spiffe-identity'* | *'-n mcp-platform get serverstransports.traefik.io/mcp-central-gateway'*)
      [[ "${CENTRAL_SHARED:-1}" == 1 ]] ;;
    *'CentralRouteReady'*) printf '%s' "${CENTRAL_READY:-True}" ;;
    *'-n team-a get ingressroutes.traefik.io/demo'* | *'-n team-a get serverstransports.traefik.io/demo-gateway'*) [[ "${DIRECT_ROUTE:-1}" == 1 ]] ;;
    *'get secret/demo-mtls-ca'* | *'get secret/demo-traefik-client-mtls'*) printf 'Y2VydA==' ;;
    *'get tlsoption.traefik.io default'*) printf 'VerifyClientCertIfGiven' ;;
    *'get mcpserver demo -o jsonpath={.status.phase}') printf 'Ready' ;;
    *'get mcpserver demo -o jsonpath={.status.ingressReady}') printf 'true' ;;
  esac
}
central_route_case() (
  local want_status="$1" want_output="$2" status=0 output
  shift 2
  : >"${TMP}/route-calls"
  kubectl() { central_route_kubectl "$@"; }
  sleep() { :; }
  SECONDS=0
  # The wait helpers poll against SECONDS; let a failing case reach its deadline.
  if [[ "${1}" == staging_adapter_wait_route && "${want_status}" != 0 ]]; then sleep() { SECONDS=$((SECONDS + 200)); }; fi
  output="$("$@" 2>"${TMP}/route-stderr")" || status=$?
  [[ "${status}" == "${want_status}" ]] || { echo "status ${status}, want ${want_status}; stderr: $(cat "${TMP}/route-stderr")"; return 1; }
  [[ -z "${want_output}" || "${output}" == "${want_output}" ]] || { echo "output '${output}', want '${want_output}'"; return 1; }
)
expect_ok "server route lookup falls back to the per-server IngressRoute" \
  central_route_case 0 '{"route":"direct"}' staging_server_route_json team-a demo
central_route_same_uid() { CENTRAL_ROUTE_UID=uid-new central_route_case 0 '{"route":"central"}' staging_server_route_json team-a demo; }
central_route_other_uid() { CENTRAL_ROUTE_UID=uid-old central_route_case 1 '' staging_server_route_json team-a demo; }
central_route_other_uid_message() {
  CENTRAL_ROUTE_UID=uid-old central_route_case 2 '' staging_central_route team-a demo &&
    grep -q 'uid-old' "${TMP}/route-stderr" && grep -q 'uid-new' "${TMP}/route-stderr"
}
central_route_name() { CENTRAL_ROUTE_UID=uid-new central_route_case 0 mcp-route-team-a-demo-0a1b2c3d staging_central_route team-a demo; }
expect_ok "server route lookup reads the central route of the same server UID" central_route_same_uid
expect_ok "central route lookup prints the route name" central_route_name
expect_ok "server route lookup refuses a central route left by another server UID" central_route_other_uid
expect_ok "central route UID mismatch names both UIDs" central_route_other_uid_message
expect_ok "central route lookup reports no route when none is labelled" central_route_case 1 '' staging_central_route team-a demo

adapter_wait_direct() {
  central_route_case 0 '' staging_adapter_wait_route team-a demo mcp-platform &&
    grep -q 'certificate/demo-traefik-client-mtls' "${TMP}/route-calls" &&
    grep -q 'get ingressroutes.traefik.io/demo' "${TMP}/route-calls" &&
    ! grep -q 'central-route=true' "${TMP}/route-calls"
}
adapter_wait_central() {
  CENTRAL_SETTING=true CENTRAL_ROUTE_UID=uid-new DIRECT_ROUTE=0 central_route_case 0 '' staging_adapter_wait_route team-a demo mcp-platform &&
    grep -q 'central-route=true' "${TMP}/route-calls" &&
    grep -q 'certificate/demo-gateway-mtls' "${TMP}/route-calls" &&
    ! grep -q 'demo-traefik-client-mtls' "${TMP}/route-calls" &&
    ! grep -q 'ingressroutes.traefik.io/demo' "${TMP}/route-calls"
}
adapter_wait_central_stale_uid() {
  CENTRAL_SETTING=true CENTRAL_ROUTE_UID=uid-old DIRECT_ROUTE=0 central_route_case 1 '' staging_adapter_wait_route team-a demo mcp-platform &&
    grep -q 'uid-old' "${TMP}/route-stderr"
}
adapter_wait_central_missing_shared() {
  CENTRAL_SETTING=true CENTRAL_ROUTE_UID=uid-new CENTRAL_SHARED=0 central_route_case 1 '' staging_adapter_wait_route team-a demo mcp-platform
}
adapter_wait_central_not_ready() {
  CENTRAL_SETTING=true CENTRAL_ROUTE_UID=uid-new CENTRAL_READY=False central_route_case 1 '' staging_adapter_wait_route team-a demo mcp-platform
}
adapter_wait_direct_missing() { DIRECT_ROUTE=0 central_route_case 1 '' staging_adapter_wait_route team-a demo mcp-platform; }
expect_ok "adapter route wait keeps the per-server objects with the central gateway off" adapter_wait_direct
expect_ok "adapter route wait accepts the central route with the central gateway on" adapter_wait_central
expect_ok "adapter route wait refuses a central route of another server UID" adapter_wait_central_stale_uid
expect_ok "adapter route wait needs the shared central middleware and transport" adapter_wait_central_missing_shared
expect_ok "adapter route wait needs CentralRouteReady" adapter_wait_central_not_ready
expect_ok "adapter route wait still fails without a per-server route when the central gateway is off" adapter_wait_direct_missing

if [[ "${FAILURES}" -ne 0 ]]; then
  echo "${FAILURES} staging lib test(s) failed" >&2
  exit 1
fi
echo "all staging lib tests passed"
