#!/usr/bin/env bash
# Area V: A2A audit stream (KA-75 M5 / KA-203) — the operator audit sink REST:
# mesh-token-only ingest (sender derived from the token), RBAC-scoped query,
# and the exported A2A metrics.

# KA-203 M5: the audit ingest is mesh-token only (the sender identity is derived
# from the kubeadp-mesh ServiceAccount token, never from the body); user tokens
# and anonymous callers are refused.
case_audit_01_ingest_is_mesh_only() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local body='{"rows":[{"timestamp":1700000000,"fromAgentId":"stress-worker","toAgentId":"stress-worker","messageId":"stress-audit-m-1","outcome":"queued"}]}'
  rest_call none POST "/api/v1/a2a/v1/audit" "$body"
  assert_http_status "401" "unauthenticated audit ingest is rejected" || return 1
  rest_call viewer POST "/api/v1/a2a/v1/audit" "$body"
  assert_http_status "401" "user-token audit ingest is rejected (mesh only)" || return 1
  rest_call admin POST "/api/v1/a2a/v1/audit" "$body"
  assert_http_status "401" "admin user-token audit ingest is rejected (mesh only)" || return 1
}

# KA-203 M5: a kubeadp-mesh audience token that is not bound to an Agent pod is
# refused — the operator derives the sender from the pod the token is bound to
# (TokenReview extras), so a bare --audience token has no principal.
case_audit_02_mesh_token_without_agent_pod_rejected() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local mesh_token
  mesh_token="$(kctl -n "$STRESS_NS" create token stress-viewer --audience=kubeadp-mesh --duration=10m 2>/dev/null || true)"
  if [[ -z "$mesh_token" ]]; then
    fail_case "mesh audience token created" "empty" "kubectl create token --audience failed" || return 1
  fi
  local body='{"rows":[{"timestamp":1700000000,"fromAgentId":"stress-worker","toAgentId":"stress-worker","messageId":"stress-audit-m-2","outcome":"queued"}]}'
  local status
  status="$(curl -s -o /dev/null -w '%{http_code}' -X POST "${STRESS_BASE_URL}/api/v1/a2a/v1/audit" \
    -H "Authorization: Bearer ${mesh_token}" -H 'Content-Type: application/json' \
    --data-binary "$body" 2>/dev/null || true)"
  assert_contains "$status" "403" "mesh token without an agent pod is forbidden" || return 1
}

# KA-203 M5: the audit query is RBAC-scoped (agents/a2a/audit get); a
# namespace-scoped admin reads the ring shape, unauthenticated and
# no-permission callers are refused.
case_audit_03_query_rbac() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  ensure_worker_agent "stress-worker" "opencode"
  rest_call none GET "/api/v1/a2a/v1/audit"
  assert_http_status "401" "unauthenticated audit query is rejected" || return 1
  rest_call no-perm GET "/api/v1/a2a/v1/audit"
  assert_http_status "403" "no-permission audit query is rejected" || return 1
  rest_call admin GET "/api/v1/a2a/v1/audit"
  assert_http_status "200" "admin audit query is allowed" || return 1
  assert_jq "$REST_BODY" '.rows | type == "array"' "audit query returns rows" || return 1
  assert_jq "$REST_BODY" '.total | type == "number"' "audit query returns total" || return 1
  assert_jq "$REST_BODY" '.truncated | type == "boolean"' "audit query returns truncated flag" || return 1
  # Namespace filter + limit are accepted query parameters.
  rest_call admin GET "/api/v1/a2a/v1/audit?namespace=${STRESS_NS}&limit=10"
  assert_http_status "200" "audit query honors namespace/limit filters" || return 1
  assert_jq "$REST_BODY" '.rows | length <= 10' "audit query limit is honored" || return 1
}

# A2A audit metrics are registered lazily when A2A audit is enabled; when
# disabled by default, /metrics still serves standard operator metrics.
case_audit_04_metrics_exported() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local out
  out="$(curl -sS "${STRESS_BASE_URL}/metrics" 2>/dev/null || true)"
  assert_contains "$out" "go_goroutines" "/metrics exports prometheus metrics" || return 1
  if [[ "$out" == *"kubeadp_a2a_messages_total"* ]]; then
    assert_contains "$out" "kubeadp_a2a_denied_total" "denied_total metric exported when audit enabled" || return 1
    assert_contains "$out" "kubeadp_a2a_bundle_age_seconds" "bundle_age_seconds metric exported when audit enabled" || return 1
  fi
}
