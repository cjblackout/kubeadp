#!/usr/bin/env bash
# Common utilities, logging, and known-defects loader for kubeadp stress suite.

STRESS_NS="${STRESS_NS:-kubeadp-stress}"
STRESS_DRY_RUN="${STRESS_DRY_RUN:-0}"
STRESS_KEEP="${STRESS_KEEP:-0}"
STRESS_TIMEOUT="${STRESS_TIMEOUT:-2100}"
STRESS_PER_CASE_TIMEOUT="${STRESS_PER_CASE_TIMEOUT:-180}"
STRESS_WARMUP_TIMEOUT="${STRESS_WARMUP_TIMEOUT:-420}"
STRESS_POD_CPU_REQUEST="${STRESS_POD_CPU_REQUEST:-100m}"
STRESS_POD_CPU_LIMIT="${STRESS_POD_CPU_LIMIT:-500m}"
STRESS_POD_MEMORY_REQUEST="${STRESS_POD_MEMORY_REQUEST:-256Mi}"
STRESS_POD_MEMORY_LIMIT="${STRESS_POD_MEMORY_LIMIT:-1Gi}"
STRESS_START_EPOCH="$(date +%s)"
STRESS_RUN_ID="${STRESS_RUN_ID:-$(date +%Y%m%d-%H%M%S)-$$}"
STRESS_CLUSTER_ROLE="kubeadp-stress-ro-${STRESS_RUN_ID}"

declare -A KNOWN_DEFECTS=()
CURRENT_CASE_ID=""
CASE_FAIL_REASON=""

log_info()  { printf '[INFO]  %s %s\n' "$(date -u +%H:%M:%S)" "$*"; }
log_warn()  { printf '[WARN]  %s %s\n' "$(date -u +%H:%M:%S)" "$*" >&2; }
log_err()   { printf '[ERROR] %s %s\n' "$(date -u +%H:%M:%S)" "$*" >&2; }
log_pass()  { printf '[PASS]  %s\n' "$*"; }
log_fail()  { printf '[FAIL]  %s\n' "$*" >&2; }
log_xfail() { printf '[XFAIL] %s\n' "$*"; }
log_xpass() { printf '[XPASS] %s\n' "$*" >&2; }

load_known_defects() {
  local file="$1"
  [[ -f "$file" ]] || return 0
  while IFS= read -r line || [[ -n "$line" ]]; do
    line="${line%%#*}"
    line="$(echo "$line" | xargs)"
    [[ -z "$line" ]] && continue
    local vid cid
    vid="${line%% *}"
    cid="${line#* }"
    cid="$(echo "$cid" | xargs)"
    if [[ -n "$vid" && -n "$cid" ]]; then
      KNOWN_DEFECTS["$cid"]="$vid"
    fi
  done < "$file"
}

check_total_timeout() {
  local now elapsed
  now="$(date +%s)"
  elapsed=$(( now - STRESS_START_EPOCH ))
  if (( elapsed >= STRESS_TIMEOUT )); then
    log_err "Total suite timeout (${STRESS_TIMEOUT}s) exceeded (${elapsed}s elapsed)"
    return 1
  fi
  return 0
}
