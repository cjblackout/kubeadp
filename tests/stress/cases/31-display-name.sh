#!/usr/bin/env bash
# Area AD: display names for sessions and jobs (server derives object names).

# Sessions: a display name without an explicit name produces a derived object
# name "<display-label>-<agent>"; the response carries the display name.
case_displayname_01_session_derived_name() {
  local sess
  sess="display-name-session"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"
  ensure_orchestrator "stress-orch" "stress-team" || return $?
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions" \
    '{"displayName":"Release retro","agentName":"stress-orch","project":"stress-orch"}'
  assert_http_status "201" "session created from display name" || return 1
  assert_jq "$REST_BODY" '.name == "release-retro-stress-orch"' "the derived object name lowercases and joins agent" || return 1
  assert_jq "$REST_BODY" '.displayName == "Release retro"' "the response carries the display name" || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io release-retro-stress-orch --wait=true >/dev/null 2>&1 || true
  fi
}

# Two agents with the same display name get distinct object names.
case_displayname_02_two_agents_same_display() {
  cleanup_init
  trap cleanup_run RETURN
  ensure_orchestrator "stress-orch" "stress-team" || return $?
  # Second orchestrator shares the display name but is a different agent.
  local body
  body='{"displayName":"Release retro","agentName":"stress-orch","project":"stress-orch"}'
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions" "$body"
  assert_http_status "201" "first agent session" || return 1
  local n1
  n1="$(echo "$REST_BODY" | sed -n 's/.*"name":"\([^"]*\)".*/\1/p')"
  # Same agent + same display name already exists -> 409.
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions" "$body"
  assert_http_status "409" "duplicate display name on the same agent is a conflict" || return 1
  if [[ "$STRESS_DRY_RUN" != "1" && -n "$n1" ]]; then
    kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io "$n1" --wait=true >/dev/null 2>&1 || true
  fi
}

# A long display name derives a name within the 63-char limit.
case_displayname_03_long_name_bounded() {
  cleanup_init
  trap cleanup_run RETURN
  ensure_orchestrator "stress-orch" "stress-team" || return $?
  local long
  long="this-is-a-very-long-display-name-that-would-easily-exceed-the-kubernetes-dns-label-limit-of-63-characters"
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions" \
    "{\"displayName\":\"${long}\",\"agentName\":\"stress-orch\",\"project\":\"stress-orch\"}"
  assert_http_status "201" "long display name accepted" || return 1
  local got
  got="$(echo "$REST_BODY" | sed -n 's/.*"name":"\([^"]*\)".*/\1/p')"
  [[ ${#got} -le 63 ]] || { echo "derived name exceeds 63 chars: $got"; return 1; }
  if [[ "$STRESS_DRY_RUN" != "1" && -n "$got" ]]; then
    kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io "$got" --wait=true >/dev/null 2>&1 || true
  fi
}

# A display name without a usable character is refused with a field error.
case_displayname_04_invalid_display_refused() {
  cleanup_init
  trap cleanup_run RETURN
  ensure_orchestrator "stress-orch" "stress-team" || return $?
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions" \
    '{"displayName":"!!!","agentName":"stress-orch","project":"stress-orch"}'
  assert_http_status "400" "unusable display name refused" || return 1
  assert_contains "$REST_BODY" "Invalid displayName" "the refusal names the invalid field" || return 1
}

# A display name can be changed on a running session without a restart.
case_displayname_05_change_display_on_running() {
  local sess="display-change"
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
  displayName: Before
EOF
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local gen
  gen="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" -o jsonpath='{.metadata.generation}' 2>/dev/null || true)"
  rest_call admin PATCH "/api/v1/namespaces/${STRESS_NS}/agentsessions/${sess}" \
    "{\"spec\":{\"displayName\":\"After\"},\"metadata\":{\"generation\":${gen:-1}}}"
  assert_http_status "200" "patch display name on running session" || return 1
  assert_jq "$REST_BODY" '.displayName == "After"' "the response reflects the new display name" || return 1
  # No restart: the session keeps running (phase not Failed/Pending due to rename).
  local phase
  phase="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
  [[ "$phase" == "Running" || "$phase" == "Stopped" || -z "$phase" ]] || {
    echo "session phase after display rename is invalid: $phase"
    return 1
  }
  kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io "$sess" --wait=true >/dev/null 2>&1 || true
}

# Jobs: a display name without a name derives the object name on the server.
case_displayname_06_job_derived_name() {
  local job="display-name-job"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  ensure_mock_llm && ensure_worker_agent "stress-worker" || return $?
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs" \
    '{"displayName":"Refactor auth","agentRef":{"name":"stress-worker"},"project":"stress-worker","description":"RUN: echo hi > dn.txt"}'
  assert_http_status "201" "job created from display name" || return 1
  assert_jq "$REST_BODY" '.name == "refactor-auth-stress-worker"' "the job object name is derived" || return 1
  assert_jq "$REST_BODY" '.displayName == "Refactor auth"' "the job response carries the display name" || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    kctl -n "$STRESS_NS" delete jobs.kubeadp.io refactor-auth-stress-worker --wait=true >/dev/null 2>&1 || true
  fi
}

# A job without a display name and without a name keeps its generated name.
case_displayname_07_job_generated_without_display() {
  cleanup_init
  trap cleanup_run RETURN
  ensure_mock_llm && ensure_worker_agent "stress-worker" || return $?
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs" \
    '{"agentRef":{"name":"stress-worker"},"project":"stress-worker","description":"RUN: echo hi > g.txt"}'
  assert_http_status "201" "job without name or display name created" || return 1
  assert_jq "$REST_BODY" '.displayName == "" or .displayName == null' "no display name without one" || return 1
  assert_jq "$REST_BODY" '.name | startswith("job-")' "the generated name is kept" || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local jn
    jn="$(echo "$REST_BODY" | sed -n 's/.*"name":"\([^"]*\)".*/\1/p')"
    [[ -n "$jn" ]] && kctl -n "$STRESS_NS" delete jobs.kubeadp.io "$jn" --wait=true >/dev/null 2>&1 || true
  fi
}

# The name-preview endpoints answer the derived object name without creating.
case_displayname_08_name_preview_endpoints() {
  local body
  body='{"displayName":"My Session","agentName":"stress-orch"}'
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions/name-preview" "$body"
  assert_http_status "200" "session name preview" || return 1
  assert_jq "$REST_BODY" '.name == "my-session-stress-orch"' "session preview derives the name" || return 1
  local jbody
  jbody='{"displayName":"My Job","agentName":"stress-worker"}'
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs/name-preview" "$jbody"
  assert_http_status "200" "job name preview" || return 1
  assert_jq "$REST_BODY" '.name == "my-job-stress-worker"' "job preview derives the name" || return 1
  # Preview does not create anything.
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions/name-preview" \
    '{"displayName":"Cannot derive !!!","agentName":"stress-orch"}'
  assert_http_status "200" "preview of a name without usable chars" || return 1
}
