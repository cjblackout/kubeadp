#!/usr/bin/env bash
# Area C: Jobs (mock LLM RUN/TOOL, endpoints, actions, concurrency, timeout, lost)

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
  project: stress-worker
  model: mock/mock-model
  description: 'RUN: echo "hello stress" > stress.txt'
EOF
  wait_job_phase "stress-job-simple" "Completed" 120 || return 1
}

# Verify Job REST endpoints (diff, files, cat, logs, events, todo, export)
case_jobs_02_rest_endpoints() {
  local ep
  for ep in "" "/logs" "/diff" "/files" "/events" "/todo"; do
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-simple${ep}"
    assert_http_in "200 204" "GET job endpoint $ep" || return 1
  done
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-simple"
    assert_jq "$REST_BODY" '.name == "stress-job-simple"' "the job detail names the job" || return 1
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-simple/logs"
    assert_http_status 200 "GET job logs" || return 1
    assert_contains "$REST_BODY" '"type":"complete"' "the log stream of a finished job ends" || return 1
    assert_not_contains "$REST_BODY" "hello stress" "the log leaves the transcript out" || return 1
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-simple/job-log?format=json"
    assert_http_status 200 "GET job transcript" || return 1
    assert_contains "$REST_BODY" "hello stress" "the transcript carries the job's command" || return 1
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-simple/files"
    assert_http_status 200 "GET job files" || return 1
    assert_contains "$REST_BODY" "stress.txt" "the file the job wrote is listed" || return 1
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-simple/events"
    assert_http_status 200 "GET job events" || return 1
    assert_contains "$REST_BODY" "event: status" "the event stream carries the status" || return 1
    assert_contains "$REST_BODY" '"status":"done"' "the event stream of a finished job says done" || return 1
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-simple/todo"
    assert_http_status 200 "GET job todo" || return 1
    assert_jq "$REST_BODY" 'type == "array" or type == "object"' "the todo endpoint returns JSON" || return 1
    # The file is not committed: an export needs a commit message.
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-simple/export?format=patch"
    assert_http_status 400 "export of uncommitted work without a message" || return 1
    assert_contains "$REST_BODY" "export_uncommitted" "the refusal names the reason" || return 1
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-simple/export?format=patch&message=stress"
    assert_http_status 200 "export with a commit message" || return 1
    assert_contains "$REST_BODY" "hello stress" "the patch carries the change of the job" || return 1
  fi
}

# Verify Job actions (retry accepted for finished job, 404 for non-existent job)
_simple_job_started_at() {
  kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-simple -o jsonpath='{.status.worker.startedAt}' 2>/dev/null || true
}
_simple_job_ran_again() {
  local now
  now="$(_simple_job_started_at)"
  [[ -n "$now" && "$now" != "$1" ]] && _check_job_phase stress-job-simple Completed
}
case_jobs_03_actions_and_annotations() {
  local before
  before="$(_simple_job_started_at)"
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-simple/retry" '{"prompt":"retry check"}'
  assert_http_in "200 202" "POST job retry on finished job" || return 1
  # The retried job holds a slot of the agent; it ends before the next case.
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    poll_until 150 2 "the retried job ran again and ended" _simple_job_ran_again "$before" || {
      fail_case "retried job Completed with a new start" "started $(_simple_job_started_at), before ${before}" stress-job-simple
      return 1
    }
  fi
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-nonexistent-$$/retry" '{"prompt":"retry check"}'
  assert_http_status "404" "POST job retry on non-existent job" || return 1
}

_count_worker_running() {
  kctl -n "$STRESS_NS" get jobs.kubeadp.io -o json 2>/dev/null \
    | jq --arg agent "stress-worker" '[.items[] | select(.spec.agentRef.name == $agent and .status.worker.status == "running")] | length'
}

_third_job_queued_at_capacity() {
  local phase reason
  phase="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-q-3 -o jsonpath='{.status.phase}' 2>/dev/null || true)"
  reason="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-q-3 -o jsonpath='{.status.conditions[?(@.type=="Queued")].reason}' 2>/dev/null || true)"
  [[ "$phase" == "Queued" && "$reason" == "AgentAtCapacity" ]]
}

# Verify concurrency limit (maxConcurrentJobs=2) queues the 3rd job and that
# never more than the limit of worker jobs run at once.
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
  project: stress-worker
  model: mock/mock-model
  timeout: "20s"
  description: "SLOW queue test ${i}"
EOF
  done
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    wait_job_phase "stress-job-q-1" "Running" 90 || return 1
    wait_job_phase "stress-job-q-2" "Running" 90 || return 1
    poll_until 60 2 "the third job waits with AgentAtCapacity" _third_job_queued_at_capacity || {
      local phase reason
      phase="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-q-3 -o jsonpath='{.status.phase}' 2>/dev/null || true)"
      reason="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-q-3 -o jsonpath='{.status.conditions[?(@.type=="Queued")].reason}' 2>/dev/null || true)"
      fail_case "third job Queued with reason AgentAtCapacity" "phase=${phase} reason=${reason}" \
        "kubectl -n $STRESS_NS get jobs.kubeadp.io stress-job-q-3"
      return 1
    }
    # sample the running count while the first two jobs hold their slots: it
    # must never exceed maxConcurrentJobs (2) of stress-worker
    local n
    for _ in 1 2 3 4 5 6; do
      n="$(_count_worker_running)"
      if [[ "$n" =~ ^[0-9]+$ ]] && (( n > 2 )); then
        fail_case "at most 2 worker jobs running on stress-worker" "${n} running" \
          "kubectl -n $STRESS_NS get jobs.kubeadp.io -o json"
        return 1
      fi
      sleep 3
    done
  fi
  wait_job_phase "stress-job-q-1" "Completed" 90 || return 1
  wait_job_phase "stress-job-q-2" "Completed" 90 || return 1
  wait_job_phase "stress-job-q-3" "Completed" 120 || return 1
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
  project: stress-worker
  model: mock/mock-model
  timeout: "10s"
  description: "SLOW timeout test"
EOF
  wait_job_phase "stress-job-timeout" "Completed" 60 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local stopped
    stopped="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-timeout -o jsonpath='{.status.conditions[?(@.type=="Stopped")].reason}' 2>/dev/null || true)"
    assert_eq "Timeout" "$stopped" "a timed-out job stops with reason Timeout" || return 1
  fi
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
  project: stress-worker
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
  project: stress-worker
  model: mock/mock-model
  description: "SLOW45 persistent restart"
EOF
  # the worker must hold the job before it is killed, otherwise it is only submitted afterwards
  poll_until 60 2 "stress-job-lost running on the worker" _check_worker_job_running "stress-job-lost" || return 1
  local job_id
  job_id="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-lost -o jsonpath='{.status.jobId}' 2>/dev/null || true)"
  kctl -n "$STRESS_NS" delete pod -l "kubeadp.io/agent=stress-worker" >/dev/null 2>&1 || true
  wait_agent_ready "stress-worker" 120 || return 1
  # The job goes on after the restart and ends with a result.
  wait_job_phase "stress-job-lost" "Completed" 120 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local worker_status
    worker_status="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-lost -o jsonpath='{.status.worker.status}' 2>/dev/null || true)"
    assert_eq "done" "$worker_status" "the job finishes its work after the restart" || return 1
    assert_eq "$job_id" "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-lost -o jsonpath='{.status.jobId}')" \
      "the Job keeps its worker job after the restart" || return 1
  fi
}

# Job created targeting an orchestrator Agent is rejected with 422
case_jobs_12_wrong_role_rejected() {
  ensure_orchestrator "stress-orch" "stress-team" || return $?
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs" \
    '{"name":"stress-job-on-orch","agentRef":{"name":"stress-orch"},"project":"stress-orch","model":"mock/mock-model","description":"hi"}'
  assert_http_status "422" "Job on orchestrator must be rejected with 422" || return 1
}

# Job on Agent with non-default workspaceDir (/ws) succeeds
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
  project: stress-worker-ws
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
  project: stress-worker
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

# A Job referencing a missing Agent fails with reason AgentNotFound (not retried forever)
case_jobs_15_missing_agent_fails_with_not_found() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-job-gone "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-gone
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-agent-that-does-not-exist
  project: stress-worker
  model: mock/mock-model
  description: "should fail with AgentNotFound"
EOF
  wait_job_phase "stress-job-gone" "Failed" 90 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local reason message
    reason="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-gone -o jsonpath='{.status.conditions[?(@.type=="Ready")].reason}')"
    message="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-gone -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')"
    assert_eq "AgentNotFound" "$reason" "Missing Agent Job must set Ready reason AgentNotFound" || return 1
    assert_contains "$message" "stress-agent-that-does-not-exist" "Missing Agent Job message must name the Agent" || return 1
  fi
}

# submitting an agentRef Job must result in exactly one worker job: the worker
# job's idempotency key is the Job's UID, so a restart or retry of the submit
# cannot create a second worker job. We prove the key is present in the worker's
# job list and equals the submitting Job's UID.
case_jobs_29_no_duplicate_worker_job() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local agent="stress-worker-ka291" job="stress-job-ka291"
  cleanup_init
  trap cleanup_run RETURN
  # Cleaned up in reverse order: a Team is only deleted after its members.
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$agent" "$STRESS_NS"

  local cfg
  cfg=`mock_config`
  ensure_team "stress-agents"
  ensure_project "$agent"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${agent}
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: ${agent}
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  persistence:
    sessions:
      size: 256Mi
    workspace:
      size: 1Gi
  engine: opencode
  config: ${cfg}
  maxConcurrentJobs: 2
EOF
  wait_agent_ready "$agent" 120 || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${agent}
  project: ${agent}
  model: mock/mock-model
  description: 'RUN: echo "ka291" > ka291.txt'
EOF
  wait_job_phase "$job" "Running" 120 || return 1

  local uid jobid
  uid=`kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.metadata.uid}'`
  jobid=`kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.jobId}'`
  [[ -n "$uid" && -n "$jobid" ]] || { CASE_FAIL_REASON="Job ${job} has no uid/jobId"; return 1; }

  # End-to-end proof of the exact link: the worker's job list carries the
  # idempotency key, and it equals the submitting Job's UID, so a retried submit
  # cannot create a second worker job for this Job.
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/${agent}/worker/jobs"
  assert_http_status "200" "GET worker job list" || return 1
  local key
  key=`printf '%s' "$REST_BODY" | jq -r --arg id "$jobid" '.[] | select(.job_id==$id) | .idempotency_key' 2>/dev/null`
  assert_eq "$uid" "$key" "worker job idempotency_key must equal the Job UID" || return 1

  wait_job_phase "$job" "Completed" 150 || return 1
}

# With maxConcurrentJobs=1 the second Job waits in the queue; when the first one
# frees the slot, the second one starts.
case_jobs_16_worker_parallel_limit_keeps_job_pending() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io "stress-worker-par" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "stress-job-par-a" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "stress-job-par-b" "$STRESS_NS"
  ensure_project "stress-worker-par"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-worker-par
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: stress-worker-par
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  engine: opencode
  config: $(mock_config)
  maxConcurrentJobs: 1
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
  wait_agent_ready "stress-worker-par" 180 || return 1
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-par-a
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker-par
  project: stress-worker-par
  model: mock/mock-model
  timeout: "25s"
  description: "SLOW parallel limit first"
EOF
  # hold the single worker slot before the second Job is submitted
  wait_job_phase "stress-job-par-a" "Running" 90 || return 1
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-par-b
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker-par
  project: stress-worker-par
  model: mock/mock-model
  timeout: "25s"
  description: "SLOW parallel limit second"
EOF
  # the agent is full: the second Job waits in the queue and names the limit
  wait_job_phase "stress-job-par-b" "Queued" 60 || return 1
  assert_eq "AgentAtCapacity" \
    "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-par-b -o jsonpath='{.status.conditions[?(@.type=="Queued")].reason}')" \
    "the waiting Job names the limit" || return 1
  # the first Job times out and frees the slot; the second one must then start
  wait_job_phase "stress-job-par-a" "Completed" 90 || return 1
  wait_job_phase "stress-job-par-b" "Running" 150 || return 1
  wait_job_phase "stress-job-par-b" "Completed" 90 || return 1
}

# A Job and the job template of a CronJob need an Agent; a Job never gets a pod of its own
case_jobs_30_runs_only_on_an_agent() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s cronjobs.kubeadp.io stress-cron-no-agent "$STRESS_NS"
  local out
  if out="$(kctl -n "$STRESS_NS" create --dry-run=server -f - 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-no-agent
spec:
  project: stress-worker
  model: mock/mock-model
  description: "nobody runs this"
EOF
  )" && [[ "$STRESS_DRY_RUN" != "1" ]]; then
    fail_case "a Job without agentRef is refused" "accepted" "$out"
    return 1
  fi
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs" '{"name":"stress-job-no-agent","project":"stress-worker","description":"nobody runs this"}'
  assert_http_status "400" "POST job without agentRef" || return 1
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/cronjobs" '{"name":"stress-cron-no-agent","schedule":"0 0 31 2 *","project":"stress-worker","description":"nobody runs this"}'
  assert_http_status "400" "POST cron job without agentRef" || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    assert_contains "$out" "agentRef is required" "The API server names the missing field" || return 1
    out="$(kctl -n "$STRESS_NS" get pods -l kubeadp.io/job -o name)"
    assert_eq "" "$out" "No Job has a pod" || return 1
  fi
}

# Contexts of a Job: files, a whole ConfigMap and a URL are in the worktree but not in the diff
case_jobs_31_contexts_in_the_worktree() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-job-contexts "$STRESS_NS"
  cleanup_k8s configmaps stress-job-guides "$STRESS_NS"
  ensure_mock_llm && ensure_worker_agent "stress-worker" || return $?
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: ConfigMap
metadata:
  name: stress-job-guides
data:
  a.md: "guide a"
  b.md: "guide b"
---
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-contexts
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: "read the contexts"
  contexts:
  - name: rule
    type: Text
    text: "answer in one line"
  - name: note
    type: Text
    text: "note for the job"
    mountPath: notes/note.md
  - name: guides
    type: ConfigMap
    configMap:
      name: stress-job-guides
    mountPath: guides
  - name: models
    type: URL
    url:
      source: http://mock-llm.${STRESS_NS}.svc.cluster.local:8000/v1/models
    mountPath: models.json
EOF
  wait_job_phase "stress-job-contexts" "Completed" 120 || return 1
  local pair
  for pair in "notes/note.md=note for the job" "guides/a.md=guide a" "guides/b.md=guide b" "models.json=mock"; do
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-contexts/cat?path=${pair%%=*}"
    assert_http_status "200" "read ${pair%%=*}" || return 1
    [[ "$STRESS_DRY_RUN" == "1" ]] || assert_contains "$REST_BODY" "${pair#*=}" "content of ${pair%%=*}" || return 1
  done
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-contexts/diff"
  assert_http_in "200 204" "GET diff" || return 1
  [[ "$STRESS_DRY_RUN" == "1" ]] || assert_not_contains "$REST_BODY" "guide a" "Contexts are not changes of the job" || return 1
}

# A Job cannot place files outside its worktree or use a Secret its Agent does not use
case_jobs_32_contexts_refused() {
  cleanup_init
  trap cleanup_run RETURN
  ensure_mock_llm && ensure_worker_agent "stress-worker" || return $?
  local url="/api/v1/namespaces/${STRESS_NS}/jobs" reason
  local job='{"name":"%s","agentRef":{"name":"stress-worker"},"project":"stress-worker","model":"mock/mock-model","description":"hi","contexts":[%s]}'
  cleanup_k8s jobs.kubeadp.io stress-job-ctx-path "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-job-ctx-secret "$STRESS_NS"

  # A path outside the worktree: the job fails and names the cause.
  # shellcheck disable=SC2059
  rest_call admin POST "$url" "$(printf "$job" stress-job-ctx-path '{"type":"Text","text":"x","mountPath":"../outside.md"}')"
  assert_http_status "201" "POST stress-job-ctx-path" || return 1
  wait_job_phase stress-job-ctx-path "Failed" 60 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    reason="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-ctx-path -o jsonpath='{.status.conditions[?(@.type=="Ready")].reason}')"
    assert_eq "ContextError" "$reason" "stress-job-ctx-path fails with a context error" || return 1
  fi

  # A Secret the caller may not use: the API server refuses the job.
  # shellcheck disable=SC2059
  rest_call admin POST "$url" "$(printf "$job" stress-job-ctx-secret '{"type":"URL","mountPath":"a.json","url":{"source":"http://mock-llm:8000/v1/models","secretRef":{"name":"not-of-this-agent"}}}')"
  assert_http_status "422" "POST stress-job-ctx-secret" || return 1
  assert_contains "$REST_BODY" "credentials-policy" "the answer names the policy" || return 1
}

# fromPatch from a ConfigMap is applied before the job starts
case_jobs_33_patch_from_config_map() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-job-patch "$STRESS_NS"
  cleanup_k8s configmaps stress-job-patch "$STRESS_NS"
  ensure_mock_llm && ensure_worker_agent "stress-worker" || return $?
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: ConfigMap
metadata:
  name: stress-job-patch
data:
  change.patch: |
    diff --git a/from-patch.txt b/from-patch.txt
    new file mode 100644
    --- /dev/null
    +++ b/from-patch.txt
    @@ -0,0 +1 @@
    +patched
---
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-patch
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: "keep the patch"
  fromPatch:
    configMapKeyRef:
      name: stress-job-patch
      key: change.patch
EOF
  wait_job_phase "stress-job-patch" "Completed" 120 || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-patch/cat?path=from-patch.txt"
  assert_http_status "200" "read the patched file" || return 1
  [[ "$STRESS_DRY_RUN" == "1" ]] || assert_contains "$REST_BODY" "patched" "The patch is in the worktree"
}

# The compact record is not project work: it must not appear in the job diff
case_jobs_34_compact_record_not_in_diff() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-job-compact "$STRESS_NS"
  ensure_mock_llm && ensure_worker_agent "stress-worker" || return $?
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-compact
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: "compact the context"
EOF
  wait_job_phase "stress-job-compact" "Completed" 120 || return 1
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-compact/compact" ''
  assert_http_in "200 202" "POST compact" || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-compact/diff"
  assert_http_in "200 204" "GET diff after compact" || return 1
  [[ "$STRESS_DRY_RUN" == "1" ]] || assert_not_contains "$REST_BODY" ".engine-compact.json" "The compact record must not be part of the job diff"
}

# Pause stops a running job (log does not grow for 15s), resume continues and finishes
case_jobs_35_pause_stops_log_and_resumes_to_completion() {
  cleanup_init
  trap cleanup_run RETURN
  local name="stress-job-pause"
  cleanup_k8s jobs.kubeadp.io "$name" "$STRESS_NS"
  ensure_mock_llm && ensure_worker_agent "stress-worker" || return $?
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${name}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: 'RUN: sleep 60'
EOF
  wait_job_phase "$name" "Running" 90 || return 1
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi

  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs/${name}/pause" '{"pause":true}'
  assert_http_status "400" "a field the action does not have is refused" || return 1
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs/${name}/pause" ''
  assert_http_in "200 202" "pause running job (no body)" || return 1

  local worker_status=""
  for _ in $(seq 1 30); do
    worker_status="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath='{.status.worker.status}')"
    [[ "$worker_status" == "paused" ]] && break
    sleep 1
  done
  assert_eq "paused" "$worker_status" "job worker status becomes paused" || return 1

  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/${name}/job-log?plane=all"
  assert_http_status "200" "read log right after pause" || return 1
  local log_len_before=${#REST_BODY}

  sleep 15

  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/${name}/job-log?plane=all"
  assert_http_status "200" "read log 15s after pause" || return 1
  local log_len_after=${#REST_BODY}
  assert_eq "$log_len_before" "$log_len_after" "job log must not grow while paused for 15s" || return 1

  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs/${name}/pause" '{"paused":false}'
  assert_http_in "200 202" "resume paused job" || return 1

  wait_job_phase "$name" "Completed" 120 || return 1
}

# Reading the mock model's recorded requests (used by the compaction cases).
mock_reqs() {
  kctl -n "$STRESS_NS" exec deploy/mock-llm -- cat /tmp/reqs.jsonl 2>/dev/null || true
}

# A compaction of an ended OpenCode job followed by a retry with a prompt must
# make the conversation smaller and must carry the summary into the retry: the
# FIRST model request of the retry (whose opening context is the compact
# summary) must be smaller than the LAST request before the compaction and must
# contain that summary's text.
case_jobs_36_opencode_compact_makes_the_retry_start_from_the_summary() {
  cleanup_init
  trap cleanup_run RETURN
  local name="stress-job-compact-small"
  cleanup_k8s jobs.kubeadp.io "$name" "$STRESS_NS"
  ensure_mock_llm && ensure_worker_agent "stress-worker" || return $?
  # A long tool output gives the conversation enough history for the
  # compaction to visibly shrink it.
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${name}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: 'RUN: for i in \$(seq 1 300); do echo "line \$i padding padding padding padding"; done'
EOF
  wait_job_phase "$name" "Completed" 180 || return 1
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi

  # The last (largest conversation) request of the original run: the row with
  # the highest seq that is not a compaction-summary request.
  local before last_seq=0 last_bytes=0
  before="$(mock_reqs)"
  read -r last_seq last_bytes < <(printf '%s\n' "$before" | python3 -c '
import sys,json
rows=[json.loads(l) for l in sys.stdin if l.strip()]
r=[x for x in rows if not x.get("is_compact_summary")]
print("%s %s" % (r[-1]["seq"], r[-1]["bytes"]) if r else "0 0")
')
  assert_ne "0" "$last_seq" "the mock must have seen the job's model requests" || return 1
  assert_ne "0" "$last_bytes" "the original run must have a conversation to compact" || return 1

  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs/${name}/compact" ''
  assert_http_in "200 202" "POST compact on an OpenCode job" || return 1

  local compact_seen=0 row
  for _ in $(seq 1 90); do
    row="$(mock_reqs)"
    if printf '%s\n' "$row" | jq -es --argjson last "$last_seq" 'any(.[]; .is_compact_summary and .seq > $last)' >/dev/null; then
      compact_seen=1
      break
    fi
    sleep 2
  done
  assert_eq "1" "$compact_seen" "the OpenCode compaction must ask the model to write a summary" || return 1

  # Retry with a prompt: the first model request of the retry starts from the
  # compact summary, so it must be smaller than the last pre-compaction request
  # and must contain the summary text.
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs/${name}/retry" '{"prompt":"continue the work"}'
  assert_http_in "200 202" "POST retry with a prompt after compaction" || return 1

  local retry_first_bytes="" retry_first_summary="" retry_seen=0
  for _ in $(seq 1 90); do
    row="$(mock_reqs)"
    read -r retry_first_bytes retry_first_summary < <(printf '%s\n' "$row" | python3 -c "
import sys,json
rows=[json.loads(l) for l in sys.stdin if l.strip()]
after=[x for x in rows if x.get('seq',0)>$last_seq and not x.get('is_compact_summary')]
print('%s %s' % (after[0]['bytes'], after[0].get('has_summary',False)) if after else '')
")
    if [[ -n "$retry_first_bytes" ]]; then
      retry_seen=1
      break
    fi
    sleep 2
  done
  assert_eq "1" "$retry_seen" "the retry must send a model request after the compaction" || return 1
  if [[ -n "$retry_first_bytes" && "$retry_first_bytes" -ge "$last_bytes" ]]; then
    echo "expected the first retry request to be smaller than the last pre-compaction request (${retry_first_bytes}<${last_bytes})" >&2
    return 1
  fi
  assert_eq "True" "$retry_first_summary" "the first retry request must contain the compaction summary" || return 1
}

# A compaction is reported as failed, with the program's own text, when the
# summary the model returns does not match what the engine requires.
case_jobs_37_opencode_compact_failure_reports_the_program_text() {
  cleanup_init
  trap cleanup_run RETURN
  local name="stress-job-compact-fail"
  cleanup_k8s jobs.kubeadp.io "$name" "$STRESS_NS"
  ensure_mock_llm && ensure_worker_agent "stress-worker" || return $?
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${name}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: 'RUN: echo one && echo two WRONG_SUMMARY'
EOF
  wait_job_phase "$name" "Completed" 180 || return 1
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi

  # The WRONG_SUMMARY marker travels in the conversation into the compaction
  # request, so the mock answers with a short body and the action fails with the
  # text of the program.
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs/${name}/compact" ''
  assert_http_in "202 409" "POST compact" || return 1
  _compact_failed() {
    kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" \
      -o jsonpath='{.status.actions[?(@.type=="compact")].error}' 2>/dev/null | grep -q "did not match"
  }
  poll_until 180 2 "the compaction fails with the text of the program" _compact_failed || return 1
}

# A Job must name a Project (spec.project) attached to its Agent. Missing it is
# refused on create with the machine-readable code project_required.
case_jobs_40_project_required_rejected() {
  cleanup_init
  trap cleanup_run RETURN
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs" \
    '{"name":"stress-job-noproject","agentRef":{"name":"stress-worker"},"description":"no project"}'
  assert_http_status "400" "POST job without project must be refused" || return 1
  [[ "$STRESS_DRY_RUN" == "1" ]] || assert_contains "$REST_BODY" "project_required" "body carries project_required" || return 1
}

# Jobs, cron jobs and sessions name their model; without one the create is
# refused with the machine-readable code model_required.
case_jobs_48_model_required_rejected() {
  cleanup_init
  trap cleanup_run RETURN
  ensure_worker_agent "stress-worker"
  ensure_orchestrator "stress-orch"
  local base="/api/v1/namespaces/${STRESS_NS}" kind body
  for kind in jobs cronjobs agentsessions; do
    case "$kind" in
      jobs) body='{"name":"stress-nomodel","agentRef":{"name":"stress-worker"},"project":"stress-worker","description":"no model"}' ;;
      cronjobs) body='{"name":"stress-nomodel","schedule":"0 0 1 1 *","agentRef":{"name":"stress-worker"},"project":"stress-worker","description":"no model"}' ;;
      agentsessions) body='{"name":"stress-nomodel","agentName":"stress-orch","project":"stress-orch"}' ;;
    esac
    rest_call admin POST "$base/$kind" "$body"
    assert_http_status "400" "POST $kind without a model must be refused" || return 1
    [[ "$STRESS_DRY_RUN" == "1" ]] || assert_contains "$REST_BODY" "model_required" "$kind: body carries model_required" || return 1
  done
}

# A Job naming a Project that is not attached to its Agent is refused with
# project_not_attached (on a real, existing agent).
case_jobs_41_project_not_attached_rejected() {
  cleanup_init
  trap cleanup_run RETURN
  ensure_worker_agent "stress-worker"
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs" \
    '{"name":"stress-job-notattached","agentRef":{"name":"stress-worker"},"project":"stress-not-attached","model":"mock/mock-model","description":"not attached"}'
  assert_http_status "400" "POST job with a project not attached to the agent must be refused" || return 1
  [[ "$STRESS_DRY_RUN" == "1" ]] || assert_contains "$REST_BODY" "project_not_attached" "body carries project_not_attached" || return 1
}

# A suspended Agent (no pod, nothing is cloned) with one Project attached; the
# repositories of the Project are the further arguments.
_repo_agent() {
  local name="$1" repo
  shift
  cleanup_k8s agents.kubeadp.io "$name" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "$name" "$STRESS_NS"
  ensure_team "stress-agents"
  {
    cat <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: ${name}
  namespace: ${STRESS_NS}
spec:
  displayName: ${name}
EOF
    [[ $# -eq 0 ]] || echo "  repos:"
    for repo in "$@"; do
      printf '  - name: %s\n    git:\n      repository: https://example.invalid/%s.git\n' "$repo" "$repo"
    done
    cat <<EOF
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${name}
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: ${name}
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  suspend: true
EOF
  } | kctl -n "$STRESS_NS" apply -f - >/dev/null
}

# A Project with several repositories must name one in spec.repository, else the
# create is refused with repository_required (the repositories are listed).
case_jobs_42_repository_required_rejected() {
  cleanup_init
  trap cleanup_run RETURN
  _repo_agent stress-multi repo-a repo-b || return 1
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs" \
    "{\"name\":\"stress-job-multi\",\"agentRef\":{\"name\":\"stress-multi\"},\"project\":\"stress-multi\",\"model\":\"mock/mock-model\",\"description\":\"no repository\"}"
  assert_http_status "400" "POST job on a multi-repo project without repository must be refused" || return 1
  [[ "$STRESS_DRY_RUN" == "1" ]] || assert_contains "$REST_BODY" "repository_required" "body carries repository_required" || return 1
}

# Naming a repository that the Project does not have is refused with
# repository_unknown (also when it equals the Project name and the Project has
# repositories: the Project's own name is only the repository when it has none).
case_jobs_43_repository_unknown_rejected() {
  cleanup_init
  trap cleanup_run RETURN
  _repo_agent stress-owned repo-a || return 1
  # an unknown repository of the project
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs" \
    "{\"name\":\"stress-job-unk\",\"agentRef\":{\"name\":\"stress-owned\"},\"project\":\"stress-owned\",\"model\":\"mock/mock-model\",\"repository\":\"repo-zzz\",\"description\":\"unknown repository\"}"
  assert_http_status "400" "POST job naming an unknown repository must be refused" || return 1
  [[ "$STRESS_DRY_RUN" == "1" ]] || assert_contains "$REST_BODY" "repository_unknown" "body carries repository_unknown" || return 1
  # the Project name is no repository once the Project has repositories
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs" \
    "{\"name\":\"stress-job-self\",\"agentRef\":{\"name\":\"stress-owned\"},\"project\":\"stress-owned\",\"model\":\"mock/mock-model\",\"repository\":\"stress-owned\",\"description\":\"project name as repository\"}"
  assert_http_status "400" "POST job naming the Project name as repository with repos present must be refused" || return 1
  [[ "$STRESS_DRY_RUN" == "1" ]] || assert_contains "$REST_BODY" "repository_unknown" "body carries repository_unknown" || return 1
}

# A Project WITHOUT repositories is valid: its Jobs run on the empty repository
# named after the Project (spec.repository omitted).
case_jobs_44_project_without_repositories_runs() {
  cleanup_init
  trap cleanup_run RETURN
  local job="stress-job-norepo-$$"
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  ensure_mock_llm && ensure_worker_agent "stress-worker"
  # the attached stress-worker project is created without repositories
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: 'RUN: echo "norepo" > norepo.txt'
EOF
  wait_job_phase "$job" "Completed" 120 || return 1
}

# A Project name that collides with a repository name is only valid when the
# Project has no repositories: naming the Project's own name as the repository
# then resolves to the Project's empty repository and the create is accepted.
# (Once the Project has repositories the same name is rejected as
# repository_unknown, covered above, not as the empty repository.)
case_jobs_45_project_name_collides_with_repository() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-job-collide "$STRESS_NS"
  _repo_agent stress-collide || return 1
  # a project without repositories: its own name is its (empty) repository
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs" \
    "{\"name\":\"stress-job-collide\",\"agentRef\":{\"name\":\"stress-collide\"},\"project\":\"stress-collide\",\"model\":\"mock/mock-model\",\"repository\":\"stress-collide\",\"description\":\"project own name as repository\"}"
  assert_http_status "201" "naming the empty Project's own name as the repository is accepted" || return 1
}

# The job list reports the total per phase filter: the dashboard reads phase
# counts as limit=1 + total instead of counting the newest page
case_jobs_46_phase_totals() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  # The phase Completed only says that a run has ended: the state filter, which
  # the dashboard counts and lists by, tells the failed runs from the good ones.
  local state want
  for state in Completed Failed; do
    want="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io -o json | jq --arg s "$state" '
      [.items[] | (.status.worker.status // "") as $w
        | select($w != "killed")
        | if .status.phase == "Completed" and ($w | IN("failed", "incomplete", "self-terminated", "quota-exhausted", "lost"))
          then "Failed" else .status.phase end
        | select(. == $s)] | length')"
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs?state=${state}&limit=1"
    assert_http_status "200" "list the jobs in state ${state}" || return 1
    assert_eq "$(jq -r '.total' <<<"$REST_BODY")" "$want" "total of the jobs in state ${state}" || return 1
  done
  local completed_total
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs?phase=Completed&limit=1"
  assert_http_status "200" "list completed jobs with limit=1" || return 1
  assert_jq "$REST_BODY" '.total >= 1' "the completed total counts the finished job" || return 1
  assert_jq "$REST_BODY" '(.jobs | length) <= 1' "limit=1 bounds the page" || return 1
  completed_total="$(jq -r '.total' <<<"$REST_BODY")"
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs?limit=1"
  assert_http_status "200" "list all jobs with limit=1" || return 1
  assert_jq "$REST_BODY" '.total >= 1' "the unfiltered total counts jobs" || return 1
  local all_total
  all_total="$(jq -r '.total' <<<"$REST_BODY")"
  if [[ "$completed_total" -gt "$all_total" ]]; then
    fail_case "completed total <= unfiltered total" "$completed_total > $all_total" "phase totals stay within the overall total"
    return 1
  fi
}

# A Job deleted right after its start may not know its worker job yet. The worker
# job must end with it: left alone it would hold a slot of the agent.
case_jobs_47_delete_right_after_start_frees_slot() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local agent="stress-worker" i job pause uids=()
  for i in 1 2 3 4 5 6; do
    job="stress-delete-early-${i}"
    kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-delete-early-${i}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: 'RUN: sleep 60'
EOF
    uids+=("$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.metadata.uid}')")
    pause="$(awk -v i="$i" 'BEGIN { print i * 0.3 }')"
    sleep "$pause"
    kctl -n "$STRESS_NS" delete jobs.kubeadp.io "$job" --timeout=60s >/dev/null || {
      CASE_FAIL_REASON="Job ${job} could not be deleted"
      return 1
    }
  done
  local known
  known="$(printf '%s\n' "${uids[@]}" | jq -R . | jq -s .)"
  _no_early_worker_job_runs() {
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/${agent}/worker/jobs"
    [[ "$REST_STATUS" == "200" ]] && jq -e --argjson u "$known" \
      '[.[] | select(.idempotency_key as $k | $u | index($k)) | select(.status == "running")] | length == 0' \
      <<<"$REST_BODY" >/dev/null
  }
  poll_until 20 2 "no worker job of a deleted Job keeps running" _no_early_worker_job_runs || return 1
}

# A Job whose diff exceeds the 16 MiB served limit does not 502: the diff
# route answers 413 naming the limit, while the stat diff and the file list
# keep working
case_jobs_49_diff_above_served_limit_answers_413() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-bigdiff
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: 'RUN: head -c 17000000 /dev/zero | tr "\0" "a" > big.txt'
EOF
  wait_job_phase "stress-job-bigdiff" "Completed" 120 || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-bigdiff/diff"
  assert_http_status 413 "GET job diff above the served limit" || return 1
  assert_contains "$REST_BODY" "16 MiB" "the 413 names the served limit" || return 1
  assert_contains "$REST_BODY" "file list" "the 413 points at the file list" || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-bigdiff/diff?stat=true"
  assert_http_status 200 "GET job diff stat above the served limit" || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-bigdiff/files"
  assert_http_status 200 "GET job file list above the served limit" || return 1
  assert_contains "$REST_BODY" "big.txt" "the large file the job wrote is listed" || return 1
}
