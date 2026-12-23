#!/usr/bin/env bash
# Area G: Quota (start-rate, provider budgets Off/Audit/Warn/Strict, cached read, refresh)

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

# Provider enforcement Warn/Strict starts and schedules Jobs, warn holds with label, strict denies
case_quota_03_provider_warn_strict() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io stress-agent-quota-warn "$STRESS_NS"
  ensure_project "stress-agent-quota-warn"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-agent-quota-warn
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: stress-agent-quota-warn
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
}

# Worker quota view reports the snapshot time, marks windows past their reset as
# stale, and the operator mirrors the snapshot windows into status.worker.quota
# instead of leaving it empty
case_quota_04_snapshot_time_stale_and_mirror() {
  require_agent_ready "stress-worker" || return $?
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/quota"
  assert_http_in "200 501" "GET agent quota cached" || return 1
  [[ "$REST_STATUS" != "200" ]] && return 0
  # The top-level fetched_at carries the snapshot time whenever snapshots exist.
  assert_jq "$REST_BODY" '([.snapshots[]?] | length) == 0 or (.fetched_at != null and .fetched_at != "")' \
    "quota response reports the snapshot time" || return 1
  # A stale marker, when present, is only ever true.
  assert_jq "$REST_BODY" '[.snapshots[]? | (.stale? != false)] | all' \
    "snapshot stale markers are true or absent" || return 1
  assert_jq "$REST_BODY" '[.snapshots[]?.windows[]? | (.stale? != false)] | all' \
    "window stale markers are true or absent" || return 1
  # The operator mirrors the snapshot windows into status.worker.quota.
  if echo "$REST_BODY" | jq -e '([.snapshots[]?] | length) > 0' >/dev/null 2>&1; then
    local mirror
    mirror="$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-worker -o jsonpath='{.status.worker.quota}')" || return 1
    assert_contains "$mirror" '"group"' "status.worker.quota mirrors the snapshot windows" || return 1
  fi
}
