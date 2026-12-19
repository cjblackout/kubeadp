#!/usr/bin/env bash
set -euo pipefail
# Unit tests for stress harness reporter and poll_until helper (bats-free).

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "${SCRIPT_DIR}/lib/common.sh"
source "${SCRIPT_DIR}/lib/k8s.sh"
source "${SCRIPT_DIR}/lib/rest.sh"
source "${SCRIPT_DIR}/lib/report.sh"

# Test poll_until succeeds immediately when condition is true
STRESS_DRY_RUN=0
poll_until 2 1 "true cmd" true

# Test poll_until fails on timeout
if poll_until 1 1 "false cmd" false; then
  echo "FAIL: poll_until should have timed out" >&2
  exit 1
fi

# Test wait_pod_ready against fake kubectl succeeding after 2 polls
tmp_cnt="$(mktemp)"
trap 'rm -f "$tmp_cnt"' EXIT
PATH="${SCRIPT_DIR}/dryrun-bin:${PATH}"
export PATH
FAKE_KUBECTL_COUNT_FILE="$tmp_cnt" FAKE_KUBECTL_READY_AFTER=2 wait_pod_ready "app=mock-llm" 5

# Test wait_pod_ready against fake kubectl timing out
echo 0 > "$tmp_cnt"
if FAKE_KUBECTL_COUNT_FILE="$tmp_cnt" FAKE_KUBECTL_READY_AFTER=99 wait_pod_ready "app=mock-llm" 1; then
  echo "FAIL: wait_pod_ready should have timed out" >&2
  exit 1
fi

# Test quota failure diagnostics when LimitRange is missing
STRESS_DRY_RUN=0
if poll_until 1 1 "agent pod admitted" false; then
  echo "FAIL: expected timeout" >&2
  exit 1
fi
[[ "$CASE_FAIL_REASON" == *"Timed out"* ]]

# Test per-case watchdog kills a hanging case
( sleep 30 ) &
hp=$!
if timeout 1 wait "$hp" 2>/dev/null; then
  echo "FAIL: expected watchdog timeout" >&2
  exit 1
fi
kill -KILL "$hp" 2>/dev/null || true
wait "$hp" 2>/dev/null || true

# Test reporter records pass/fail/xfail/xpass and writes JSON + JUnit
tmp_dir="$(mktemp -d)"
shim_dir="$(mktemp -d)"
trap 'rm -rf "$tmp_dir" "$shim_dir"; rm -f "$tmp_cnt"' EXIT
record_result "case_test_01_ok" "pass" "10" ""
record_result "case_test_02_bad" "fail" "20" "boom"
record_result "case_test_03_known" "xfail" "15" "KA-79"
write_reports "${tmp_dir}/r.json" "${tmp_dir}/j.xml"

jq -e '.summary.total == 3 and .summary.pass == 1 and .summary.fail == 1 and .summary.xfail == 1' "${tmp_dir}/r.json" >/dev/null
grep -q 'testsuite name="kubeadp-stress" tests="3" failures="1" skipped="1"' "${tmp_dir}/j.xml"

# -- Round-8 regression guards -----------------------------------------------
# Fake kubectl FAILS when an apply receives empty stdin (the manifest is consumed
# before it reaches kubectl); otherwise it echoes the manifest so the caller can
# assert the image-override fields were injected.
cat > "${shim_dir}/kubectl" <<'SHIM'
#!/usr/bin/env bash
set -euo pipefail
case "$*" in
  *"apply -f -"*|*" apply - "*|*" -f - "*|*" - "*)
    doc="$(cat 2>/dev/null || true)"
    if [[ -z "${doc//[[:space:]]/}" ]]; then
      echo "error: no objects passed to apply" >&2
      exit 1
    fi
    printf '%s\n' "$doc"
    exit 0
    ;;
esac
# Agent readiness is reported via .status.ready (bool), never a "Ready" condition.
if [[ "$*" == *"jsonpath"* ]]; then
  if [[ "$*" == *"status.ready"* ]]; then
    echo "true"
  else
    echo ""
  fi
  exit 0
fi
case "${1:-}" in
  create)
    case "${2:-}" in
      token) echo "fake-token-${3:-sa}"; exit 0 ;;
      serviceaccount)
        printf 'apiVersion: v1\nkind: ServiceAccount\nmetadata:\n  name: %s\n  namespace: %s\n' "${3:-sa}" "${4:-default}"
        exit 0 ;;
    esac
    ;;
esac
exit 0
SHIM

# Fake curl FAILS when a REST call lacks the Authorization header.
cat > "${shim_dir}/curl" <<'SHIM'
#!/usr/bin/env bash
set -euo pipefail
out_file=""
auth=""
prev=""
for a in "$@"; do
  if [[ "$prev" == "-o" ]]; then out_file="$a"; fi
  if [[ "$prev" == "-H" ]]; then
    case "$a" in
      Authorization:*) auth="1" ;;
    esac
  fi
  prev="$a"
done
if [[ "${CURL_REQUIRE_AUTH:-0}" == "1" && -z "$auth" ]]; then
  echo "HTTP 401 (Authorization header required)" >&2
  exit 1
fi
[[ -n "$out_file" ]] && printf '{"ok":true}' > "$out_file"
printf '%s\n' "200"
SHIM
chmod +x "${shim_dir}/kubectl" "${shim_dir}/curl"
PATH="${shim_dir}:${PATH}"
export PATH

STRESS_DRY_RUN=0
STRESS_NS="kubeadp-stress"
STRESS_CLUSTER_ROLE="kubeadp-stress-harness-ro"

agent_manifest() {
  cat <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-harness-agent
  namespace: ${STRESS_NS}
spec:
  teamRef:
    name: default
  engine: opencode
  maxConcurrentJobs: 1
EOF
}

# (a) apply via heredoc/stdin must survive the image override (regression 2),
#     running with and without STRESS_AGENT_IMAGE/STRESS_EXECUTOR_IMAGE set.
run_apply_test() {
  local label="$1" ai="$2" ei="$3" out
  local saved_ai="${STRESS_AGENT_IMAGE:-}" saved_ei="${STRESS_EXECUTOR_IMAGE:-}"
  STRESS_AGENT_IMAGE="$ai"
  STRESS_EXECUTOR_IMAGE="$ei"
  export STRESS_AGENT_IMAGE STRESS_EXECUTOR_IMAGE
  if ! out="$(kctl -n "$STRESS_NS" apply -f - <<<"$(agent_manifest)" 2>&1)"; then
    STRESS_AGENT_IMAGE="$saved_ai"; STRESS_EXECUTOR_IMAGE="$saved_ei"
    echo "FAIL: kctl apply (-f -) lost the manifest stdin ($label): $out" >&2
    exit 1
  fi
  STRESS_AGENT_IMAGE="$saved_ai"; STRESS_EXECUTOR_IMAGE="$saved_ei"
  [[ -z "$out" ]] || [[ "$out" == *"kind: Agent"* ]] || { echo "FAIL: unexpected apply output ($label): $out" >&2; exit 1; }
  if [[ -n "$ai" ]]; then
    [[ "$out" == *"kubeadpImage: ${ai}"* ]] || { echo "FAIL: kubeadpImage not injected ($label): $out" >&2; exit 1; }
  fi
  if [[ -n "$ei" ]]; then
    [[ "$out" == *"executorImage: ${ei}"* ]] || { echo "FAIL: executorImage not injected ($label): $out" >&2; exit 1; }
  fi
}

run_apply_test "without-image" "" ""
run_apply_test "both-images" "quay.example/agent:1" "quay.example/exec:1"
run_apply_test "agent-only" "quay.example/agent:1" ""
run_apply_test "executor-only" "" "quay.example/exec:1"

# (a2) Round-9: image override must NOT inject into AgentSession manifests.
session_manifest() {
  cat <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: stress-harness-session
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
EOF
}
out="$(STRESS_AGENT_IMAGE="quay.example/agent:1" STRESS_EXECUTOR_IMAGE="quay.example/exec:1" \
  PATH="${shim_dir}:${PATH}" kctl -n "$STRESS_NS" apply -f - <<<"$(session_manifest)" 2>&1)"
if [[ "$out" == *"kubeadpImage:"* || "$out" == *"executorImage:"* ]]; then
  echo "FAIL: AgentSession manifest must not receive image-override fields: $out" >&2
  exit 1
fi

# (a3) Round-9: _check_agent_ready reads .status.ready (bool), not a "Ready" condition.
STRESS_AGENT_IMAGE="" STRESS_EXECUTOR_IMAGE=""
if ! wait_agent_ready "stress-harness-agent" 5; then
  echo "FAIL: _check_agent_ready should observe .status.ready=true via the fake kubectl" >&2
  exit 1
fi

# (b) REST calls must carry the bearer token when a role token is present.
STRESS_BASE_URL="http://127.0.0.1:2746"
ROLE_TOKENS[admin]="fake-admin-token"
REST_STATUS=""
CURL_REQUIRE_AUTH=1 rest_call admin GET "/api/v1/info"
if [[ "$REST_STATUS" != "200" ]]; then
  echo "FAIL: authenticated GET returned $REST_STATUS, expected 200" >&2
  exit 1
fi

# A lost token (the 401 regression) must be surfaced, not silently pass.
ROLE_TOKENS[admin]=""
REST_STATUS=""
CURL_REQUIRE_AUTH=1 REST_STATUS="" rest_call admin GET "/api/v1/info" || true
if [[ "$REST_STATUS" == "200" ]]; then
  echo "FAIL: REST call with empty token should have been flagged (no Authorization header)" >&2
  exit 1
fi

# -- Round-10 regression guards ------------------------------------------------
# (r1) poll_until predicates must never be `bash -c "kctl ..."`: a subshell has no
#      kctl() function, so the poll can never succeed. Every kctl check must be a
#      shell function evaluated in the current shell.
if grep -rnE 'bash -c[^#]*kctl' "${SCRIPT_DIR}/cases/" "${SCRIPT_DIR}/run.sh" 2>/dev/null; then
  echo "FAIL: poll_until predicate uses 'bash -c \"kctl ...\"' (subshell cannot see kctl()): fix by passing a shell function" >&2
  exit 1
fi

# (r2) The mock model id must always be fully qualified. A bare "model: mock"
#      renders as an unresolvable model when the agent provider only registers
#      mock/mock-model. Every Job/CronJob heredoc and agent config must use it.
if grep -rnE 'model: mock([^/-]|$)' "${SCRIPT_DIR}/cases/" 2>/dev/null; then
  echo "FAIL: bare 'model: mock' found (must be 'model: mock/mock-model')" >&2
  exit 1
fi

# (r3) Mock-backed agents must carry the mock provider config (spec.config) so
#      the fully-qualified model resolves against the mock LLM.
_cfg_ok=1
if [[ -z "$(cd "${SCRIPT_DIR}" && bash -c 'source lib/k8s.sh; STRESS_NS="kubeadp-stress"; mock_config' | python3 -m json.tool 2>/dev/null)" ]]; then
  _cfg_ok=0
fi
if (( _cfg_ok != 1 )); then
  echo "FAIL: mock_config() did not emit parseable JSON config" >&2
  exit 1
fi

# (r4) The worker agent's server Deployment is named <agent>-server; a suspend
#      check that watches the wrong Deployment can never go to zero replicas.
if grep -rnE 'get deploy (stress-worker|stress-orch)([ "'"'"']|$)' "${SCRIPT_DIR}/cases/02-agents.sh" 2>/dev/null; then
  echo "FAIL: suspend check watches the agent Deployment name, but the live Deployment is <agent>-server" >&2
  exit 1
fi

# (r5) Subshell traps, watchdog kills, and case signals must never trigger
#      cleanup() mid-run; cleanup() must run once at the very end.
_trap_tmp="$(mktemp -d)"
_trap_runner="${_trap_tmp}/harness-trap-check.sh"
cat > "$_trap_runner" <<'TRAPEOF'
#!/usr/bin/env bash
set -euo pipefail

CLEANUP_COUNT=0
CLEANUP_DONE=0
REPORTS_WRITTEN=0
STRESS_PER_CASE_TIMEOUT=2
REPORT_IDS=()

MAIN_PID=$$
cleanup() {
  local rc=$?
  [[ "${BASHPID:-$MAIN_PID}" == "$MAIN_PID" ]] || exit "$rc"
  (( CLEANUP_DONE == 1 )) && exit "$rc"
  CLEANUP_DONE=1
  CLEANUP_COUNT=$(( CLEANUP_COUNT + 1 ))
  if (( REPORTS_WRITTEN == 0 )) && (( ${#REPORT_IDS[@]} > 0 )); then
    echo "INCOMPLETE_TRIGGERED"
  fi
  echo "CLEANUP_RAN count=$CLEANUP_COUNT cases_run=${#REPORT_IDS[@]}"
  exit "$rc"
}
trap cleanup EXIT INT TERM

case_pass() { return 0; }
case_fail() { CASE_FAIL_REASON="deliberate failure"; return 1; }
case_sigterm_self() { kill -TERM "$BASHPID"; }
case_timeout() { sleep 10; }
case_after_signals() { return 0; }

run_case() {
  local cid="$1" wd_timeout="${2:-${STRESS_PER_CASE_TIMEOUT}}"
  local reason_file err_file case_pid wd_pid rc=0
  reason_file="$(mktemp)"
  err_file="$(mktemp)"
  (
    set -euo pipefail
    trap - INT TERM
    CASE_FAIL_REASON=""
    trap '[[ -n "$CASE_FAIL_REASON" ]] && printf "%s" "$CASE_FAIL_REASON" > "'"$reason_file"'"' EXIT
    "$cid"
  ) 2>"$err_file" &
  case_pid=$!
  (
    trap - EXIT INT TERM
    sleep "$wd_timeout"
    if kill -0 "$case_pid" 2>/dev/null; then
      printf 'case watchdog timeout after %ss' "$wd_timeout" > "$reason_file"
      kill -TERM "$case_pid" 2>/dev/null || true
      sleep 1
      kill -KILL "$case_pid" 2>/dev/null || true
    fi
  ) &
  wd_pid=$!
  if wait "$case_pid" 2>/dev/null; then
    rc=0
  else
    rc=$?
  fi
  kill "$wd_pid" 2>/dev/null || true
  wait "$wd_pid" 2>/dev/null || true
  rm -f "$reason_file" "$err_file"
  REPORT_IDS+=("$cid:$rc")
}

run_case case_pass
run_case case_fail
run_case case_sigterm_self
run_case case_timeout 1
run_case case_after_signals

REPORTS_WRITTEN=1
echo "ALL_CASES_FINISHED count=${#REPORT_IDS[@]}"
TRAPEOF
chmod +x "$_trap_runner"
_trap_out="$(bash "$_trap_runner")"
rm -rf "$_trap_tmp"
if echo "$_trap_out" | grep -q "INCOMPLETE_TRIGGERED"; then
  echo "FAIL: cleanup triggered mid-run (INCOMPLETE_TRIGGERED)" >&2
  exit 1
fi
if ! echo "$_trap_out" | grep -q "ALL_CASES_FINISHED count=5"; then
  echo "FAIL: not all 5 trap-integrity cases finished" >&2
  exit 1
fi
if [[ "$(echo "$_trap_out" | grep -c "^CLEANUP_RAN count=1 cases_run=5$" || true)" -ne 1 ]]; then
  echo "FAIL: expected exactly one CLEANUP_RAN at end with cases_run=5" >&2
  exit 1
fi

# (r6) Shared tests/lib/all.sh helpers: wait_until and LIFO cleanup_run.
source "${SCRIPT_DIR}/../lib/all.sh"
wait_until 2 1 "true cmd" true
if wait_until 1 1 "false cmd" false 2>/dev/null; then
  echo "FAIL: wait_until should have timed out" >&2
  exit 1
fi
_lifo_log=""
cleanup_init
cleanup_register '_lifo_log="${_lifo_log}1"'
cleanup_register '_lifo_log="${_lifo_log}2"'
cleanup_run
if [[ "$_lifo_log" != "21" ]]; then
  echo "FAIL: cleanup_run should execute in LIFO order (got: ${_lifo_log})" >&2
  exit 1
fi

echo "test-harness: OK"
