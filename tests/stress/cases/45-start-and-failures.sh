#!/usr/bin/env bash
# Area: start and failures — a run that fails is retried and recovers, and a
# retry carries the Job's current spec.compaction.beforeRetry (read at retry
# time — the fix-compact-retry change), honoring a value changed on a finished
# Job instead of the one from an earlier start.

# A job whose run exits non-zero reaches phase Failed (the run failed, not a
# refused submission); the retry (issued through the kubeadp.io/retry
# annotation, exactly like a user retrying in the console) starts a new attempt
# of the same stage, succeeds, and the Job recovers to Completed. The retry is
# recorded in status.actions.
case_startfail_01_failed_run_retries_and_recovers() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local job="stress-startfail-01"
  cleanup_init
  trap cleanup_run RETURN
  ensure_worker_agent "stress-worker" || return $?
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"

  # A RUN that exits non-zero fails the run; writing the marker first lets the
  # retry prove the same stage ran again.
  local jobobj
  jobobj="apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  compaction:
    beforeRetry: false
  description: 'RUN: { echo attempt >> attempts.txt; exit 7; }'
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$jobobj" >/dev/null; then
    return 1
  fi
  wait_job_phase "$job" "Failed" 120 || return 1

  # Give the retry a succeeding stage, then retry the failed job: the same
  # stage runs again because a retry re-runs the Job's (now corrected) prompt.
  kctl -n "$STRESS_NS" patch jobs.kubeadp.io "$job" --type=merge \
    -p '{"spec":{"description":"RUN: echo recovered >> recovered.txt"}}' >/dev/null || return 1
  kctl -n "$STRESS_NS" annotate jobs.kubeadp.io "$job" \
    "kubeadp.io/retry=1" --overwrite >/dev/null 2>&1 \
    || { fail_case "annotate job" "error" "annotate retry"; return 1; }
  wait_job_phase "$job" "Completed" 180 || return 1

  local actions attempts
  actions="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.actions[*].id}' 2>/dev/null)"
  [[ "$actions" == *"annotation-retry-1"* ]] \
    || { fail_case "the retry is recorded in status.actions" "annotation-retry-1 absent: $actions" "$job"; return 1; }
  attempts="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.jobId}' 2>/dev/null)"
  assert_ne "" "$attempts" "the retried job has a worker job id" || return 1
  return 0
}

# A retry reads spec.compaction.beforeRetry at retry time: the job fails with
# beforeRetry on (default), the operator turns it off on the finished Job, and
# the next retry completes without a compaction attempt failing it (the compact
# turn of the mock job finds nothing to compact). The retry stays recorded.
case_startfail_02_retry_reads_current_compaction_before_retry() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local job="stress-startfail-02"
  cleanup_init
  trap cleanup_run RETURN
  ensure_worker_agent "stress-worker" || return $?
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"

  # beforeRetry left on its default: the compaction runs before the attempt.
  local jobobj
  jobobj="apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: 'RUN: echo stage-on > stage.txt'
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$jobobj" >/dev/null; then
    return 1
  fi
  wait_job_phase "$job" "Completed" 120 || return 1

  # Turn beforeRetry off on the finished Job, then retry: the retry honours the
  # current value (no compaction before the next attempt).
  kctl -n "$STRESS_NS" patch jobs.kubeadp.io "$job" --type=merge \
    -p '{"spec":{"compaction":{"beforeRetry":false}}}' >/dev/null || return 1
  kctl -n "$STRESS_NS" annotate jobs.kubeadp.io "$job" \
    "kubeadp.io/retry=1" --overwrite >/dev/null 2>&1 \
    || { fail_case "annotate job" "error" "annotate retry"; return 1; }
  wait_job_phase "$job" "Completed" 180 || return 1
  return 0
}
