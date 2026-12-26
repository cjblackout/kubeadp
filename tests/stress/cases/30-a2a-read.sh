#!/usr/bin/env bash
# Area K: A2A job worktree reads through the operator — POST
# /api/v1/a2a/v1/read is the server-side relay that checks the run belongs to
# the calling Agent, evaluates the read-task policy (a run may read its own
# worktree without a rule), writes audit and serves the read from the target
# Agent's worker over the worker's files/cat/archive routes, with the same size
# caps as those routes.
#
# The sender authenticates with a kubeadp-mesh ServiceAccount token projected
# into an Agent pod, exactly like the messages route. No user or anonymous
# caller may post a read.

# The read route is mesh-only — anonymous and any user token are refused.
case_read_01_mesh_only() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local body='{"from":{"kind":"job","name":"stress-job"},"target":{"namespace":"'${STRESS_NS}'","agent":"stress-worker","kind":"job","name":"stress-job"},"operation":"files"}'
  rest_call none POST "/api/v1/a2a/v1/read" "$body"
  assert_http_status "401" "unauthenticated read post is rejected" || return 1
  rest_call viewer POST "/api/v1/a2a/v1/read" "$body"
  assert_http_status "401" "user-token read post is rejected (mesh only)" || return 1
  rest_call admin POST "/api/v1/a2a/v1/read" "$body"
  assert_http_status "401" "admin user-token read post is rejected (mesh only)" || return 1
}

# A kubeadp-mesh audience token that is not bound to an Agent pod has no sender
# principal and is forbidden.
case_read_02_mesh_without_agent_pod_rejected() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local mesh_token
  mesh_token="$(kctl -n "$STRESS_NS" create token stress-viewer --audience=kubeadp-mesh --duration=10m 2>/dev/null || true)"
  if [[ -z "$mesh_token" ]]; then
    fail_case "mesh audience token created" "empty" "kubectl create token --audience failed" || return 1
  fi
  local body='{"from":{"kind":"job","name":"stress-job"},"target":{"namespace":"'${STRESS_NS}'","agent":"stress-worker","kind":"job","name":"stress-job"},"operation":"files"}'
  local status
  status="$(curl -s -o /dev/null -w '%{http_code}' -X POST "${STRESS_BASE_URL}/api/v1/a2a/v1/read" \
    -H "Authorization: Bearer ${mesh_token}" -H 'Content-Type: application/json' \
    --data-binary "$body" 2>/dev/null || true)"
  assert_contains "$status" "403" "mesh token without an agent pod is forbidden" || return 1
}

# Reads the kubeadp-mesh token projected into an Agent pod (the real credential
# an Agent run would present). Fails the case if the pod or token is missing.
_read_mesh_token_of() {
  local agent="$1"
  local pod
  pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${agent}" \
    -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  if [[ -z "$pod" ]]; then
    fail_case "running pod for agent ${agent}" "none" "no ${agent} agent pod" || return 1
  fi
  local token
  token="$(kctl -n "$STRESS_NS" exec "$pod" -- cat /var/run/secrets/kubeadp/mesh/token 2>/dev/null || true)"
  if [[ -z "$token" ]]; then
    fail_case "projected mesh token in ${agent} pod" "empty" "token file not readable" || return 1
  fi
  printf '%s' "$token"
}

# A live job on the given agent that writes a known marker file (with distinct
# content) and then stays Running long enough to be read (a finished job is
# excluded from the read index).
_read_spawn_running_job() {
  local agent="$1" job="$2" marker="$3" content="$4"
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
  description: 'RUN: echo "${content}" > ${marker} && sleep 600'
EOF
  wait_job_phase "$job" "Running" 180 || return 1
}

# Sends one read and stores the answer in READ_STATUS and READ_BODY.
_read_post() {
  local token="$1" from="$2" agent="$3" target="$4" operation="$5" path="${6:-}"
  local body out
  body="$(jq -cn --arg ns "$STRESS_NS" --arg from "$from" --arg agent "$agent" --arg target "$target" \
    --arg op "$operation" --arg path "$path" \
    '{from: {kind: "job", name: $from}, target: {namespace: $ns, agent: $agent, kind: "job", name: $target}, operation: $op}
     + (if $path == "" then {} else {path: $path} end)')"
  out="$(curl -s -w '\n%{http_code}' -X POST "${STRESS_BASE_URL}/api/v1/a2a/v1/read" \
    -H "Authorization: Bearer ${token}" -H 'Content-Type: application/json' --data-binary "$body" 2>/dev/null)"
  READ_STATUS="${out##*$'\n'}"
  READ_BODY="${out%$'\n'*}"
}

# True when the read answers 200 and its body holds the text.
_read_has() {
  local text="$1"
  shift
  _read_post "$@"
  [[ "$READ_STATUS" == "200" && "$READ_BODY" == *"$text"* ]]
}

# A real job run may read its own worktree (no policy rule needed while the
# run is live): files lists the marker file, cat returns its content, and a
# missing path is refused as path_not_found.
case_read_03_job_reads_its_own_worktree() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  ensure_mock_llm
  ensure_team "stress-agents"
  ensure_worker_agent "stress-worker" "opencode" "/workspace" || return 1
  local marker="p8self.txt" job="read-self"
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  _read_spawn_running_job "stress-worker" "$job" "$marker" "p8-self-content" || return 1
  local token
  token="$(_read_mesh_token_of "stress-worker")" || return 1
  poll_until 180 3 "${job} worktree lists ${marker}" \
    _read_has "$marker" "$token" "$job" stress-worker "$job" files || return 1
  _read_post "$token" "$job" stress-worker "$job" cat "$marker"
  assert_contains "$READ_BODY" "p8-self-content" "own-worktree cat returns the marker content" || return 1
  _read_post "$token" "$job" stress-worker "$job" cat "nope-${marker}"
  assert_contains "$READ_BODY" "path_not_found" "reading a missing path is refused" || return 1
  _read_post "$token" "$job" stress-worker "$job" cat "../../../etc/passwd"
  assert_contains "$READ_STATUS" "400" "a path outside of the worktree is refused" || return 1
}

# Agents of one Team may read the jobs of each other (rule team-mesh). A run may
# not read a live job of an Agent of another Team without a read-task Allow rule: the operator refuses with policy_denied and records an
# audit row for the rejected cross-agent read.
case_read_04_other_agent_job_needs_a_rule() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  ensure_mock_llm
  ensure_team "stress-agents"
  ensure_worker_agent "stress-worker" "opencode" "/workspace" || return 1
  ensure_worker_agent "stress-worker-b" "opencode" "/workspace" "stress-other-team" || return 1
  local self_job="read-self" peer_job="read-peer" peer_marker="p8peer.txt"
  cleanup_k8s jobs.kubeadp.io "$self_job" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "$peer_job" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "stress-worker-b" "$STRESS_NS"
  _read_spawn_running_job "stress-worker" "$self_job" "p8self.txt" "p8-self-content" || return 1
  _read_spawn_running_job "stress-worker-b" "$peer_job" "$peer_marker" "p8-peer-content" || return 1
  local token
  token="$(_read_mesh_token_of "stress-worker")" || return 1
  _read_post "$token" "$self_job" stress-worker-b "$peer_job" files
  assert_contains "$READ_STATUS" "403" "cross-agent read without a rule is refused" || return 1
  assert_contains "$READ_BODY" "policy_denied" "cross-agent read without a rule reports policy_denied" || return 1
  # the rejection is audited
  rest_call admin GET "/api/v1/a2a/v1/audit?namespace=${STRESS_NS}&limit=100"
  assert_jq "$REST_BODY" '.enabled' "the audit is on (kubeadpConfig.a2a.audit.enabled, see README)" || return 1
  assert_contains "$REST_BODY" "stress-worker-b" "audit logs the rejected cross-agent read target" || return 1
  assert_contains "$REST_BODY" "policy_denied" "audit logs the policy_denied rejection reason" || return 1
  assert_contains "$REST_BODY" "\"outcome\":\"rejected\"" "audit logs the rejected outcome" || return 1
}

# An A2APolicy with an Allow read-task rule from the sender Agent to the target
# Agent lets the cross-agent read succeed.
case_read_05_read_task_rule_allows_cross_agent_read() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  ensure_mock_llm
  ensure_team "stress-agents"
  ensure_worker_agent "stress-worker" "opencode" "/workspace" || return 1
  ensure_worker_agent "stress-worker-b" "opencode" "/workspace" "stress-other-team" || return 1
  local self_job="read-self" peer_job="read-peer" peer_marker="p8peer.txt"
  cleanup_k8s jobs.kubeadp.io "$self_job" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "$peer_job" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "stress-worker-b" "$STRESS_NS"
  _read_spawn_running_job "stress-worker" "$self_job" "p8self.txt" "p8-self-content" || return 1
  _read_spawn_running_job "stress-worker-b" "$peer_job" "$peer_marker" "p8-peer-content" || return 1
  local policy="wait-a2a-read-task"
  cleanup_register "rest_call admin DELETE '/api/v1/namespaces/${STRESS_NS}/a2apolicies/${policy}' >/dev/null 2>&1 || true"
  # grant read-task from stress-worker to stress-worker-b
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/a2apolicies" \
    "{\"name\":\"${policy}\",\"spec\":{\"rules\":[{\"name\":\"allow-read\",\"effect\":\"Allow\",\"actions\":[\"read-task\"],\"from\":{\"agent\":\"stress-worker\"},\"to\":{\"agent\":\"stress-worker-b\"}}]}}"
  assert_contains "$REST_STATUS" "201" "read-task policy created" || return 1
  local token
  token="$(_read_mesh_token_of "stress-worker")" || return 1
  poll_until 120 3 "cross-agent read allowed by rule" \
    _read_has "p8-peer-content" "$token" "$self_job" stress-worker-b "$peer_job" cat "$peer_marker" || return 1
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/a2apolicies/${policy}"
  assert_contains "$REST_STATUS" "204" "read-task policy removed" || return 1
}

# The rule every Team brings lets its Agents read the jobs of each other.
case_read_06_same_team_reads_without_a_rule() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  ensure_mock_llm
  ensure_worker_agent "stress-worker" "opencode" "/workspace" || return 1
  ensure_worker_agent "stress-worker-c" "opencode" "/workspace" || return 1
  local self_job="read-self" peer_job="read-peer" peer_marker="p8team.txt" token
  cleanup_k8s jobs.kubeadp.io "$self_job" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "$peer_job" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "stress-worker-c" "$STRESS_NS"
  _read_spawn_running_job "stress-worker" "$self_job" "p8self.txt" "p8-self-content" || return 1
  _read_spawn_running_job "stress-worker-c" "$peer_job" "$peer_marker" "p8-team-content" || return 1
  token="$(_read_mesh_token_of "stress-worker")" || return 1
  poll_until 120 3 "read inside of the team" \
    _read_has "p8-team-content" "$token" "$self_job" stress-worker-c "$peer_job" cat "$peer_marker" || return 1
}
