#!/usr/bin/env bash
# Area K: Resilience (scale mock-llm to 0 and back, worker pod kill)

# Scale mock-llm to 0 and back to 1 and verify worker recovers
case_resilience_01_mock_llm_outage_recovery() {
  cleanup_init
  trap cleanup_run RETURN
  stop_mock mock-llm || return 1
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
  model: mock/mock-model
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

# Restart of an Agent with a running Job: the worker resumes the job itself,
# and a Job that shows self-terminated follows the resumed worker job again
# (Running with the JobResumed reason) instead of staying finished.
case_resilience_04_agent_restart_resumes_running_job() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  local job="stress-resume-restart"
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
  model: mock/mock-model
  description: SLOW45
EOF
  wait_job_phase "$job" Running 120 || return 1
  poll_until 60 2 "worker job bound" _job_has_id "$job" || return 1
  local job_id uid
  job_id="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.jobId}')"
  uid="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.metadata.uid}')"
  _cr_worker_running() {
    [[ "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.worker.status}' 2>/dev/null)" == "running" ]]
  }
  poll_until 60 2 "the job runs on the worker" _cr_worker_running || return 1
  local old new
  old="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-worker" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || echo "")"
  assert_ne "" "$old" "worker pod exists before the restart" || return 1
  kctl -n "$STRESS_NS" delete pod "$old" >/dev/null 2>&1 || true
  _pod_replaced() {
    new="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-worker" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || echo "")"
    [[ -n "$new" && "$new" != "$old" ]]
  }
  poll_until 180 3 "replacement worker pod scheduled" _pod_replaced || return 1
  wait_pod_ready "kubeadp.io/agent=stress-worker" 120 || return 1
  wait_agent_ready "stress-worker" 120 || return 1
  # The worker resumes its interrupted jobs on startup; wait for it.
  _worker_job_running_again() {
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/jobs"
    [[ "$REST_STATUS" == "200" ]] && jq -e --arg u "$uid" \
      '[.[] | select(.idempotency_key == $u) | select(.status == "running")] | length == 1' \
      <<<"$REST_BODY" >/dev/null
  }
  poll_until 120 3 "the worker resumes the job after the restart" _worker_job_running_again || return 1
  # Reproduce the production state: the CR shows the job as self-terminated
  # while the worker runs it again (idempotent if the controller marked it).
  kctl -n "$STRESS_NS" patch jobs.kubeadp.io "$job" --subresource=status --type merge \
    -p "{\"status\":{\"phase\":\"Completed\",\"completionTime\":\"$(date -u +%Y-%m-%dT%H:%M:%SZ)\",\"worker\":{\"status\":\"self-terminated\"}}}" >/dev/null
  _reopened() {
    local phase ready_reason
    phase="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.phase}' 2>/dev/null)"
    [[ "$phase" == "Running" ]] || return 1
    ready_reason="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.conditions[?(@.type=="Ready")].reason}' 2>/dev/null || true)"
    [[ "$ready_reason" == "JobResumed" ]]
  }
  poll_until 120 3 "the Job follows the resumed worker job (Running, JobResumed)" _reopened || return 1
  wait_job_phase "$job" "Completed" 180 || return 1
  local worker_status
  worker_status="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.worker.status}' 2>/dev/null || true)"
  assert_eq "done" "$worker_status" "the job finishes its work after the restart" || return 1
  assert_eq "$job_id" "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.jobId}')" \
    "the Job keeps its worker job across the restart" || return 1
}
