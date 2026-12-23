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
  model: mock/mock-model
  description: 'RUN: echo "${content}" > /workspace/${marker} && sleep 600'
EOF
  wait_job_phase "$job" "Running" 180 || return 1
}

# A real job run may read its own worktree (no policy rule needed while the
# run is live): files lists the marker file, cat returns its content, and a
# missing path is refused as path_not_found.
case_read_03_job_reads_its_own_worktree() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  ensure_mock_llm
  ensure_team "default"
  ensure_worker_agent "stress-worker" "opencode" "/workspace" || return 1
  local marker="p8self.txt" job="read-self"
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  _read_spawn_running_job "stress-worker" "$job" "$marker" "p8-self-content" || return 1
  local token
  token="$(_read_mesh_token_of "stress-worker")" || return 1
  local base="{\"target\":{\"namespace\":\"${STRESS_NS}\",\"agent\":\"stress-worker\",\"kind\":\"job\",\"name\":\"${job}\"}"
  local body status out
  # own worktree listing through files
  body="${base},\"from\":{\"kind\":\"job\",\"name\":\"${job}\"},\"operation\":\"files\"}}"
  poll_until 180 3 "${job} worktree lists ${marker}" \
    grep -q "$marker" <(curl -s -X POST "${STRESS_BASE_URL}/api/v1/a2a/v1/read" \
      -H "Authorization: Bearer ${token}" -H 'Content-Type: application/json' \
      --data-binary "$body" 2>/dev/null || true) || return 1
  out="$(curl -s -X POST "${STRESS_BASE_URL}/api/v1/a2a/v1/read" \
    -H "Authorization: Bearer ${token}" -H 'Content-Type: application/json' \
    --data-binary "$body" 2>/dev/null || true)"
  assert_contains "$out" "$marker" "own-worktree read lists the job marker file" || return 1
  # own worktree file content through cat
  body="${base},\"from\":{\"kind\":\"job\",\"name\":\"${job}\"},\"operation\":\"cat\",\"path\":\"${marker}\"}}"
  out="$(curl -s -X POST "${STRESS_BASE_URL}/api/v1/a2a/v1/read" \
    -H "Authorization: Bearer ${token}" -H 'Content-Type: application/json' \
    --data-binary "$body" 2>/dev/null || true)"
  assert_contains "$out" "p8-self-content" "own-worktree cat returns the marker content" || return 1
  # missing path is refused
  body="${base},\"from\":{\"kind\":\"job\",\"name\":\"${job}\"},\"operation\":\"cat\",\"path\":\"nope-${marker}\"}}"
  status="$(curl -s -o /dev/null -w '%{http_code}' -X POST "${STRESS_BASE_URL}/api/v1/a2a/v1/read" \
    -H "Authorization: Bearer ${token}" -H 'Content-Type: application/json' \
    --data-binary "$body" 2>/dev/null || true)"
  assert_contains "$status" "400" "reading a missing path is refused as path_not_found" || return 1
}

# A run of one Agent may not read a live job of another Agent without a
# read-task Allow rule: the operator refuses with policy_denied and records an
# audit row for the rejected cross-agent read.
case_read_04_other_agent_job_needs_a_rule() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  ensure_mock_llm
  ensure_team "default"
  ensure_worker_agent "stress-worker" "opencode" "/workspace" || return 1
  ensure_worker_agent "stress-worker-b" "opencode" "/workspace" || return 1
  local self_job="read-self" peer_job="read-peer" peer_marker="p8peer.txt"
  cleanup_k8s jobs.kubeadp.io "$self_job" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "$peer_job" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "stress-worker-b" "$STRESS_NS"
  _read_spawn_running_job "stress-worker" "$self_job" "p8self.txt" "p8-self-content" || return 1
  _read_spawn_running_job "stress-worker-b" "$peer_job" "$peer_marker" "p8-peer-content" || return 1
  local token
  token="$(_read_mesh_token_of "stress-worker")" || return 1
  local body="{\"from\":{\"kind\":\"job\",\"name\":\"${self_job}\"},\"target\":{\"namespace\":\"${STRESS_NS}\",\"agent\":\"stress-worker-b\",\"kind\":\"job\",\"name\":\"${peer_job}\"},\"operation\":\"files\"}}"
  local status out
  status="$(curl -s -o /dev/null -w '%{http_code}' -X POST "${STRESS_BASE_URL}/api/v1/a2a/v1/read" \
    -H "Authorization: Bearer ${token}" -H 'Content-Type: application/json' \
    --data-binary "$body" 2>/dev/null || true)"
  assert_contains "$status" "403" "cross-agent read without a rule is policy_denied" || return 1
  out="$(curl -s -X POST "${STRESS_BASE_URL}/api/v1/a2a/v1/read" \
    -H "Authorization: Bearer ${token}" -H 'Content-Type: application/json' \
    --data-binary "$body" 2>/dev/null || true)"
  assert_contains "$out" "policy_denied" "cross-agent read without a rule reports policy_denied" || return 1
  # the rejection is audited
  rest_call admin GET "/api/v1/a2a/v1/audit?namespace=${STRESS_NS}&limit=100"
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
  ensure_team "default"
  ensure_worker_agent "stress-worker" "opencode" "/workspace" || return 1
  ensure_worker_agent "stress-worker-b" "opencode" "/workspace" || return 1
  local self_job="read-self" peer_job="read-peer" peer_marker="p8peer.txt"
  cleanup_k8s jobs.kubeadp.io "$self_job" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "$peer_job" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "stress-worker-b" "$STRESS_NS"
  _read_spawn_running_job "stress-worker" "$self_job" "p8self.txt" "p8-self-content" || return 1
  _read_spawn_running_job "stress-worker-b" "$peer_job" "$peer_marker" "p8-peer-content" || return 1
  local policy="wait-a2a-read-task"
  cleanup_register "rest_call admin DELETE '/api/v1/namespaces/${STRESS_NS}/a2apolicies/${policy}' >/dev/null 2>&1 || true"
  local body="{\"from\":{\"kind\":\"job\",\"name\":\"${self_job}\"},\"target\":{\"namespace\":\"${STRESS_NS}\",\"agent\":\"stress-worker-b\",\"kind\":\"job\",\"name\":\"${peer_job}\"},\"operation\":\"cat\",\"path\":\"${peer_marker}\"}}"
  # grant read-task from stress-worker to stress-worker-b
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/a2apolicies" \
    "{\"name\":\"${policy}\",\"spec\":{\"rules\":[{\"name\":\"allow-read\",\"effect\":\"Allow\",\"actions\":[\"read-task\"],\"from\":{\"agent\":\"stress-worker\"},\"to\":{\"agent\":\"stress-worker-b\"}}]}}"
  assert_contains "$REST_STATUS" "201" "read-task policy created" || return 1
  local token
  token="$(_read_mesh_token_of "stress-worker")" || return 1
  local out
  poll_until 120 3 "cross-agent read allowed by rule" \
    grep -q "$peer_marker" <(curl -s -X POST "${STRESS_BASE_URL}/api/v1/a2a/v1/read" \
      -H "Authorization: Bearer ${token}" -H 'Content-Type: application/json' \
      --data-binary "$body" 2>/dev/null || true) || return 1
  out="$(curl -s -X POST "${STRESS_BASE_URL}/api/v1/a2a/v1/read" \
    -H "Authorization: Bearer ${token}" -H 'Content-Type: application/json' \
    --data-binary "$body" 2>/dev/null || true)"
  assert_contains "$out" "p8-peer-content" "read-task rule allows the cross-agent read" || return 1
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/a2apolicies/${policy}"
  assert_contains "$REST_STATUS" "204" "read-task policy removed" || return 1
}
