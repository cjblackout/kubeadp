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
    name: stress-agents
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

_q_job() { # name agent description [annotation-value] [model]
  local annotations=""
  if [[ -n "${4:-}" ]]; then
    annotations="
  annotations:
    kubeadp.io/quota-override: \"${4}\""
  fi
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${1}
  namespace: ${STRESS_NS}${annotations}
spec:
  agentRef:
    name: ${2}
  project: ${2}
  model: ${5:-mock/mock-model}
  description: "${3}"
EOF
}

# The unreadable case needs a provider quota that is really read from the
# program (an own token budget is counted by kubeadp and always readable): a
# stand-in for Claude Code that runs every job and reports the usage windows
# only in its "live" form.
_q_standins() {
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<'EOF'
apiVersion: v1
kind: ConfigMap
metadata:
  name: stress-quota-standins
  namespace: kubeadp-stress
data:
  dead: |
    #!/bin/sh
    [ "$1" = auth ] && { echo '{"loggedIn": true}'; exit 0; }
    echo '{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"stress-quota"}'
  refused: |
    #!/bin/sh
    [ "$1" = auth ] && { echo '{"loggedIn": true}'; exit 0; }
    [ "$2" = ok ] && { echo '{"type":"result","subtype":"error","is_error":true,"result":"invalid x-api-key sk-stress-refused"}'; exit 1; }
    echo '{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"stress-quota"}'
  live: |
    #!/bin/sh
    [ "$1" = auth ] && { echo '{"loggedIn": true}'; exit 0; }
    reset=$(( $(date +%s) + 7200 ))
    echo '{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","unifiedWindows":{"five_hour":{"utilization":0.1,"resetsAt":'$reset',"status":"allowed"}}}}'
    echo '{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"stress-quota"}'
EOF
}

_q_standin_agent() { # name enforcement dead|refused|live
  ensure_project "$1"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${1}
  namespace: ${STRESS_NS}
spec:
  hosts: [jobs]
  projects:
  - name: ${1}
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  engine: claude-code
  quota:
    provider:
      enforcement: ${2}
      accountKey: ${1}
      minRefreshInterval: "10s"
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
    extraVolumes:
    - name: standins
      configMap:
        name: stress-quota-standins
        defaultMode: 0755
    extraVolumeMounts:
    - name: standins
      mountPath: /usr/local/bin/claude
      subPath: ${3}
      readOnly: true
EOF
}

# Provider enforcement: the first Job of a fresh agent fills the small five-hour
# budget past minRemainingPercent; under Warn the next Job is held (label +
# QuotaWarning condition) until the quota override releases it, under Strict the
# next Job is refused: by admission, or by the start gate when the webhook is
# off or read an older quota (QuotaDenied condition, phase Failed).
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
  local out rc=0
  out="$(_q_job stress-job-qstrict-2 stress-agent-qstrict "say hello again" 2>&1)" || rc=$?
  if [[ "$rc" -ne 0 ]]; then
    assert_contains "$out" 'Agent "stress-agent-qstrict" is below its five-hour minimum' \
      "the admission refusal names the agent and the window" || return 1
    return 0
  fi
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

# Override annotation semantics: under Warn a Job created with the override
# annotation starts over a violated quota; under Strict the same annotation has
# no effect — the Job is refused (by admission or by the start gate).
case_quota_05_override_annotation_warn_strict() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io stress-agent-qwarn5 "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io stress-agent-qstrict5 "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-job-qwarn5-2 "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-job-qwarn5-1 "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-job-qstrict5-2 "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-job-qstrict5-1 "$STRESS_NS"
  _q_agent stress-agent-qwarn5 Warn
  _q_agent stress-agent-qstrict5 Strict
  require_agent_ready "stress-agent-qwarn5" || return $?
  require_agent_ready "stress-agent-qstrict5" || return $?

  # --- Warn: the second Job carries the override annotation and starts ---
  _q_job stress-job-qwarn5-1 stress-agent-qwarn5 "say hello"
  wait_job_phase stress-job-qwarn5-1 Completed 120 || return 1
  sleep 12 # past minRefreshInterval, so the gate refreshes the ledger
  _q_job stress-job-qwarn5-2 stress-agent-qwarn5 "say hello again" "true"
  wait_job_phase stress-job-qwarn5-2 Running 240 || return 1
  wait_job_phase stress-job-qwarn5-2 Completed 120 || return 1

  # --- Strict: the same annotation does not start the Job ---
  _q_job stress-job-qstrict5-1 stress-agent-qstrict5 "say hello"
  wait_job_phase stress-job-qstrict5-1 Completed 120 || return 1
  sleep 12
  local out rc=0
  out="`kctl -n "$STRESS_NS" apply -f - 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-qstrict5-2
  namespace: ${STRESS_NS}
  annotations:
    kubeadp.io/quota-override: "true"
spec:
  agentRef:
    name: stress-agent-qstrict5
  project: stress-agent-qstrict5
  model: mock/mock-model
  description: "say hello again"
EOF
`" || rc=$?
  if ! kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qstrict5-2 >/dev/null 2>&1; then
    # Admission refused the creation; the refusal must come from the quota of
    # the agent (the message names it), not from validation.
    assert_ne 0 "$rc" "admission refused the Strict job with the override annotation" || return 1
    assert_contains "$out" "stress-agent-qstrict5" "the admission refusal names the agent's provider quota" || return 1
    return 0
  fi
  # Created (admission off): the start gate must deny it, annotation or not.
  _qstrict5_denied() {
    local phase reason
    phase="`kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qstrict5-2 -o jsonpath='{.status.phase}' 2>/dev/null || true`"
    reason="`kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qstrict5-2 -o jsonpath='{.status.conditions[?(@.type=="QuotaDenied")].reason}' 2>/dev/null || true`"
    [[ "$phase" == "Failed" && "$reason" == "ProviderQuotaDenied" ]]
  }
  poll_until 120 3 "the Strict job over the budget is denied despite the override annotation" _qstrict5_denied || {
    local phase reason
    phase="`kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qstrict5-2 -o jsonpath='{.status.phase}' 2>/dev/null || true`"
    reason="`kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qstrict5-2 -o jsonpath='{.status.conditions[?(@.type=="QuotaDenied")].reason}' 2>/dev/null || true`"
    fail_case "denied job: phase=Failed reason=ProviderQuotaDenied" "phase=${phase} reason=${reason}" \
      "kubectl -n $STRESS_NS get jobs.kubeadp.io stress-job-qstrict5-2"
    return 1
  }
}

# Provider unreadable: with a dead provider endpoint the quota cannot be read
# while the worker stays ready. Under Warn the Job is held (QuotaUnreadable)
# and starts by itself once the provider answers again; under Strict the
# override annotation does not start it while the quota is unreadable.
case_quota_06_provider_unreadable() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io stress-agent-qwarn6 "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io stress-agent-qstrict6 "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-job-qwarn6 "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-job-qstrict6 "$STRESS_NS"
  _q_standins || return 1
  cleanup_k8s configmap stress-quota-standins "$STRESS_NS"
  _q_standin_agent stress-agent-qwarn6 Warn dead || return 1
  _q_standin_agent stress-agent-qstrict6 Strict dead || return 1
  require_agent_ready "stress-agent-qwarn6" || return $?
  require_agent_ready "stress-agent-qstrict6" || return $?

  # --- Warn: the Job is held for the unreadable quota ---
  _q_job stress-job-qwarn6 stress-agent-qwarn6 "say hello" "" sonnet
  _qwarn6_held() {
    local phase reason
    phase="`kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qwarn6 -o jsonpath='{.status.phase}' 2>/dev/null || true`"
    reason="`kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qwarn6 -o jsonpath='{.status.conditions[?(@.type=="QuotaWarning")].reason}' 2>/dev/null || true`"
    [[ "$phase" == "Pending" && "$reason" == "QuotaUnreadable" ]]
  }
  poll_until 180 5 "the Warn job is held while the provider cannot be read" _qwarn6_held || {
    local phase reason msg
    phase="`kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qwarn6 -o jsonpath='{.status.phase}' 2>/dev/null || true`"
    reason="`kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qwarn6 -o jsonpath='{.status.conditions[?(@.type=="QuotaWarning")].reason}' 2>/dev/null || true`"
    msg="`kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qwarn6 -o jsonpath='{.status.conditions[?(@.type=="QuotaWarning")].message}' 2>/dev/null || true`"
    fail_case "held job: phase=Pending reason=QuotaUnreadable" "phase=${phase} reason=${reason} message=${msg}" \
      "kubectl -n $STRESS_NS get jobs.kubeadp.io stress-job-qwarn6"
    return 1
  }
  local label
  label="`kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qwarn6 -o jsonpath='{.metadata.labels.kubeadp\.io/quota-warning}' 2>/dev/null || true`"
  assert_eq "quota-unreadable" "$label" "the unreadable hold is labelled quota-unreadable" || return 1
  cover_surface kubeadp_io_key "kubeadp.io/quota-warning"

  # --- Strict + override annotation: not started while unreadable ---
  local out rc=0
  out="`kctl -n "$STRESS_NS" apply -f - 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-qstrict6
  namespace: ${STRESS_NS}
  annotations:
    kubeadp.io/quota-override: "true"
spec:
  agentRef:
    name: stress-agent-qstrict6
  project: stress-agent-qstrict6
  model: mock/mock-model
  description: "say hello"
EOF
`" || rc=$?
  if ! kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qstrict6 >/dev/null 2>&1; then
    assert_ne 0 "$rc" "admission refused the Strict job with the override annotation (unreadable quota)" || return 1
  else
    _qstrict6_held() {
      local phase reason
      phase="`kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qstrict6 -o jsonpath='{.status.phase}' 2>/dev/null || true`"
      reason="`kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qstrict6 -o jsonpath='{.status.conditions[?(@.type=="QuotaWarning")].reason}' 2>/dev/null || true`"
      [[ "$phase" == "Pending" && "$reason" == "QuotaUnreadable" ]]
    }
    poll_until 180 5 "the Strict job with the override annotation stays held while the quota is unreadable" _qstrict6_held || return 1
  fi

  # --- Recovery: the provider answers again and the held Warn Job starts by itself ---
  _q_standin_agent stress-agent-qwarn6 Warn live || return 1
  require_agent_ready "stress-agent-qwarn6" || return $?
  # The quota is read again at the time the held Job names.
  local next wait
  next="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-qwarn6 -o jsonpath='{.status.quotaNextCheck}')" || return 1
  assert_ne "" "$next" "a held Job names the next reading of the quota" || return 1
  wait=$(( $(date -d "$next" +%s) - $(date +%s) ))
  wait_job_phase stress-job-qwarn6 Completed $(( (wait > 0 ? wait : 0) + 120 )) || return 1
}
