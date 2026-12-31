#!/usr/bin/env bash
# Area: stress cases for job start and its failures: a start whose memory
# recall is slower than the operator's submit timeout is reported as
# AgentPreparing, binds exactly once, and the agent prepares the job once.
#
# This file uses backticks instead of the dollar-paren form for command
# substitution: the file is carried to the gate as a CI patch parameter, and
# the pipeline interprets the dollar-paren form in that parameter as a
# variable reference.

# The Ready reason (and message) of a job, read into _JOBS52_REASON and
# _JOBS52_MSG; succeeds while the reason is AgentPreparing.
_jobs52_read_ready_condition() {
  local name="$1"
  local rp='{.status.conditions[?(@.type=="Ready")].reason}'
  local mp='{.status.conditions[?(@.type=="Ready")].message}'
  _JOBS52_REASON=`kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath="$rp" 2>/dev/null`
  _JOBS52_MSG=`kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath="$mp" 2>/dev/null`
  [[ "$_JOBS52_REASON" == "AgentPreparing" ]]
}

# The agent's memory recall of a job takes 20 s (the mock sleeps on the
# __SLOW20__ marker in the recall query), longer than the operator's 15 s
# submit timeout: the first answer is always lost, the repeated requests with
# the same idempotency key must be answered at once (409, then idempotent)
# instead of each paying for a second full preparation, and the job must
# still bind exactly once.
case_jobs_52_agent_preparing_binds_once() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local job="stress-slow-recall"
  local bank="start-slow-bank"
  local jobid reqs

  ensure_memory_mock || return 1
  ensure_hindsight_agent || return 1
  memory_mock_reset || return 1

  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  cleanup_register "kctl -n '${STRESS_NS}' patch projects.kubeadp.io '${HINDSIGHT_PROJECT_A}' --type=merge -p '{\"spec\":{\"hindsight\":{\"bank\":null}}}' >/dev/null 2>&1 || true"

  # The job's bank: the project's hindsight bank (the agent has none).
  if ! kctl -n "$STRESS_NS" patch projects.kubeadp.io "$HINDSIGHT_PROJECT_A" --type=merge \
    -p "{\"spec\":{\"hindsight\":{\"bank\":\"${bank}\"}}}" >/dev/null; then
    return 1
  fi

  local j
  j="apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${HINDSIGHT_AGENT}
  project: ${HINDSIGHT_PROJECT_A}
  model: mock/mock-model
  description: 'RUN: echo slow-recall-probe __SLOW20__'
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$j" >/dev/null; then
    return 1
  fi

  # The first submit times out before the recall answers: the Job is Pending
  # and reports AgentPreparing (the agent prepares the job), not a raw error.
  if ! poll_until 60 2 "job ${job} reports AgentPreparing while Pending" \
    _jobs52_read_ready_condition "$job"; then
    fail_case "Ready condition reason AgentPreparing" "${_JOBS52_REASON:-<none>}" "job ${job} did not report AgentPreparing within 60 s"
    return 1
  fi
  assert_not_contains "$_JOBS52_MSG" "kubeadp api error" "the AgentPreparing message must not carry the raw error text" || return 1
  assert_not_contains "$_JOBS52_MSG" "context deadline" "the AgentPreparing message must not carry the raw error text" || return 1

  # The job binds (an idempotent or late-conflict answer lands) and completes.
  wait_job_phase "$job" "Completed" 150 || return 1
  jobid=`kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.jobId}' 2>/dev/null`
  assert_ne "" "$jobid" "the job must be bound to an agent job" || return 1

  # The agent prepared the job once: one recall for the first start, and the
  # repeated request may have started (and recalled) at most once before the
  # first claim landed. With the old behaviour every repeated request paid
  # for a full re-preparation (and the job never bound).
  reqs=`memory_mock_requests "$bank"`
  assert_jq "$reqs" \
    '([.[] | select(.path | endswith("/memories/recall"))] | length) as $n | $n >= 1 and $n <= 2' \
    "the agent recalls at most once per start attempt, not once per repeated request" || return 1
  return 0
}
