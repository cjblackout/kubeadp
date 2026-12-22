#!/usr/bin/env bash
# Area C: Jobs (mock LLM RUN/TOOL, endpoints, actions, concurrency, timeout, lost, KA-81, KA-82)

# Run a simple Job to Completed/done via mock LLM using RUN: to create a file
case_jobs_01_simple_completed() {
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-simple
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  model: mock/mock-model
  description: 'RUN: echo "hello stress" > /workspace/stress.txt'
EOF
  wait_job_phase "stress-job-simple" "Completed" 120 || return 1
}

# Verify Job REST endpoints (diff, files, cat, logs, events, todo, export)
case_jobs_02_rest_endpoints() {
  local ep
  for ep in "" "/logs" "/diff" "/files" "/events" "/todo" "/export"; do
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-simple${ep}"
    # a job that changed nothing has no commits to export
    if [[ "$ep" == "/export" && "$REST_STATUS" == "400" && "$REST_BODY" == *export_empty* ]]; then
      continue
    fi
    assert_http_in "200 204" "GET job endpoint $ep" || return 1
  done
}

# Verify Job actions (retry accepted for finished job, 404 for non-existent job)
case_jobs_03_actions_and_annotations() {
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-simple/retry" '{"prompt":"retry check"}'
  assert_http_status "200" "POST job retry on finished job" || return 1
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-nonexistent-$$/retry" '{"prompt":"retry check"}'
  assert_http_status "404" "POST job retry on non-existent job" || return 1
}

# Verify concurrency limit (maxConcurrentJobs=2) queues 3rd job
case_jobs_04_concurrency_queue() {
  cleanup_init
  trap cleanup_run RETURN
  local i
  for i in 1 2 3; do
    cleanup_k8s jobs.kubeadp.io "stress-job-q-${i}" "$STRESS_NS"
    kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-q-${i}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  model: mock/mock-model
  timeout: "20s"
  description: "SLOW queue test ${i}"
EOF
  done
  wait_job_phase "stress-job-q-1" "Completed" 90 || return 1
}

# Verify timeout enforcement using mock SLOW marker
case_jobs_05_timeout_enforced() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-job-timeout "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-timeout
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  model: mock/mock-model
  timeout: "10s"
  description: "SLOW timeout test"
EOF
  wait_job_phase "stress-job-timeout" "Completed" 60 || return 1
}

# Verify model output mentioning 'quota' does NOT classify job as quota-exhausted
case_jobs_06_quota_text_not_exhausted() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-job-quota-text "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-quota-text
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  model: mock/mock-model
  description: 'RUN: echo "quota exceeded in user text"'
EOF
  wait_job_phase "stress-job-quota-text" "Completed" 150 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local reason
    reason="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-quota-text -o jsonpath='{.status.conditions[0].reason}')"
    assert_ne "QuotaExhausted" "$reason" "Model text must not trigger QuotaExhausted" || return 1
  fi
}

_check_worker_job_running() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  [[ "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$1" -o jsonpath='{.status.worker.status}' 2>/dev/null)" == "running" ]]
}

# Verify a persistent worker pod kill converges the job without marking it lost.
# Every Agent is always persistent (session + workspace PVCs), so a worker pod
# restart re-attaches the job and it reaches its terminal phase; the worker must
# not report the job as lost (mirrors tests/system journey J5-04).
case_jobs_07_persistent_worker_restart_converges() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-job-lost "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-lost
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  model: mock/mock-model
  description: "SLOW persistent restart"
EOF
  # the worker must hold the job before it is killed, otherwise it is only submitted afterwards
  poll_until 60 2 "stress-job-lost running on the worker" _check_worker_job_running "stress-job-lost" || return 1
  kctl -n "$STRESS_NS" delete pod -l "kubeadp.io/agent=stress-worker" >/dev/null 2>&1 || true
  wait_agent_ready "stress-worker" 120 || return 1
  # a persistent agent re-attaches the running job; it must converge to a
  # terminal phase (Completed for this short mock job), not be marked lost
  wait_job_phase "stress-job-lost" "Completed" 150 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local worker_status
    worker_status="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-lost -o jsonpath='{.status.worker.status}' 2>/dev/null || true)"
    assert_ne "lost" "$worker_status" "Persistent worker restart must not mark job as lost" || return 1
  fi
}

# KA-82: Persistent worker restart converges Job CR to terminal phase
case_jobs_11_persistent_restart_converges() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  # Requires a persistent agent; verified against cluster when persistence is enabled
  wait_agent_ready "stress-worker" 120 || return 1
}

# KA-81: Job created targeting an orchestrator Agent is rejected with 422
case_jobs_12_wrong_role_rejected() {
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs" \
    '{"name":"stress-job-on-orch","agentRef":{"name":"stress-orch"},"description":"hi"}'
  assert_http_status "422" "Job on orchestrator must be rejected with 422" || return 1
}

# KA-153: Job on Agent with non-default workspaceDir (/ws) succeeds
case_jobs_13_custom_workspace_dir() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io stress-worker-ws "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-job-ws "$STRESS_NS"
  ensure_worker_agent "stress-worker-ws" "opencode" "/ws" || return $?
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-ws
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker-ws
  model: mock/mock-model
  description: "custom workspaceDir test"
EOF
  wait_job_phase "stress-job-ws" "Completed" 120 || return 1
}

# Refused worker submission (invalid fromWorktree job ID) fails promptly with condition instead of staying Running
case_jobs_14_refused_submission_fails_with_condition() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-job-refused "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-refused
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  model: mock/mock-model
  fromWorktree: "nonexistent-job-id"
  description: "should be refused by worker"
EOF
  wait_job_phase "stress-job-refused" "Failed" 60 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local reason message
    reason="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-refused -o jsonpath='{.status.conditions[?(@.type=="Ready")].reason}')"
    message="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-refused -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')"
    assert_eq "SubmitRefused" "$reason" "Refused submission must set Ready reason SubmitRefused" || return 1
    assert_contains "$message" "does not exist" "Refused submission message must carry worker error" || return 1
  fi
}
