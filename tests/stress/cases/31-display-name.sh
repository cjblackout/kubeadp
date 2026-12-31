#!/usr/bin/env bash
# Area AD: display names for sessions and jobs (server derives object names).

# helper: name field of the last REST response (empty in dry run)
_dn_rest_name() {
  jq -r '.name // empty' <<<"$REST_BODY" 2>/dev/null || true
}

# helper: the session carries a start time
_dn_session_started() {
  local t
  t="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$1" -o jsonpath='{.status.startTime}' 2>/dev/null || true)"
  [[ -n "$t" ]]
}

# helper: the session start time
_dn_session_start() {
  kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$1" -o jsonpath='{.status.startTime}' 2>/dev/null || true
}

# helper: pod UID of the agent
_dn_agent_pod_uid() {
  kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=$1" -o jsonpath='{.items[0].metadata.uid}' 2>/dev/null || true
}

# Sessions: a display name without an explicit name produces a derived object
# name "<display-label>-<agent>"; the response carries the display name.
case_displayname_01_session_derived_name() {
  local n
  cleanup_init
  trap cleanup_run RETURN
  ensure_orchestrator "stress-orch" "stress-team" || return $?
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions" \
    '{"displayName":"Release retro","agentName":"stress-orch","project":"stress-orch","model":"mock/mock-model"}'
  assert_http_status "201" "session created from display name" || return 1
  assert_jq "$REST_BODY" '.name == "release-retro-stress-orch"' "the derived object name lowercases and joins agent" || return 1
  assert_jq "$REST_BODY" '.displayName == "Release retro"' "the response carries the display name" || return 1
  n="$(_dn_rest_name)"
  [[ -n "$n" ]] && cleanup_k8s agentsessions.kubeadp.io "$n" "$STRESS_NS"
}

# The same display name on two different agents derives two distinct object
# names; a third session on the same agent with the same display name conflicts.
case_displayname_02_two_agents_same_display() {
  local n1 n2
  cleanup_init
  trap cleanup_run RETURN
  ensure_orchestrator "stress-orch" "stress-team" || return $?
  ensure_orchestrator "stress-orch2" "stress-team" || return $?
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions" \
    '{"displayName":"Release retro","agentName":"stress-orch","project":"stress-orch","model":"mock/mock-model"}'
  assert_http_status "201" "session on the first agent" || return 1
  n1="$(_dn_rest_name)"
  [[ -n "$n1" ]] && cleanup_k8s agentsessions.kubeadp.io "$n1" "$STRESS_NS"
  assert_jq "$REST_BODY" '.name == "release-retro-stress-orch"' "first agent derives its own name" || return 1
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions" \
    '{"displayName":"Release retro","agentName":"stress-orch2","project":"stress-orch2","model":"mock/mock-model"}'
  assert_http_status "201" "session on the second agent" || return 1
  n2="$(_dn_rest_name)"
  [[ -n "$n2" ]] && cleanup_k8s agentsessions.kubeadp.io "$n2" "$STRESS_NS"
  assert_jq "$REST_BODY" '.name == "release-retro-stress-orch2"' "second agent derives its own name" || return 1
  assert_ne "$n1" "$n2" "derived names differ across agents"
  # Same agent + same display name already exists -> 409.
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions" \
    '{"displayName":"Release retro","agentName":"stress-orch","project":"stress-orch","model":"mock/mock-model"}'
  assert_http_status "409" "duplicate display name on the same agent is a conflict" || return 1
}

# A long display name derives a name within the 63-char limit.
case_displayname_03_long_name_bounded() {
  local long n
  cleanup_init
  trap cleanup_run RETURN
  ensure_orchestrator "stress-orch" "stress-team" || return $?
  long="this-is-a-very-long-display-name-that-would-easily-exceed-the-kubernetes-dns-label-limit-of-63-characters"
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions" \
    "{\"displayName\":\"${long}\",\"agentName\":\"stress-orch\",\"project\":\"stress-orch\",\"model\":\"mock/mock-model\"}"
  assert_http_status "201" "long display name accepted" || return 1
  assert_jq "$REST_BODY" '.name | length <= 63' "the derived name stays within 63 chars" || return 1
  assert_jq "$REST_BODY" '.name | test("^[a-z0-9]([a-z0-9-]*[a-z0-9])?$")' "the derived name is a DNS label" || return 1
  n="$(_dn_rest_name)"
  [[ -n "$n" ]] && cleanup_k8s agentsessions.kubeadp.io "$n" "$STRESS_NS"
}

# Display names that cannot become an object name or exceed 128 chars are
# refused with a field error before the API server sees them.
case_displayname_04_invalid_display_refused() {
  local long
  cleanup_init
  trap cleanup_run RETURN
  ensure_orchestrator "stress-orch" "stress-team" || return $?
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions" \
    '{"displayName":"!!!","agentName":"stress-orch","project":"stress-orch","model":"mock/mock-model"}'
  assert_http_status "400" "unusable display name refused" || return 1
  assert_contains "$REST_BODY" "Invalid displayName" "the refusal names the invalid field" || return 1
  long="$(printf 'a%.0s' $(seq 1 129))"
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions" \
    "{\"displayName\":\"${long}\",\"agentName\":\"stress-orch\",\"project\":\"stress-orch\",\"model\":\"mock/mock-model\"}"
  assert_http_status "400" "over-long display name refused" || return 1
  assert_contains "$REST_BODY" "128 characters" "the refusal names the limit" || return 1
}

# A display name can be changed on a running session without a restart:
# the session keeps its start time and the agent pod is not rolled.
case_displayname_05_change_display_on_running() {
  local sess="display-change" gen start_before start_after pod_before pod_after
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"
  ensure_orchestrator "stress-orch" "stress-team" || return $?
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  project: stress-orch
  model: mock/mock-model
  displayName: Before
EOF
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  poll_until 120 3 "session ${sess} started" _dn_session_started "$sess" || return 1
  start_before="$(_dn_session_start "$sess")"
  pod_before="$(_dn_agent_pod_uid stress-orch)"
  gen="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" -o jsonpath='{.metadata.generation}' 2>/dev/null || true)"
  rest_call admin PATCH "/api/v1/namespaces/${STRESS_NS}/agentsessions/${sess}" \
    "{\"generation\":${gen:-1},\"spec\":{\"displayName\":\"After\"}}"
  assert_http_status "200" "patch display name on running session" || return 1
  assert_jq "$REST_BODY" '.displayName == "After"' "the response reflects the new display name" || return 1
  assert_jq "$REST_BODY" '.name == "display-change"' "the object name is unchanged" || return 1
  # Give the controller time to act on the change before comparing.
  sleep 20
  start_after="$(_dn_session_start "$sess")"
  pod_after="$(_dn_agent_pod_uid stress-orch)"
  [[ -n "$start_before" && -n "$pod_before" ]] || { fail_case "session start time and pod known" "empty" "read session and pod"; return 1; }
  assert_eq "$start_before" "$start_after" "the session start time is unchanged" || return 1
  assert_eq "$pod_before" "$pod_after" "the agent pod is not rolled"
}

# Jobs: a display name without a name derives the object name on the server.
case_displayname_06_job_derived_name() {
  local n
  cleanup_init
  trap cleanup_run RETURN
  ensure_mock_llm && ensure_worker_agent "stress-worker" || return $?
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs" \
    '{"displayName":"Refactor auth","agentRef":{"name":"stress-worker"},"project":"stress-worker","model":"mock/mock-model","description":"RUN: echo hi > dn.txt"}'
  assert_http_status "201" "job created from display name" || return 1
  assert_jq "$REST_BODY" '.name == "refactor-auth-stress-worker"' "the job object name is derived" || return 1
  assert_jq "$REST_BODY" '.displayName == "Refactor auth"' "the job response carries the display name" || return 1
  n="$(_dn_rest_name)"
  [[ -n "$n" ]] && cleanup_k8s jobs.kubeadp.io "$n" "$STRESS_NS"
}

# A job without a display name and without a name keeps its generated name.
case_displayname_07_job_generated_without_display() {
  local n
  cleanup_init
  trap cleanup_run RETURN
  ensure_mock_llm && ensure_worker_agent "stress-worker" || return $?
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs" \
    '{"agentRef":{"name":"stress-worker"},"project":"stress-worker","model":"mock/mock-model","description":"RUN: echo hi > g.txt"}'
  assert_http_status "201" "job without name or display name created" || return 1
  assert_jq "$REST_BODY" '.displayName == "" or .displayName == null' "no display name without one" || return 1
  assert_jq "$REST_BODY" '.name | startswith("job-")' "the generated name is kept" || return 1
  n="$(_dn_rest_name)"
  [[ -n "$n" ]] && cleanup_k8s jobs.kubeadp.io "$n" "$STRESS_NS"
}

# The name-preview endpoints answer the derived object name without creating
# anything and refuse unusable or over-long display names.
case_displayname_08_name_preview_endpoints() {
  local long
  cleanup_init
  trap cleanup_run RETURN
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions/name-preview" \
    '{"displayName":"My Session","agentName":"stress-orch"}'
  assert_http_status "200" "session name preview" || return 1
  assert_jq "$REST_BODY" '.name == "my-session-stress-orch"' "session preview derives the name" || return 1
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs/name-preview" \
    '{"displayName":"My Job","agentName":"stress-worker"}'
  assert_http_status "200" "job name preview" || return 1
  assert_jq "$REST_BODY" '.name == "my-job-stress-worker"' "job preview derives the name" || return 1
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions/name-preview" \
    '{"displayName":"!!!","agentName":"stress-orch"}'
  assert_http_status "400" "preview of a display name without a usable character" || return 1
  assert_contains "$REST_BODY" "Invalid displayName" "the refusal names the invalid field" || return 1
  long="$(printf 'a%.0s' $(seq 1 129))"
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs/name-preview" \
    "{\"displayName\":\"${long}\",\"agentName\":\"stress-worker\"}"
  assert_http_status "400" "preview of an over-long display name" || return 1
  assert_contains "$REST_BODY" "128 characters" "the refusal names the limit" || return 1
}

# Two jobs with the same display name on the same agent derive the same object
# name; the second create is a conflict.
case_displayname_09_job_collision_conflict() {
  local j1
  cleanup_init
  trap cleanup_run RETURN
  ensure_mock_llm && ensure_worker_agent "stress-worker" || return $?
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs" \
    '{"displayName":"Same display","agentRef":{"name":"stress-worker"},"project":"stress-worker","model":"mock/mock-model","description":"RUN: echo hi > c1.txt"}'
  assert_http_status "201" "first job created" || return 1
  j1="$(_dn_rest_name)"
  [[ -n "$j1" ]] && cleanup_k8s jobs.kubeadp.io "$j1" "$STRESS_NS"
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs" \
    '{"displayName":"Same display","agentRef":{"name":"stress-worker"},"project":"stress-worker","model":"mock/mock-model","description":"RUN: echo hi > c2.txt"}'
  assert_http_status "409" "second job with the same derived name conflicts" || return 1
}

# A job display name can be changed later; only the display name is accepted,
# the object name stays.
case_displayname_10_job_display_name_edit() {
  local jn gen
  cleanup_init
  trap cleanup_run RETURN
  ensure_mock_llm && ensure_worker_agent "stress-worker" || return $?
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs" \
    '{"displayName":"Original","agentRef":{"name":"stress-worker"},"project":"stress-worker","model":"mock/mock-model","description":"RUN: sleep 30"}'
  assert_http_status "201" "job created" || return 1
  jn="$(_dn_rest_name)"
  [[ -n "$jn" ]] && cleanup_k8s jobs.kubeadp.io "$jn" "$STRESS_NS"
  gen="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$jn" -o jsonpath='{.metadata.generation}' 2>/dev/null || true)"
  rest_call admin PATCH "/api/v1/namespaces/${STRESS_NS}/jobs/${jn}" \
    "{\"generation\":${gen:-1},\"spec\":{\"displayName\":\"Edited\"}}"
  assert_http_status "200" "job display name patched" || return 1
  assert_jq "$REST_BODY" '.displayName == "Edited"' "the response carries the new display name" || return 1
  assert_jq "$REST_BODY" ".name == \"${jn}\"" "the object name is unchanged" || return 1
  # Anything besides the display name is refused.
  rest_call admin PATCH "/api/v1/namespaces/${STRESS_NS}/jobs/${jn}" \
    '{"spec":{"displayName":"Edited","description":"no"}}'
  assert_http_status "400" "only the display name may be changed on a job" || return 1
}
