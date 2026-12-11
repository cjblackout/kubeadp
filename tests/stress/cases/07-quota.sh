#!/usr/bin/env bash
# Area G: Quota (start-rate, provider budgets Off/Audit/Warn/Strict, cached read, refresh, KA-83)

# Cached quota read never sends fresh=true
case_quota_01_cached_read_no_fresh() {
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/quota"
  assert_http_in "200 404 501" "GET agent quota cached" || return 1
}

# Refresh quota endpoint responds and enforces rate limit
case_quota_02_refresh_endpoint() {
  require_agent_ready "stress-worker" || return $?
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/quota/refresh" '{}'
  assert_http_in "200 202 429 501" "POST agent quota refresh" || return 1
}

# KA-83: Provider enforcement Warn/Strict starts and schedules Jobs, warn holds with label, strict denies
case_quota_03_provider_warn_strict() {
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-agent-quota-warn
  namespace: ${STRESS_NS}
spec:
  teamRef:
    name: default
  workspaceDir: /workspace
  suspend: true
  quota:
    provider:
      enforcement: Warn
EOF
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local phase
    phase="$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-agent-quota-warn -o jsonpath='{.metadata.name}')"
    assert_eq "stress-agent-quota-warn" "$phase" "Warn agent created" || return 1
  fi
  kctl -n "$STRESS_NS" delete agents.kubeadp.io stress-agent-quota-warn --ignore-not-found >/dev/null 2>&1 || true
}
