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
  prompt: "stress session"
EOF
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agentsessions/stress-sess-1"
  assert_http_status "200" "GET agentsession" || return 1
  kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io stress-sess-1 --wait=true >/dev/null
}

# KA-81: AgentSession targeting a worker Agent is rejected with 422
case_sessions_02_wrong_role_rejected() {
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions" \
    '{"metadata":{"name":"stress-sess-on-worker"},"spec":{"agentRef":{"name":"stress-worker"},"prompt":"hi"}}'
  assert_http_status "422" "Session on worker must be rejected with 422" || return 1
}

# Verify daemon auth rejects unauthenticated requests (401)
case_sessions_03_unauth_rejected() {
  rest_call none GET "/api/v1/namespaces/${STRESS_NS}/agentsessions"
  assert_http_status "401" "Unauthenticated GET agentsessions returns 401" || return 1
}
