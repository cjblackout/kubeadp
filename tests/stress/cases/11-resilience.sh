#!/usr/bin/env bash
# Area K: Resilience (scale mock-llm to 0 and back, worker pod kill)

# Scale mock-llm to 0 and back to 1 and verify worker recovers
case_resilience_01_mock_llm_outage_recovery() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_register "kctl -n '${STRESS_NS}' scale deploy mock-llm --replicas=1 >/dev/null 2>&1 || true"
  kctl -n "$STRESS_NS" scale deploy mock-llm --replicas=0 >/dev/null
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    kctl -n "$STRESS_NS" wait --for=delete pod -l app=mock-llm --timeout=60s >/dev/null 2>&1 || true
  fi
  kctl -n "$STRESS_NS" scale deploy mock-llm --replicas=1 >/dev/null
  wait_pod_ready "app=mock-llm" 120 || return 1
  wait_agent_ready "stress-worker" 120 || return 1
}

# A Job given up as lost although its worker job runs follows that job again.
case_resilience_02_lost_job_is_found() {
  local job="stress-lost-found"
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  cleanup_init
  trap cleanup_run RETURN
  cleanup_register "kctl -n '${STRESS_NS}' delete jobs.kubeadp.io '${job}' --ignore-not-found >/dev/null 2>&1 || true"
  ensure_mock_llm && ensure_worker_agent "stress-worker" || return 1
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  description: SLOW
EOF
  wait_job_phase "$job" Running 120 || return 1
  poll_until 60 2 "worker job bound" _job_has_id "$job" || return 1
  kctl -n "$STRESS_NS" patch jobs.kubeadp.io "$job" --subresource=status --type merge \
    -p "{\"status\":{\"phase\":\"Failed\",\"completionTime\":\"$(date -u +%Y-%m-%dT%H:%M:%SZ)\",\"worker\":{\"status\":\"lost\"}}}" >/dev/null
  wait_job_phase "$job" Running 120
}

_job_has_id() {
  [[ -n "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$1" -o jsonpath='{.status.jobId}')" ]]
}

# Killing the worker pod brings a replacement up and the Agent reports ready again.
case_resilience_03_worker_pod_kill_recovery() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  require_agent_ready "stress-worker" || return 1
  local old new
  old="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-worker" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || echo "")"
  assert_ne "" "$old" "worker pod exists before kill" || return 1
  kctl -n "$STRESS_NS" delete pod "$old" >/dev/null 2>&1 || true
  _worker_pod_replaced() {
    new="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-worker" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || echo "")"
    [[ -n "$new" && "$new" != "$old" ]]
  }
  poll_until 180 3 "replacement worker pod scheduled" _worker_pod_replaced || return 1
  wait_pod_ready "kubeadp.io/agent=stress-worker" 120 || return 1
  wait_agent_ready "stress-worker" 120 || return 1
}
