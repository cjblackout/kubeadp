#!/usr/bin/env bash
# Area 28: Compaction set on an Agent lands in the worker config.toml inside
# the pod. The worker re-reads config.toml on every request (no pod restart),
# so a compaction change is picked up live and the fields appear in the file.

case_compaction_values_arrive_in_pod() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  ensure_worker_agent "stress-compaction" "opencode" || return $?
  require_agent_ready "stress-compaction" || return $?
  cleanup_register "kubectl -n '$STRESS_NS' delete agents.kubeadp.io stress-compaction --ignore-not-found >/dev/null 2>&1 || true"

  local pod
  pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-compaction" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null)"
  [[ -n "$pod" ]] || { fail_case "stress-compaction pod" "empty" "get pod"; return 1; }

  # Put compaction on the agent; the operator renders it into the worker config.
  kubectl -n "$STRESS_NS" patch agents.kubeadp.io stress-compaction --type merge -p \
    '{"spec":{"compaction":{"auto":true,"thresholdTokens":8000,"keepTokens":2000,"instructions":"keep open questions","beforeRetry":true}}}' \
    >/dev/null 2>&1 || { fail_case "stress-compaction patch" "error" "patch compaction"; return 1; }

  local cfg=''
  local i
  for i in $(seq 1 30); do
    cfg="$(kctl -n "$STRESS_NS" exec "$pod" -c kubeadp-agent -- cat /etc/kubeadp-agent/config.toml 2>/dev/null || true)"
    [[ "$cfg" == *"threshold_tokens = 8000"* && "$cfg" == *"keep_tokens = 2000"* && "$cfg" == *"before_retry = true"* ]] && break
    sleep 2
  done

  [[ "$cfg" == *"[compaction]"* ]] || { fail_case "compaction section in pod config" "absent" "[compaction]"; return 1; }
  [[ "$cfg" == *"auto = true"* ]] || { fail_case "compaction.auto in pod config" "absent" "auto = true"; return 1; }
  [[ "$cfg" == *"threshold_tokens = 8000"* ]] || { fail_case "compaction.threshold_tokens in pod config" "absent" "threshold_tokens = 8000"; return 1; }
  [[ "$cfg" == *"keep_tokens = 2000"* ]] || { fail_case "compaction.keep_tokens in pod config" "absent" "keep_tokens = 2000"; return 1; }
  [[ "$cfg" == *"before_retry = true"* ]] || { fail_case "compaction.before_retry in pod config" "absent" "before_retry = true"; return 1; }
  return 0
}
