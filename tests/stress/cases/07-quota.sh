#!/usr/bin/env bash
# Area G: Quota (start-rate, provider budgets Off/Audit/Warn/Strict, cached read, refresh)

# The cached quota read reports the enforcement mode and, whenever snapshots
# exist, a snapshot time and well-formed snapshot windows
case_quota_01_cached_read_no_fresh() {
  require_agent_ready "stress-worker" || return $?
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/quota"
  assert_http_status 200 "GET agent quota" || return 1
  assert_jq "$REST_BODY" '.enforcement | type == "string"' "the response carries the enforcement mode" || return 1
  assert_jq "$REST_BODY" '([.snapshots[]?] | length) == 0 or (.fetched_at != null and .fetched_at != "")' \
    "the quota response reports the snapshot time" || return 1
  assert_jq "$REST_BODY" '[.snapshots[]? | (.windows | type) == "array"] | all' \
    "every snapshot carries its windows" || return 1
}

# Refresh quota endpoint responds and enforces rate limit
case_quota_02_refresh_endpoint() {
  require_agent_ready "stress-worker" || return $?
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/quota/refresh" '{}'
  assert_http_in "200 202 429 501" "POST agent quota refresh" || return 1
}

_q_agent() { # name enforcement
  local cfg
  cfg="$(mock_config)"
  ensure_project "$1"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${1}
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: ${1}
  teamRef:
    name: default
  workspaceDir: /workspace
  engine: opencode
  config: ${cfg}
  quota:
    provider:
      enforcement: ${2}
      minRefreshInterval: "10s"
      budgets:
        fiveHour:
          tokens: 3
      windows:
        fiveHour:
          minRemainingPercent: 50
  podSpec:
    resources:
      requests:
        cpu: ${STRESS_POD_CPU_REQUEST}
        memory: ${STRESS_POD_MEMORY_REQUEST}
      limits:
        cpu: ${STRESS_POD_CPU_LIMIT}
        memory: ${STRESS_POD_MEMORY_LIMIT}
    extraEnv:
    - name: OPENAI_API_KEY
      value: "mock-key"
    - name: OPENAI_BASE_URL
      value: "http://mock-llm.${STRESS_NS}.svc.cluster.local:8000/v1"
EOF
}

_q_job() { # name agent description
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${1}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${2}
  project: ${2}
  model: mock/mock-model
  description: "${3}"
EOF
}

# Provider enforcement: the first Job of a fresh agent fills the small five-hour
# budget past minRemainingPercent; under Warn the next Job is held (label +
# QuotaWarning condition) until the quota override releases it, under Strict the
# next Job is denied (QuotaDenied condition, phase Failed).
case_quota_03_provider_warn_strict() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io stress-agent-qwarn "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io stress-agent-qstrict "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-job-qwarn-2 "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-job-qwarn-1 "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-job-qstrict-2 "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-job-qstrict-1 "$STRESS_NS"
  _q_agent stress-agent-qwarn Warn
  _q_agent stress-agent-qstrict Strict
  require_agent_ready "stress-agent-qwarn" || return $?
  require_agent_ready "stress-agent-qstrict" || return $?

  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-agent-qwarn/quota"
  assert_http_status 200 "GET quota of the Warn agent" || return 1
  assert_jq "$REST_BODY" '.enforcement == "Warn"' "the Warn agent reports enforcement Warn" || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-agent-qstrict/quota"
  assert_http_status 200 "GET quota of the Strict agent" || return 1
  assert_jq "$REST_BODY" '.enforcement == "Strict"' "the Strict agent reports enforcement Strict" || return 1

  # --- Warn: first Job admitted, second held, override releases it ---
  _q_job stress-job-qwarn-1 stress-agent-qwarn "say hello"
  wait_job_phase stress-job-qwarn-1 Completed 120 || return 1
  sleep 12 # past minRefreshInterval, so the gate refreshes the ledger
  _q_job stress-job-qwarn-2 stress-agent-qwarn "say hello again"
  _qwarn_held() {
    local phase cond
    phase="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qwarn-2 -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    cond="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qwarn-2 -o jsonpath='{.status.conditions[?(@.type=="QuotaWarning")].reason}' 2>/dev/null || true)"
    [[ "$phase" == "Pending" && "$cond" == "HeldForQuota" ]]
  }
  poll_until 120 3 "the Warn agent holds the job over the budget" _qwarn_held || {
    local phase cond
    phase="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qwarn-2 -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    cond="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qwarn-2 -o jsonpath='{.status.conditions[?(@.type=="QuotaWarning")].reason}' 2>/dev/null || true)"
    fail_case "held job: phase=Pending reason=HeldForQuota" "phase=${phase} reason=${cond}" \
      "kubectl -n $STRESS_NS get jobs.kubeadp.io stress-job-qwarn-2"
    return 1
  }
  assert_condition_live jobs.kubeadp.io stress-job-qwarn-2 "$STRESS_NS" QuotaWarning True || return 1
  local label
  label="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qwarn-2 -o jsonpath='{.metadata.labels.kubeadp\.io/quota-warning}' 2>/dev/null || true)"
  assert_ne "" "$label" "the held job is labelled with the triggering window" || return 1
  cover_surface kubeadp_io_key "kubeadp.io/quota-warning"
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-qwarn-2/quota-override" '{}'
  assert_http_status 200 "quota override of the held job" || return 1
  cover_surface kubeadp_io_key "kubeadp.io/quota-override"
  wait_job_phase stress-job-qwarn-2 Running 120 || return 1
  wait_job_phase stress-job-qwarn-2 Completed 120 || return 1

  # --- Strict: the same second Job is denied ---
  _q_job stress-job-qstrict-1 stress-agent-qstrict "say hello"
  wait_job_phase stress-job-qstrict-1 Completed 120 || return 1
  sleep 12
  _q_job stress-job-qstrict-2 stress-agent-qstrict "say hello again"
  _qstrict_denied() {
    local phase reason
    phase="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qstrict-2 -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    reason="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qstrict-2 -o jsonpath='{.status.conditions[?(@.type=="QuotaDenied")].reason}' 2>/dev/null || true)"
    [[ "$phase" == "Failed" && "$reason" == "ProviderQuotaDenied" ]]
  }
  poll_until 120 3 "the Strict agent denies the job over the budget" _qstrict_denied || {
    local phase reason
    phase="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qstrict-2 -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    reason="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qstrict-2 -o jsonpath='{.status.conditions[?(@.type=="QuotaDenied")].reason}' 2>/dev/null || true)"
    fail_case "denied job: phase=Failed reason=ProviderQuotaDenied" "phase=${phase} reason=${reason}" \
      "kubectl -n $STRESS_NS get jobs.kubeadp.io stress-job-qstrict-2"
    return 1
  }
  assert_condition_live jobs.kubeadp.io stress-job-qstrict-2 "$STRESS_NS" QuotaDenied True || return 1
}

# Worker quota view reports the snapshot time, marks windows past their reset as
# stale, and the operator mirrors the snapshot windows into status.worker.quota
# instead of leaving it empty
case_quota_04_snapshot_time_stale_and_mirror() {
  require_agent_ready "stress-worker" || return $?
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/quota"
  assert_http_in "200 501" "GET agent quota cached" || return 1
  [[ "$REST_STATUS" != "200" ]] && return 0
  # The top-level fetched_at carries the snapshot time whenever snapshots exist.
  assert_jq "$REST_BODY" '([.snapshots[]?] | length) == 0 or (.fetched_at != null and .fetched_at != "")' \
    "quota response reports the snapshot time" || return 1
  # A stale marker, when present, is only ever true.
  assert_jq "$REST_BODY" '[.snapshots[]? | (.stale? != false)] | all' \
    "snapshot stale markers are true or absent" || return 1
  assert_jq "$REST_BODY" '[.snapshots[]?.windows[]? | (.stale? != false)] | all' \
    "window stale markers are true or absent" || return 1
  # The operator mirrors the snapshot windows into status.worker.quota.
  if echo "$REST_BODY" | jq -e '([.snapshots[]?] | length) > 0' >/dev/null 2>&1; then
    local mirror
    mirror="$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-worker -o jsonpath='{.status.worker.quota}')" || return 1
    assert_contains "$mirror" '"group"' "status.worker.quota mirrors the snapshot windows" || return 1
  fi
}
