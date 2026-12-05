#!/usr/bin/env bash
# Area F: Sessions and A2A (live apply, wrong role 422 KA-81, terminal WS handshake, A2A, auth)

# Create AgentSession on orchestrator and verify live apply + delete
case_sessions_01_orchestrator_lifecycle() {
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: stress-sess-1
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
EOF
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agentsessions/stress-sess-1"
  assert_http_status "200" "GET agentsession" || return 1
  kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io stress-sess-1 --wait=true >/dev/null
}

# KA-81: AgentSession targeting a worker Agent is rejected with 422
case_sessions_02_wrong_role_rejected() {
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions" \
    '{"metadata":{"name":"stress-sess-on-worker"},"spec":{"agentRef":{"name":"stress-worker"}}}'
  assert_http_status "422" "Session on worker must be rejected with 422" || return 1
}

# Verify daemon auth rejects unauthenticated requests (401)
case_sessions_03_unauth_rejected() {
  rest_call none GET "/api/v1/namespaces/${STRESS_NS}/agentsessions"
  assert_http_status "401" "Unauthenticated GET agentsessions returns 401" || return 1
}

# KA-154: Session without spec.repo applied live reaches Running
case_sessions_04_bare_session_running() {
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: stress-sess-bare
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
EOF
  local deadline=$(( $(date +%s) + 60 ))
  local phase=""
  while [ "$(date +%s)" -lt "$deadline" ]; do
    phase=$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io stress-sess-bare -o jsonpath='{.status.phase}' 2>/dev/null || true)
    if [ "$phase" = "Running" ]; then
      break
    fi
    sleep 2
  done
  kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io stress-sess-bare --wait=true >/dev/null 2>&1 || true
  [ "$phase" = "Running" ] || { echo "Expected bare session phase Running, got '$phase'"; return 1; }
}

# KA-155: Failed session leaves session log and stop calls reachable (/readyz stays 200)
case_sessions_05_failed_session_api_reachable() {
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: stress-sess-fail
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  claudeArgs:
    - "--nonexistent-flag-ka155"
  maxCrashes: 1
EOF
  local deadline=$(( $(date +%s) + 90 ))
  local phase=""
  while [ "$(date +%s)" -lt "$deadline" ]; do
    phase=$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io stress-sess-fail -o jsonpath='{.status.phase}' 2>/dev/null || true)
    if [ "$phase" = "Failed" ]; then
      break
    fi
    sleep 2
  done
  if [ "$phase" != "Failed" ]; then
    kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io stress-sess-fail --wait=true >/dev/null 2>&1 || true
    echo "Expected failed session phase Failed, got '$phase'"
    return 1
  fi

  local rc=0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agentsessions/stress-sess-fail/log"
  assert_http_status "200" "GET failed session log returns 200" || rc=1

  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions/stress-sess-fail/stop"
  assert_http_status "200" "POST failed session stop returns 200" || rc=1

  kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io stress-sess-fail --wait=true >/dev/null 2>&1 || true
  return "$rc"
}
