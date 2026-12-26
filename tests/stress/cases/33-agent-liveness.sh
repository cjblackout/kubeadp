#!/usr/bin/env bash
# Area: Liveness under load - three CPU-busy jobs on one agent must not make
# the liveness probe restart the container.

# Terminated occurrences of the agent's container since the run started.
# Counts every pod that ever carried the agent label, so a replacement pod
# does not hide an earlier restart.
_liveness_agent_restarts() {
  local agent="$1"
  kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${agent}" -o json 2>/dev/null |
    jq --argjson start "$STRESS_START_EPOCH" '[.items[].status.containerStatuses[]?
      | select(.lastState.terminated.finishedAt != null)
      | select(.lastState.terminated.finishedAt | fromdateiso8601 >= $start)] | length'
}

# One job that burns the agent container's CPU for about 45 wall-clock
# seconds: the mock LLM executes the shell command straight from the prompt.
_liveness_busy_job() {
  local name="$1" agent="$2"
  local desc='RUN: end=$((SECONDS+45)); while [ $SECONDS -lt $end ]; do :; done'
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${name}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${agent}
  project: ${agent}
  model: mock/mock-model
  timeout: "10m"
  description: '${desc}'
EOF
}

# Three CPU-busy jobs on one agent must not make the liveness probe restart
# the container: the liveness route answers from a dedicated thread, and the
# job processes run at a lower CPU priority (nice 10) than the daemon.
case_liveness_01_three_busy_jobs_no_restart() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  local agent="stress-liveness" i
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io "stress-liveness-job-1" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "stress-liveness-job-2" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "stress-liveness-job-3" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$agent" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "$agent" "$STRESS_NS"

  # A dedicated worker agent with the tight default CPU quota: three busy
  # loops saturate it while the jobs run.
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
  engine: opencode
  config: $(mock_config)
  maxConcurrentJobs: 3
  podSpec:
    resources:
      requests:
        cpu: ${STRESS_POD_CPU_REQUEST}
        memory: ${STRESS_POD_MEMORY_REQUEST}
      limits:
        cpu: ${STRESS_POD_CPU_LIMIT}
        # Three OpenCode programs at once: this case is about the CPU.
        memory: 3Gi
    extraEnv:
    - name: OPENAI_API_KEY
      value: "mock-key"
    - name: OPENAI_BASE_URL
      value: "http://mock-llm.${STRESS_NS}.svc.cluster.local:8000/v1"
EOF
  wait_agent_ready "$agent" 180 || return 1

  local before
  before="$(_liveness_agent_restarts "$agent")"
  [[ "$before" =~ ^[0-9]+$ ]] || return 1

  for i in 1 2 3; do
    _liveness_busy_job "stress-liveness-job-${i}" "$agent" || return 1
  done

  # All three must run at the same time: that is the load that used to kill
  # the container.
  wait_job_phase "stress-liveness-job-1" "Running" 120 || return 1
  wait_job_phase "stress-liveness-job-2" "Running" 120 || return 1
  wait_job_phase "stress-liveness-job-3" "Running" 120 || return 1

  # All three jobs must finish despite the saturated CPU quota.
  wait_job_phase "stress-liveness-job-1" "Completed" 420 || return 1
  wait_job_phase "stress-liveness-job-2" "Completed" 420 || return 1
  wait_job_phase "stress-liveness-job-3" "Completed" 420 || return 1

  local after
  after="$(_liveness_agent_restarts "$agent")"
  if [[ ! "$after" =~ ^[0-9]+$ ]] || (( after > before )); then
    fail_case "the agent container did not restart under three busy jobs" \
      "restarts before=${before} after=${after}" \
      "kubectl -n ${STRESS_NS} get pods -l kubeadp.io/agent=${agent}"
    return 1
  fi
  assert_eq "0" "$after" "agent container restarts since the run started"
}
