#!/usr/bin/env bash
# Area 18: Engine-native endpoint dispatch (models, auth, quota, todo).

# The stress worker is built on the opencode engine (ensure_worker_agent
# defaults to "opencode"), so every endpoint in this area must answer with the
# opencode engine's native facility, never antigravity's. Models and quota/refresh are
# engine-dispatched unconditionally; auth/status is gated at the worker to the
# engine's own native surface (supports_auth), not to antigravity. The
# worker remote-control routes were removed with the remote-control daemon
# and answer 404 (the session's remote control is reported in the
# AgentSession status instead).

# Engine-native models list returns JSON array
case_engine_native_01_models_list() {
  require_agent_ready "stress-worker" || return $?

  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/models"
  assert_http_status 200 "models list returns 200" || return 1
  assert_jq "${REST_BODY}" 'type == "array"' "models body is a JSON array of models" || return 1
}

# The worker remote-control routes were removed with the daemon: the status
# route answers 404 now
case_engine_native_02_remote_control_route_removed() {
  require_agent_ready "stress-worker" || return $?

  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/remote-control/status"
  assert_http_status 404 "removed remote-control/status route answers 404" || return 1
}

# Engine-native auth status returns authenticated boolean
case_engine_native_03_auth_status() {
  require_agent_ready "stress-worker" || return $?

  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/auth/status"
  assert_http_status 200 "auth status returns 200" || return 1
  assert_jq "${REST_BODY}" '.authenticated | type == "boolean"' "auth status body carries an authenticated boolean" || return 1
}

# Engine-native quota refresh returns 200 or 429
case_engine_native_04_quota_refresh() {
  require_agent_ready "stress-worker" || return $?

  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/quota/refresh" "{}"
  assert_http_in "200 429" "quota refresh returns 200 or 429 (rate limited)" || return 1
  if [ "${REST_STATUS}" = "200" ]; then
    assert_jq "${REST_BODY}" 'type == "object"' "quota refresh body is a JSON object" || return 1
  fi
}

# Every engine id the CRD declares is accepted by the API server.
engine_accepted() {
  local eng="$1"
  ensure_project "stress-accept-${eng}" >/dev/null 2>&1 || true
  kctl -n "$STRESS_NS" apply --dry-run=server -f - >/dev/null <<YAML
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-accept-${eng}
spec:
  projects:
  - name: stress-accept-${eng}
  teamRef:
    name: stress-agents
  engine: ${eng}
  workspaceDir: /workspace
YAML
}

# Agent with engine antigravity is accepted by CRD validation
case_engine_native_05_engine_antigravity_accepted() {
  engine_accepted antigravity || { echo "Agent with engine antigravity must be accepted"; return 1; }
}

# Agent with engine claude-code is accepted by CRD validation
case_engine_native_06_engine_claude_code_accepted() {
  engine_accepted claude-code || { echo "Agent with engine claude-code must be accepted"; return 1; }
}

# Agent with engine opencode is accepted by CRD validation
case_engine_native_07_engine_opencode_accepted() {
  engine_accepted opencode || { echo "Agent with engine opencode must be accepted"; return 1; }
}

# An engine id the CRD does not declare is rejected.
case_engine_native_08_unknown_engine_rejected() {
  crd_expect_reject "Agent with an undeclared engine id" "-n ${STRESS_NS}" "--dry-run=server" "apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-reject-unknown-engine
spec:
  projects:
  - name: stress-reject-unknown-engine
  teamRef:
    name: stress-agents
  engine: unknown-engine
  workspaceDir: /workspace" "Unsupported value"
}
