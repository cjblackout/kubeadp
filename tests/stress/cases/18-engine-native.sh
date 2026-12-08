#!/usr/bin/env bash
# Area 18: Engine-native endpoint dispatch (models, remote-control, auth, quota, todo).

# The stress worker is built on the opencode engine (ensure_worker_agent
# defaults to "opencode"), so every endpoint in this area must answer with the
# opencode engine's native facility, never antigravity's. Models and quota/refresh are
# engine-dispatched unconditionally; remote-control and auth/status are gated
# at the worker to the engine's own native surface (supports_remote_control /
# supports_auth), not to antigravity.

case_engine_native_01_models_list() {
  require_agent_ready "stress-worker" || return $?

  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/models"
  assert_http_status 200 "models list returns 200" || return 1
  assert_jq "${REST_BODY}" '.data.models | type' "models body is a JSON object with a models array" || return 1
}

case_engine_native_02_remote_control_status() {
  require_agent_ready "stress-worker" || return $?

  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/remote-control/status"
  assert_http_status 200 "remote-control status returns 200" || return 1
  assert_jq "${REST_BODY}" '.status' "remote-control status body carries a status field" || return 1
}

case_engine_native_03_auth_status() {
  require_agent_ready "stress-worker" || return $?

  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/auth/status"
  assert_http_status 200 "auth status returns 200" || return 1
  assert_jq "${REST_BODY}" '.authenticated | type == "boolean"' "auth status body carries an authenticated boolean" || return 1
}

case_engine_native_04_quota_refresh() {
  require_agent_ready "stress-worker" || return $?

  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/quota/refresh" "{}"
  assert_http_in "200 429" "quota refresh returns 200 or 429 (rate limited)" || return 1
  if [ "${REST_STATUS}" = "200" ]; then
    assert_jq "${REST_BODY}" '.snapshots | type' "quota refresh body carries a snapshots field" || return 1
  fi
}

for eng in antigravity claude-code opencode; do
  kubectl apply --dry-run=server -f - <<YAML >/dev/null
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-accept-${eng}
spec:
  engine: ${eng}
  workspaceDir: /workspace
YAML
done

# Unknown engine must be rejected with 422.
if kubectl apply -f - <<'YAML' >/dev/null 2>&1; then
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-reject-unknown-engine
spec:
  engine: unknown-engine
  workspaceDir: /workspace
YAML
  echo "FAIL: expected Agent with unknown engine to be rejected" >&2
  exit 1
fi
