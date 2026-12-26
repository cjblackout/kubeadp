#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

# shellcheck source=lib/common.sh
source "${SCRIPT_DIR}/lib/common.sh"
# shellcheck source=lib/k8s.sh
source "${SCRIPT_DIR}/lib/k8s.sh"
# shellcheck source=lib/rest.sh
source "${SCRIPT_DIR}/lib/rest.sh"
# shellcheck source=lib/side-server.sh
source "${SCRIPT_DIR}/lib/side-server.sh"
# shellcheck source=lib/assert.sh
source "${SCRIPT_DIR}/lib/assert.sh"
# shellcheck source=lib/report.sh
source "${SCRIPT_DIR}/lib/report.sh"
# shellcheck source=../lib/all.sh
source "${REPO_ROOT}/tests/lib/all.sh"

ONLY_FILTER=""
LIST_ONLY=0
FIXTURES_ONLY=0
CLEANUP_ONLY=0
STRESS_REPORT_DIR="${SCRIPT_DIR}/reports"
STRESS_JSON_PATH=""
STRESS_JUNIT_PATH=""

usage() {
  cat <<EOF
Usage: $(basename "$0") [options]
  --only <area|id>         Run only cases matching area or case id substring (a comma separates several)
  --all                    Run all tiers (equivalent to STRESS_TIER=full)
  --list                   List all cases and exit
  --dry-run                Use recording shims for kubectl/curl (offline check)
  --keep                   Do not delete kubeadp-stress namespace on exit
  --fixtures-only          Create UI fixtures in kubeadp-stress, write fixtures.json, and exit
  --cleanup                Delete kubeadp-stress namespace and exit
  --report-dir <dir>       Output directory for report.json and junit.xml
  --json <path>            Explicit path for JSON report
  --junit <path>           Explicit path for JUnit XML report
  --timeout <sec>          Total suite timeout in seconds (default: 1500)
  --per-case-timeout <sec> Per-case timeout in seconds (default: 180)
  -h, --help               Show this help
EOF
}

while (( $# > 0 )); do
  case "$1" in
    --only) ONLY_FILTER="${2:-}"; shift 2 ;;
    --all) export STRESS_TIER="full"; shift ;;
    --list) LIST_ONLY=1; shift ;;
    --dry-run) STRESS_DRY_RUN=1; shift ;;
    --keep) STRESS_KEEP=1; shift ;;
    --fixtures-only) FIXTURES_ONLY=1; STRESS_KEEP=1; shift ;;
    --cleanup) CLEANUP_ONLY=1; shift ;;
    --report-dir) STRESS_REPORT_DIR="${2:-}"; shift 2 ;;
    --json) STRESS_JSON_PATH="${2:-}"; shift 2 ;;
    --junit) STRESS_JUNIT_PATH="${2:-}"; shift 2 ;;
    --timeout) STRESS_TIMEOUT="${2:-}"; shift 2 ;;
    --per-case-timeout) STRESS_PER_CASE_TIMEOUT="${2:-}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) log_err "Unknown option: $1"; usage; exit 2 ;;
  esac
done

STRESS_JSON_PATH="${STRESS_JSON_PATH:-${STRESS_REPORT_DIR}/report.json}"
STRESS_JUNIT_PATH="${STRESS_JUNIT_PATH:-${STRESS_REPORT_DIR}/junit.xml}"
surfaces_init

if [[ "$STRESS_DRY_RUN" == "1" ]]; then
  rm -f /tmp/dryrun-pod-deleted
  PATH="${SCRIPT_DIR}/dryrun-bin:${PATH}"
  export PATH
  log_info "dry-run: xfail not evaluated"
fi

if (( CLEANUP_ONLY == 1 )); then
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    kubectl delete namespace "$STRESS_NS" --ignore-not-found --wait=true --timeout=120s || true
  fi
  log_info "Cleanup complete"
  exit 0
fi

load_known_defects "${SCRIPT_DIR}/known-defects.txt"

SOURCE_FAILED=0
for f in "${SCRIPT_DIR}"/cases/*.sh; do
  [[ -f "$f" ]] || continue
  if ! source "$f"; then
    log_err "Failed to source case file: $f"
    record_result "source_$(basename "$f" .sh)" "fail" "0" "Failed to source $f"
    SOURCE_FAILED=1
  fi
done

discover_cases() {
  python3 - "${SCRIPT_DIR}/cases" <<'PY'
import glob, os, re, sys
cases_dir = sys.argv[1]
for path in sorted(glob.glob(os.path.join(cases_dir, "*.sh"))):
    with open(path) as f:
        lines = f.readlines()
    for i, line in enumerate(lines):
        m = re.match(r'^(case_[a-z0-9_]+)\(\)\s*\{', line)
        if m:
            cid = m.group(1)
            desc = ""
            if i > 0 and lines[i-1].lstrip().startswith("#"):
                desc = lines[i-1].lstrip("# \t\n").strip()
            print(f"{cid}\t{desc}")
PY
}

if (( LIST_ONLY == 1 )); then
  while IFS=$'\t' read -r cid desc; do
    xf="${KNOWN_DEFECTS[$cid]:-}"
    if [[ -n "$xf" ]]; then
      printf '%-54s [xfail:%s] %s\n' "$cid" "$xf" "$desc"
    else
      printf '%-54s %s\n' "$cid" "$desc"
    fi
  done < <(discover_cases)
  exit 0
fi

CLEANUP_DONE=0
REPORTS_WRITTEN=0

MAIN_PID=$$
cleanup() {
  local rc=$?
  [[ "${BASHPID:-$MAIN_PID}" == "$MAIN_PID" ]] || exit "$rc"
  (( CLEANUP_DONE == 1 )) && exit "$rc"
  CLEANUP_DONE=1
  stop_port_forward
  if (( REPORTS_WRITTEN == 0 )) && (( LIST_ONLY == 0 && FIXTURES_ONLY == 0 && CLEANUP_ONLY == 0 )); then
    if (( ${#REPORT_IDS[@]} == 0 )) && (( rc != 0 || SOURCE_FAILED != 0 )); then
      record_result "suite_abort" "fail" "0" "Suite aborted before any case ran"
    fi
    if (( ${#REPORT_IDS[@]} > 0 )); then
      log_warn "Run interrupted (INCOMPLETE): writing partial reports..."
      write_reports "$STRESS_JSON_PATH" "$STRESS_JUNIT_PATH"
surfaces_export_json "$STRESS_REPORT_DIR" || true || true
      print_summary "$STRESS_JSON_PATH" "$STRESS_JUNIT_PATH" "$PEAK_PODS" || true
      rc=1
    fi
  fi
  if [[ "$STRESS_DRY_RUN" != "1" && "$STRESS_KEEP" != "1" ]]; then
    log_info "Cleaning up resources in $STRESS_NS and $STRESS_CLUSTER_ROLE..."
    kubectl -n "$STRESS_NS" delete agents.kubeadp.io,jobs.kubeadp.io,cronjobs.kubeadp.io,agentsessions.kubeadp.io --all --wait=true --timeout=60s >/dev/null 2>&1 || true
    kubectl delete clusterrolebinding "$STRESS_CLUSTER_ROLE" --ignore-not-found >/dev/null 2>&1 || true
    kubectl delete clusterrole "$STRESS_CLUSTER_ROLE" --ignore-not-found >/dev/null 2>&1 || true
    kubectl delete clusterrolebinding "kubeadp-stress-admin-cluster" --ignore-not-found >/dev/null 2>&1 || true
    kubectl delete clusterrole "kubeadp-stress-admin-cluster" --ignore-not-found >/dev/null 2>&1 || true
    kubectl delete namespace "$STRESS_NS" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  fi
  exit "$rc"
}
trap cleanup EXIT INT TERM

preflight() {
  log_info "Running preflight checks (dry_run=$STRESS_DRY_RUN)..."
  local tool
  for tool in kubectl curl jq python3; do
    command -v "$tool" >/dev/null 2>&1 || { log_err "Missing required tool: $tool"; exit 1; }
  done
  [[ "$STRESS_DRY_RUN" == "1" ]] && : > "$DRY_RUN_LOG"
  discover_operator

  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    kubectl version --client >/dev/null 2>&1 || { log_err "kubectl not usable"; exit 1; }
    kubectl -n "$STRESS_OPERATOR_NS" get deploy "$STRESS_CONTROLLER_DEPLOY" >/dev/null 2>&1 || {
      log_err "Operator controller deployment '$STRESS_CONTROLLER_DEPLOY' not found in '$STRESS_OPERATOR_NS'"; exit 1;
    }
    local ctrl_ready srv_ready
    ctrl_ready="$(kubectl -n "$STRESS_OPERATOR_NS" get deploy "$STRESS_CONTROLLER_DEPLOY" -o jsonpath='{.status.readyReplicas}' 2>/dev/null || echo 0)"
    srv_ready="$(kubectl -n "$STRESS_OPERATOR_NS" get deploy "$STRESS_SERVER_DEPLOY" -o jsonpath='{.status.readyReplicas}' 2>/dev/null || echo 0)"
    if [[ "${ctrl_ready:-0}" -lt 1 || "${srv_ready:-0}" -lt 1 ]]; then
      log_err "Operator not healthy (controller ready=${ctrl_ready:-0}, server ready=${srv_ready:-0})"
      exit 1
    fi
    local crd
    for crd in agents.kubeadp.io jobs.kubeadp.io cronjobs.kubeadp.io agenttemplates.kubeadp.io agentsessions.kubeadp.io projects.kubeadp.io teams.kubeadp.io kubeadpconfigs.kubeadp.io; do
      kubectl get crd "$crd" >/dev/null 2>&1 || { log_err "Missing CRD: $crd"; exit 1; }
    done
    local images
    images="$(kubectl -n "$STRESS_OPERATOR_NS" get deploy "$STRESS_CONTROLLER_DEPLOY" "$STRESS_SERVER_DEPLOY" -o jsonpath='{range .items[*]}{.metadata.name}={.spec.template.spec.containers[0].image}{" "}{end}')"
    log_info "Images under test: $images"
    if [[ -n "$STRESS_AGENT_IMAGE" ]]; then log_info "Image override: STRESS_AGENT_IMAGE=${STRESS_AGENT_IMAGE}"; fi
  fi
}

setup_namespace() {
  log_info "Setting up namespace $STRESS_NS..."
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    if kubectl get namespace "$STRESS_NS" >/dev/null 2>&1; then
      log_warn "Leftover namespace $STRESS_NS found; deleting and waiting up to 180s..."
      kubectl delete namespace "$STRESS_NS" --wait=true --timeout=180s || true
      poll_until 180 2 "namespace $STRESS_NS fully terminated" \
        bash -c "! kubectl get namespace '$STRESS_NS' >/dev/null 2>&1" || return 1
    fi
  fi
  kctl create namespace "$STRESS_NS" >/dev/null
  kctl apply -f "${SCRIPT_DIR}/manifests/00-namespace-quota.yaml" >/dev/null
  ensure_mock_llm
  setup_rest_auth
  start_port_forward
  # kubeadp-cli reads the operator server and the token from the environment.
  export KUBEADP_SERVER="$STRESS_BASE_URL" KUBEADP_TOKEN="${ROLE_TOKENS[admin]}"
  # When the server serves HTTPS, the CLI also trusts the operator CA.
  if [[ -n "${STRESS_SERVER_CA:-}" ]]; then
    export KUBEADP_SERVER_CA_FILE="$STRESS_SERVER_CA"
  fi
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    rest_call admin GET "/api/v1/info" >/dev/null 2>&1 || true
    if [[ "$REST_STATUS" != "200" && "$REST_STATUS" != "403" ]]; then
      log_err "AUTH CHECK FAILED: authenticated GET ${STRESS_BASE_URL}/api/v1/info returned HTTP ${REST_STATUS:-000}, expected an accepted token (role ServiceAccounts/tokens were not provisioned). Aborting before any case runs."
      CASE_FAIL_REASON="AUTH CHECK FAILED: authenticated GET /api/v1/info returned HTTP ${REST_STATUS:-000}, expected 200"
      return 1
    fi
    log_info "AUTH CHECK OK: token accepted (GET /api/v1/info HTTP $REST_STATUS)"
  fi
}

# Cold-start warm-up: the FIRST opencode job on a fresh agent takes ~5 min
# (image pull + model-provider handshake), later ones ~20 s. Running one small
# job here, before the real cases, turns that one-time cost from 14+ case
# timeouts into a single reported "setup_warmup" result. On timeout the
# dependents (cases that wait on a live job completion) are skipped.
# Reported as case `setup_warmup`; uses its own 420 s watchdog.
warmup_worker() {
  if [[ "$STRESS_DRY_RUN" == "1" || "$FIXTURES_ONLY" == "1" ]]; then
    STRESS_WARMUP_OK=1
    return 0
  fi
  ensure_worker_agent "stress-worker" "opencode" || true
  if ! require_agent_ready "stress-worker"; then
    CASE_FAIL_REASON="warm-up skipped: ${CASE_FAIL_REASON:-worker not ready}"
    record_result "setup_warmup" "skip" "0" "$CASE_FAIL_REASON"
    STRESS_WARMUP_OK=0
    return 1
  fi
  local wt0 wt1 wms
  wt0="$(date +%s%3N)"
  kctl -n "$STRESS_NS" delete jobs.kubeadp.io stress-warmup --ignore-not-found >/dev/null 2>&1 || true
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-warmup
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: 'RUN: echo "warmup" > warmup.txt'
EOF
  if wait_job_phase "stress-warmup" "Completed" "$STRESS_WARMUP_TIMEOUT"; then
    wt1="$(date +%s%3N)"
    wms=$(( wt1 - wt0 ))
    log_info "WARM-UP OK: first job on stress-worker completed (${wms}ms)"
    record_result "setup_warmup" "pass" "$wms" ""
    STRESS_WARMUP_OK=1
    return 0
  fi
  wt1="$(date +%s%3N)"
  wms=$(( wt1 - wt0 ))
  CASE_FAIL_REASON="setup_warmup timed out after ${wms}ms waiting for first job on a cold agent"
  log_warn "$CASE_FAIL_REASON"
  record_result "setup_warmup" "fail" "$wms" "$CASE_FAIL_REASON"
  STRESS_WARMUP_OK=0
  return 1
}

# The CLI under test is the one of the deployed agent image, not one that
# happens to be installed here. KUBEADP_CLI_BIN overrides it.
fetch_cli() {
  # The case files default the variable to the plain command name.
  [[ "${KUBEADP_CLI_BIN:-kubeadp-cli}" != "kubeadp-cli" ]] && return 0
  local pod bin="${STRESS_REPORT_DIR}/kubeadp-cli"
  mkdir -p "$STRESS_REPORT_DIR"
  pod="$(kctl -n "$STRESS_NS" get pods -l kubeadp.io/agent=stress-worker -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  if [[ -n "$pod" ]] && kctl -n "$STRESS_NS" exec "$pod" -c kubeadp-agent -- cat /usr/local/bin/kubeadp-cli > "$bin" 2>/dev/null; then
    chmod +x "$bin"
    if "$bin" version >/dev/null 2>&1; then
      export KUBEADP_CLI_BIN="$bin"
      log_info "CLI under test: $("$bin" version)"
      return 0
    fi
  fi
  log_warn "kubeadp-cli could not be read from the agent image; using the installed one"
}

write_fixtures_json() {
  ensure_worker_agent "stress-worker" "opencode"
  ensure_orchestrator "stress-orch" "stress-team"
  cat > "${SCRIPT_DIR}/fixtures.json" <<EOF
{
  "namespace": "${STRESS_NS}",
  "worker": "stress-worker",
  "orchestrator": "stress-orch",
  "team": "stress-team"
}
EOF
  log_info "Wrote UI fixtures to ${SCRIPT_DIR}/fixtures.json"
}

run_one_case() {
  local cid="$1" wd_timeout="${2:-${STRESS_PER_CASE_TIMEOUT}}"
  CURRENT_CASE_ID="$cid"
  local reason_file err_file
  reason_file="$(mktemp)"
  err_file="$(mktemp)"
  local t0 t1 ms rc=0 case_pid wd_pid
  local file
  file="$(shopt -s extdebug; declare -F "$cid" | awk '{print $3}')"
  [[ -z "${LAST_CASE_FILE:-}" || "$file" == "$LAST_CASE_FILE" ]] || drop_other_agents
  LAST_CASE_FILE="$file"
  ensure_port_forward || true
  log_info "START $cid"
  t0="$(date +%s%3N)"
  (
    set -Eeuo pipefail
    trap - INT
    # A command that ends the case without a reason names itself.
    trap 'if [[ -z "$CASE_FAIL_REASON$case_aborted" ]]; then case_aborted=1; printf "%s:%s: %s\n" "${BASH_SOURCE[0]##*/}" "$LINENO" "$BASH_COMMAND" >&2; fi' ERR
    trap 'exit 143' TERM
    CASE_FAIL_REASON="" case_aborted=""
    trap 'cleanup_run; [[ -n "$CASE_FAIL_REASON" ]] && printf "%s" "$CASE_FAIL_REASON" > "'"$reason_file"'"' EXIT
    "$cid"
  ) 2>"$err_file" &
  case_pid=$!
  (
    trap - EXIT INT TERM
    sleep "$wd_timeout"
    if kill -0 "$case_pid" 2>/dev/null; then
      printf 'case watchdog timeout after %ss' "$wd_timeout" > "$reason_file"
      kill -TERM "$case_pid" 2>/dev/null || true
      # The case still runs its registered cleanup.
      for _ in {1..30}; do kill -0 "$case_pid" 2>/dev/null || break; sleep 1; done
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
  t1="$(date +%s%3N)"
  ms=$(( t1 - t0 ))
  CASE_FAIL_REASON="$(cat "$reason_file" 2>/dev/null || true)"
  if [[ -z "$CASE_FAIL_REASON" && -s "$err_file" ]]; then
    CASE_FAIL_REASON="$(tail -n 3 "$err_file" | tr -s '[:space:]' ' ')"
  fi
  rm -f "$reason_file" "$err_file"

  if (( rc == 42 )); then
    log_warn "$cid: ${CASE_FAIL_REASON:-SKIPPED-BECAUSE(prerequisite)}"
    record_result "$cid" "skip" "$ms" "${CASE_FAIL_REASON:-SKIPPED-BECAUSE(prerequisite)}"
    return 0
  fi
  local defect="${KNOWN_DEFECTS[$cid]:-}"
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    if (( rc == 0 )); then
      log_pass "$cid (${ms}ms)"
      record_result "$cid" "pass" "$ms" ""
    else
      log_fail "$cid [${ms}ms]: ${CASE_FAIL_REASON:-failed}"
      record_result "$cid" "fail" "$ms" "${CASE_FAIL_REASON:-failed}"
    fi
    return 0
  fi
  if (( rc == 0 )); then
    if [[ -n "$defect" ]]; then
      log_xpass "$cid ($defect) [${ms}ms] — known defect passed unexpectedly; remove the xfail!"
      record_result "$cid" "xpass" "$ms" "Known defect $defect passed unexpectedly; remove the xfail"
    else
      log_pass "$cid (${ms}ms)"
      record_result "$cid" "pass" "$ms" ""
    fi
  else
    if [[ -n "$defect" ]]; then
      log_xfail "$cid ($defect) [${ms}ms]: ${CASE_FAIL_REASON:-failed}"
      record_result "$cid" "xfail" "$ms" "Known defect $defect: ${CASE_FAIL_REASON:-failed}"
    else
      log_fail "$cid [${ms}ms]: ${CASE_FAIL_REASON:-failed}"
      record_result "$cid" "fail" "$ms" "${CASE_FAIL_REASON:-failed}"
    fi
  fi
}

setup_fail() {
  local err="$1"
  local diag=""
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    diag="$(kubectl -n "$STRESS_NS" get events --sort-by='.lastTimestamp' 2>/dev/null | tail -n 15 || true)"
  fi
  log_fail "setup: ${err}"
  record_result "setup" "fail" "0" "${err}${diag:+ | events: $diag}"
  write_reports "$STRESS_JSON_PATH" "$STRESS_JUNIT_PATH"
surfaces_export_json "$STRESS_REPORT_DIR" || true
  print_summary "$STRESS_JSON_PATH" "$STRESS_JUNIT_PATH" "$PEAK_PODS"
  exit 1
}

if (( SOURCE_FAILED != 0 )); then
  write_reports "$STRESS_JSON_PATH" "$STRESS_JUNIT_PATH"
surfaces_export_json "$STRESS_REPORT_DIR" || true
  REPORTS_WRITTEN=1
  print_summary "$STRESS_JSON_PATH" "$STRESS_JUNIT_PATH" "$PEAK_PODS"
  exit 1
fi

# Static assertion check: every case body must be able to fail (an assertion,
# fail_case, return 1) or be an explicit prerequisite skip (return 42),
# directly or through a same-file helper that asserts. A case that can do
# neither passes whatever the product does, so it fails the run.
static_offenders="$(python3 - "${SCRIPT_DIR}/cases" <<'PY'
import glob, os, re, sys
cases_dir = sys.argv[1]
CORE = re.compile(
    r'\b(assert_eq|assert_ne|assert_contains|assert_not_contains|assert_http_status|'
    r'assert_http_in|assert_jq|fail_case|assert_condition_live|crd_expect_reject|'
    r'wait_job_phase|wait_pod_ready|wait_agent_ready|require_agent_ready|'
    r'poll_until|wait_until)\b')
FAIL = re.compile(r'\b(return 1|exit 1)\b')
SKIP = re.compile(r'\breturn 42\b')
DEF = re.compile(r'^([A-Za-z_][A-Za-z0-9_]*)\(\)\s*\{')

def top_level_bodies(lines):
    """Map each top-level function name to its body (def line to next col-0 '}').

    A brace-balanced def line (e.g. ``name() { return 0; }``) is a complete
    one-line function; its body is that line and the following lines belong to
    the next top-level function. Without this, the scan would swallow the next
    function into this one's body and never check it.
    """
    bodies = {}
    i, n = 0, len(lines)
    while i < n:
        m = DEF.match(lines[i])
        if not m:
            i += 1
            continue
        name = m.group(1)
        line = lines[i]
        if line.count("{") == line.count("}") and line.count("{") >= 1:
            bodies[name] = line
            i += 1
            continue
        j = i + 1
        while j < n and lines[j].rstrip('\r\n') != '}':
            j += 1
        bodies[name] = "".join(lines[i:min(j + 1, n)])
        i = j + 1
    return bodies

offenders = []
for path in sorted(glob.glob(os.path.join(cases_dir, "*.sh"))):
    with open(path) as f:
        lines = f.readlines()
    bodies = top_level_bodies(lines)
    asserting = {name for name, body in bodies.items()
                 if CORE.search(body) or FAIL.search(body)}
    for name, body in bodies.items():
        if not name.startswith("case_"):
            continue
        if CORE.search(body) or FAIL.search(body) or SKIP.search(body):
            continue
        delegated = any(re.search(r'\b' + re.escape(h) + r'\b', body)
                        for h in asserting)
        if not delegated:
            offenders.append((os.path.basename(path), name))
for fn, cid in offenders:
    print(f"{fn}\t{cid}")
PY
)"
if [[ -n "$static_offenders" ]]; then
  log_err "static assertion check: case bodies without any assertion found"
  while IFS=$'\t' read -r off_fn off_cid; do
    [[ -n "$off_cid" ]] || continue
    log_err "  ${off_cid} (${off_fn}): no assertion, no return 1, no explicit skip (return 42)"
    record_result "$off_cid" "fail" "0" "static_assertion_check: case body cannot fail (no assertion, no return 1, no return 42) in ${off_fn}"
  done <<< "$static_offenders"
  write_reports "$STRESS_JSON_PATH" "$STRESS_JUNIT_PATH"
  surfaces_export_json "$STRESS_REPORT_DIR" || true
  REPORTS_WRITTEN=1
  print_summary "$STRESS_JSON_PATH" "$STRESS_JUNIT_PATH" "$PEAK_PODS"
  exit 1
fi

preflight || setup_fail "preflight failed"
setup_namespace || setup_fail "${CASE_FAIL_REASON:-setup_namespace failed}"

if (( FIXTURES_ONLY == 1 )); then
  write_fixtures_json
  exit 0
fi

STRESS_WARMUP_OK=0
(( STRESS_DRY_RUN == 1 )) && STRESS_WARMUP_OK=1
if (( STRESS_WARMUP_OK == 0 )); then
  # Runs its own 420 s watchdog; reports itself as case setup_warmup.
  warmup_worker || true
  fetch_cli
fi

# --only: one or more substrings of case ids, separated by commas.
only_matches() {
  [[ -z "$ONLY_FILTER" ]] && return 0
  local part parts
  IFS=, read -ra parts <<< "$ONLY_FILTER"
  for part in "${parts[@]}"; do
    [[ -n "$part" && "$1" == *"$part"* ]] && return 0
  done
  return 1
}

while IFS=$'\t' read -r cid desc; do
  only_matches "$cid" || continue
  check_total_timeout || break
  if [[ "$STRESS_WARMUP_OK" != "1" && "$STRESS_DRY_RUN" != "1" ]]; then
    case "$cid" in
      case_jobs_*|case_cronjobs_*|case_security_*) 
        CASE_FAIL_REASON="SKIPPED-BECAUSE(setup_warmup failed: cold-start job did not complete; dependents skipped)"
        log_warn "$cid: $CASE_FAIL_REASON"
        record_result "$cid" "skip" "0" "$CASE_FAIL_REASON"
        continue
        ;;
    esac
  fi
  run_one_case "$cid"
done < <(discover_cases)

write_reports "$STRESS_JSON_PATH" "$STRESS_JUNIT_PATH"
surfaces_export_json "$STRESS_REPORT_DIR" || true
REPORTS_WRITTEN=1
print_summary "$STRESS_JSON_PATH" "$STRESS_JUNIT_PATH" "$PEAK_PODS"

if [[ "$STRESS_DRY_RUN" == "1" ]]; then
  (( COUNT_FAIL > 0 )) && exit 1
  exit 0
fi
if (( COUNT_FAIL > 0 || COUNT_XPASS > 0 )); then
  exit 1
fi
exit 0
