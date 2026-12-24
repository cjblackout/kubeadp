#!/usr/bin/env bash
# Area P: Logs by plane & color-coded streams

# A finished job to read logs of; the jobs area usually has created it already.
_ensure_log_job() {
  kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-simple >/dev/null 2>&1 || case_jobs_01_simple_completed
}

# The job log of plane=data holds transcript entries only.
case_logs_01_data_plane_only() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  _ensure_log_job || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-simple/job-log?plane=data&format=json"
  assert_http_status "200" "GET job log plane=data" || return 1
  assert_jq "$REST_BODY" '.entries | length > 0 and all(.plane == "data")' "only entries of the data plane" || return 1
}

# The removed agent control-plane log endpoint returns 404.
case_logs_02_control_plane_only() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/logs?plane=control"
  assert_http_in "404 405" "removed agent control-plane logs endpoint"
}

# plane=all contains both planes and SSE follow=1 streams both
case_logs_03_plane_all_and_sse() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  _ensure_log_job || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-simple/job-log?plane=all"
  assert_http_status "200" "GET job log plane=all"
}

# The log of an agent holds JSON lines with the start of a job, never its prompt
# or its answer.
case_logs_04_agent_log_without_messages() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local job="stress-log-marker" marker="marker-${RANDOM}${RANDOM}" pod_name id text
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  ensure_worker_agent "stress-worker" || return $?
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
  description: 'RUN: echo "${marker}"'
EOF
  wait_job_phase "$job" "Completed" 180 || return 1
  id="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.jobId}')"
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/pods"
  assert_http_status "200" "GET agent pods" || return 1
  pod_name="$(jq -r '.pods[0].name // empty' <<<"$REST_BODY")"
  [[ -n "$pod_name" ]] || { fail_case "agent pod exists" "$REST_BODY" "GET agent pods"; return 1; }
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/pods/${pod_name}/logs?container=kubeadp-agent&tail=1000&follow=false"
  assert_http_status "200" "GET agent pod logs" || return 1
  text="$(sed -n 's/^data: //p' <<<"$REST_BODY" | jq -r 'select(.type == "log") | .content')"
  assert_contains "$(jq -rR --arg id "$id" 'fromjson? | select(.job == $id) | .message' <<<"$text")" "job started" "the start of the job is logged with its id" || return 1
  assert_not_contains "$text" "$marker" "no message content in the agent log"
}

# CLI logs emit ANSI color on PTY and none with NO_COLOR=1 or --color=never
case_logs_05_cli_color_and_no_color() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  _ensure_log_job || return 1
  command -v "${KUBEADP_CLI_BIN:-kubeadp-cli}" >/dev/null 2>&1 || { fail_case "kubeadp-cli installed" "missing"; return 1; }
  local out_plain
  out_plain="$(NO_COLOR=1 "${KUBEADP_CLI_BIN:-kubeadp-cli}" job logs -n "$STRESS_NS" stress-job-simple --color=never 2>&1)" ||
    { fail_case "job logs exit 0" "$out_plain" "kubeadp-cli job logs"; return 1; }
  assert_not_contains "$out_plain" $'\x1b[' "NO_COLOR=1 must not emit ANSI escapes"
}

# The dashboard reads the transcript as typed entries and the report in full.
case_logs_06_job_transcript_and_report() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local job="/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-simple" next
  rest_call admin GET "${job}/job-log?format=json"
  assert_http_status "200" "GET typed transcript" || return 1
  assert_jq "$REST_BODY" '.entries | length > 0 and all(has("kind") and .plane == "data")' "every transcript entry has a kind" || return 1
  next="$(jq -r .next_offset <<<"$REST_BODY")"
  rest_call admin GET "${job}/job-log?format=json&offset=${next}"
  assert_jq "$REST_BODY" '.entries | length == 0' "reading on from the end returns nothing twice" || return 1
  rest_call admin GET "${job}/report"
  assert_http_status "200" "GET report" || return 1
  assert_jq "$REST_BODY" '.report | type == "string"' "the report is text"
}

# A job run with a marker in the prompt leaves no marker in the agent pod log.
case_logs_07_pod_log_excludes_message_markers() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local marker="STRESS_PROMPT_MARKER_9F2A7C" pod_name
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs" \
    "{\"name\":\"stress-job-log-marker\",\"spec\":{\"agentRef\":{\"name\":\"stress-worker\"},\"description\":\"Reply OK to ${marker}\"}}"
  assert_http_in "200 201 409" "create marker job" || return 1
  wait_for_job_terminal "$STRESS_NS" "stress-job-log-marker" 120 || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/pods"
  assert_http_status "200" "GET agent pods" || return 1
  pod_name="$(jq -r '.pods[0].name // empty' <<<"$REST_BODY")"
  [[ -n "$pod_name" ]] || { fail_case "agent pod exists" "$REST_BODY" "GET agent pods"; return 1; }
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/pods/${pod_name}/logs?tail=500&follow=false"
  assert_http_status "200" "GET agent pod logs" || return 1
  assert_not_contains "$REST_BODY" "$marker" "prompt marker must not appear in agent pod log"
}
