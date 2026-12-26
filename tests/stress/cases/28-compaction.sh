#!/usr/bin/env bash
# Area 28: Compaction set on an Agent is read live by the worker (reported on
# GET /api/v1/info under config.compaction) and a change is picked up without
# a pod restart (same pod uid, zero restarts). A field the engine does not
# apply raises the CompactionPartlySupported condition. An invalid
# kubeadp.io/retry-compact annotation starts no retry; once corrected the
# retry is processed.

case_compaction_live_values_and_retry_annotation() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  ensure_worker_agent "stress-compaction" "opencode" || return $?
  require_agent_ready "stress-compaction" || return $?
  cleanup_register "kubectl -n '$STRESS_NS' delete jobs.kubeadp.io stress-compaction-job --ignore-not-found >/dev/null 2>&1 || true"
  cleanup_register "kubectl -n '$STRESS_NS' delete agents.kubeadp.io stress-compaction --ignore-not-found >/dev/null 2>&1 || true"

  local pod pod_uid
  pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-compaction" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null)"
  [[ -n "$pod" ]] || { fail_case "stress-compaction pod" "empty" "get pod"; return 1; }
  pod_uid="$(kctl -n "$STRESS_NS" get pod "$pod" -o jsonpath='{.metadata.uid}' 2>/dev/null)"

  # First compaction value set. OpenCode applies auto/keepTokens/model;
  # thresholdTokens and instructions are not applied by it and must raise the
  # CompactionPartlySupported condition.
  kctl -n "$STRESS_NS" patch agents.kubeadp.io stress-compaction --type merge -p \
    '{"spec":{"compaction":{"auto":true,"thresholdTokens":8000,"keepTokens":2000,"model":"mock-compact-model","instructions":"keep open questions","beforeRetry":true}}}' \
    >/dev/null 2>&1 || { fail_case "stress-compaction patch" "error" "patch compaction"; return 1; }

  want_keep=2000 want_model="mock-compact-model"
  _compaction_info_ok() {
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-compaction/worker/info"
    [[ "$REST_STATUS" == "200" ]] || return 1
    printf '%s' "$REST_BODY" | jq -e \
      --argjson keep "$want_keep" --arg model "$want_model" '
        .config.compaction.auto == true and
        .config.compaction.threshold_tokens == 8000 and
        .config.compaction.keep_tokens == $keep and
        .config.compaction.model == $model and
        .config.compaction.instructions == "keep open questions" and
        .config.compaction.before_retry == true' >/dev/null 2>&1
  }
  poll_until 60 2 "compaction values live in worker info" _compaction_info_ok \
    || { fail_case "compaction values in worker info" "stale/absent" "GET agent worker info config.compaction"; return 1; }

  # The worker picked the values up live: same pod, no restart.
  local pod_uid_now restarts_now
  pod_uid_now="$(kctl -n "$STRESS_NS" get pod "$pod" -o jsonpath='{.metadata.uid}' 2>/dev/null)"
  restarts_now="$(kctl -n "$STRESS_NS" get pod "$pod" -o jsonpath='{.status.containerStatuses[?(@.name=="kubeadp-agent")].restartCount}' 2>/dev/null)"
  [[ "$pod_uid_now" == "$pod_uid" ]] || { fail_case "same pod uid" "$pod_uid_now" "compaction must not roll the pod"; return 1; }
  [[ "$restarts_now" == "0" ]] || { fail_case "0 restarts" "$restarts_now" "compaction must not restart the worker container"; return 1; }

  # The unsupported fields are reported as a condition.
  local cond_msg
  cond_msg="$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-compaction -o jsonpath='{.status.conditions[?(@.type=="CompactionPartlySupported")].message}' 2>/dev/null)"
  [[ "$cond_msg" == *"threshold tokens"* && "$cond_msg" == *"compaction instructions"* ]] \
    || { fail_case "CompactionPartlySupported names the unsupported fields" "${cond_msg:-absent}" "agent condition"; return 1; }

  # A second value set is picked up live as well.
  kctl -n "$STRESS_NS" patch agents.kubeadp.io stress-compaction --type merge -p \
    '{"spec":{"compaction":{"keepTokens":3000,"model":"mock-compact-model-2"}}}' \
    >/dev/null 2>&1 || { fail_case "stress-compaction second patch" "error" "patch compaction"; return 1; }
  want_keep=3000 want_model="mock-compact-model-2"
  poll_until 60 2 "second compaction values live in worker info" _compaction_info_ok \
    || { fail_case "second compaction values in worker info" "stale/absent" "GET agent worker info config.compaction"; return 1; }
  pod_uid_now="$(kctl -n "$STRESS_NS" get pod "$pod" -o jsonpath='{.metadata.uid}' 2>/dev/null)"
  restarts_now="$(kctl -n "$STRESS_NS" get pod "$pod" -o jsonpath='{.status.containerStatuses[?(@.name=="kubeadp-agent")].restartCount}' 2>/dev/null)"
  [[ "$pod_uid_now" == "$pod_uid" && "$restarts_now" == "0" ]] \
    || { fail_case "same pod, 0 restarts after the second change" "uid=${pod_uid_now} restarts=${restarts_now}" "compaction must not roll the pod"; return 1; }

  # A job for the retry-compact annotation checks.
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-compaction-job
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-compaction
  project: stress-compaction
  model: mock/mock-model
  description: 'RUN: echo "compact stress" > compact.txt'
EOF
  wait_job_phase "stress-compaction-job" "Completed" 120 || return 1

  local job_id_before
  job_id_before="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-compaction-job -o jsonpath='{.status.jobId}' 2>/dev/null)"

  # An invalid retry-compact annotation must not start a retry.
  kctl -n "$STRESS_NS" annotate jobs.kubeadp.io stress-compaction-job \
    "kubeadp.io/retry-compact=banana" "kubeadp.io/retry=1" --overwrite >/dev/null 2>&1 \
    || { fail_case "annotate job" "error" "annotate retry"; return 1; }
  _invalid_retry_refused() {
    [[ -n "$(kctl -n "$STRESS_NS" get events -o name --field-selector \
      "involvedObject.name=stress-compaction-job,reason=InvalidRetryCompact" 2>/dev/null)" ]]
  }
  poll_until 45 2 "invalid retry-compact refused with an event" _invalid_retry_refused \
    || { fail_case "InvalidRetryCompact event" "absent" "kubectl get events"; return 1; }
  local actions job_id_after
  actions="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-compaction-job -o jsonpath='{.status.actions[*].id}' 2>/dev/null)"
  job_id_after="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-compaction-job -o jsonpath='{.status.jobId}' 2>/dev/null)"
  [[ "$actions" != *"annotation-retry-1"* ]] \
    || { fail_case "no retry action for the invalid annotation" "annotation-retry-1 recorded" "job status.actions"; return 1; }
  [[ "$job_id_after" == "$job_id_before" ]] \
    || { fail_case "jobId unchanged by the invalid annotation" "$job_id_after" "job status.jobId"; return 1; }

  # Once the annotation is corrected, the retry is processed.
  kctl -n "$STRESS_NS" annotate jobs.kubeadp.io stress-compaction-job \
    "kubeadp.io/retry-compact=false" "kubeadp.io/retry=2" --overwrite >/dev/null 2>&1 \
    || { fail_case "re-annotate job" "error" "annotate corrected retry"; return 1; }
  _retry_started() {
    kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-compaction-job -o jsonpath='{.status.actions[*].id}' 2>/dev/null \
      | grep -q "annotation-retry-2"
  }
  poll_until 60 2 "retry starts after the annotation is corrected" _retry_started \
    || { fail_case "retry action after correction" "absent" "job status.actions annotation-retry-2"; return 1; }
  return 0
}
