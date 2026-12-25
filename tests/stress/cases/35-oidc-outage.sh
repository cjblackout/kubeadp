#!/usr/bin/env bash
# Area: Identity provider (OIDC) outage handling and log-flood guard.
#
# Coverage note:
#   - 20-auth.sh case_auth_01_bearer_and_oidc tests normal bearer + OIDC token auth.
#   - 20-auth.sh case_auth_02_oidc_config_reports_availability checks only that
#     /auth/config contains the providerAvailable key while the provider is up.
#   - Nothing previously proved login behavior while the provider is down,
#     continued validity of existing sessions, recovery when the provider returns,
#     or bounded server log rate during the outage (including policy polling).

# While the OIDC provider is down, /auth/login answers 502 with a clear message,
# /auth/config reports providerAvailable=false, kubeadp-server does not crash,
# existing auth keeps working, recovery restores login, and logs do not flood.
# Red if login hangs/500s, crashes the server, breaks existing sessions, fails to
# recover after the provider returns, or emits >60 log lines/minute on outage.
case_oidc_01_outage_recovery_and_no_log_flood() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  if [[ -z "${KUBEADP_OIDC_CLIENT_ID:-}" && -z "${KUBEADP_OIDC_DISCOVERY:-}" && -z "${KUBEADP_OIDC_ISSUER:-}" ]]; then
    CASE_FAIL_REASON="SKIPPED-BECAUSE(OIDC not configured on server under test)"
    return 42
  fi
  local idp_deploy="${STRESS_OIDC_DEPLOY:-}" idp_ns="${STRESS_OIDC_NS:-$STRESS_NS}"
  if [[ -z "$idp_deploy" ]]; then
    CASE_FAIL_REASON="SKIPPED-BECAUSE(STRESS_OIDC_DEPLOY not set for controlled outage)"
    return 42
  fi
  if [[ "$idp_ns" != "$STRESS_NS" ]]; then
    CASE_FAIL_REASON="SKIPPED-BECAUSE(STRESS_OIDC_NS must equal ${STRESS_NS} to respect kctl namespace guard)"
    return 42
  fi

  cleanup_init
  trap cleanup_run RETURN
  cleanup_register "kctl -n '${idp_ns}' scale deploy '${idp_deploy}' --replicas=1 >/dev/null 2>&1 || true"

  local srv_restarts_before log_start_ts
  srv_restarts_before="$(kctl -n "$STRESS_OPERATOR_NS" get pods -l 'app.kubernetes.io/name=kubeadp,app.kubernetes.io/component=server' \
    -o jsonpath='{.items[0].status.containerStatuses[0].restartCount}' 2>/dev/null || echo "0")"
  log_start_ts="$(date -u +%Y-%m-%dT%H:%M:%SZ)"

  # 1. Confirm healthy baseline before outage.
  rest_call none GET "/auth/config"
  assert_http_status "200" "GET /auth/config baseline returns 200" || return 1
  assert_jq "$REST_BODY" '.providerAvailable == true' "providerAvailable is true before outage" || return 1

  # 2. Take the identity provider down.
  kctl -n "$idp_ns" scale deploy "$idp_deploy" --replicas=0 >/dev/null
  _oidc_idp_down() {
    local r
    r="$(kctl -n "$idp_ns" get deploy "$idp_deploy" -o jsonpath='{.status.readyReplicas}' 2>/dev/null || true)"
    [[ -z "$r" || "$r" == "0" ]]
  }
  poll_until 60 2 "OIDC provider ${idp_deploy} scaled to zero" _oidc_idp_down || return 1

  # 3. /auth/config reports providerAvailable=false.
  _oidc_reports_down() {
    rest_call none GET "/auth/config"
    [[ "$REST_STATUS" == "200" ]] && printf '%s' "$REST_BODY" | jq -e '.providerAvailable == false' >/dev/null 2>&1
  }
  poll_until 60 2 "/auth/config reports providerAvailable=false" _oidc_reports_down || return 1

  # 4. /auth/login returns a clear 502 error instead of crashing or hanging.
  rest_call none GET "/auth/login"
  assert_http_status "502" "GET /auth/login returns 502 while provider is down" || return 1
  assert_contains "$REST_BODY" "identity provider unavailable" "login outage response gives clear text" || return 1

  # 5. Existing bearer authentication and policy polling keep working while provider is down.
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents"
  assert_http_status "200" "existing admin auth keeps working during OIDC outage" || return 1
  rest_call admin GET "/api/v1/a2a/v1/policy?namespace=${STRESS_NS}"
  assert_http_status "200" "policy endpoint keeps serving during OIDC outage" || return 1

  # 6. Server did not crash and /healthz stays 200.
  local srv_restarts_during
  srv_restarts_during="$(kctl -n "$STRESS_OPERATOR_NS" get pods -l 'app.kubernetes.io/name=kubeadp,app.kubernetes.io/component=server' \
    -o jsonpath='{.items[0].status.containerStatuses[0].restartCount}' 2>/dev/null || echo "0")"
  assert_eq "$srv_restarts_before" "$srv_restarts_during" "kubeadp-server did not restart during OIDC outage" || return 1
  rest_call none GET "/healthz"
  assert_http_status "200" "kubeadp-server /healthz stays 200 during OIDC outage" || return 1

  # 7. Check for log flood in kubeadp-server since start of outage.
  local log_lines
  log_lines="$(kctl -n "$STRESS_OPERATOR_NS" logs "deploy/${STRESS_SERVER_DEPLOY}" --since-time="$log_start_ts" 2>/dev/null | wc -l | tr -d ' ')"
  if [[ "${log_lines:-0}" -gt 120 ]]; then
    fail_case "server logs bounded (<= 120 lines during outage window)" "${log_lines} lines" "inspect deploy/${STRESS_SERVER_DEPLOY} logs"
    return 1
  fi

  # 8. Restore the identity provider and verify login recovers.
  kctl -n "$idp_ns" scale deploy "$idp_deploy" --replicas=1 >/dev/null
  _oidc_idp_up() {
    local r
    r="$(kctl -n "$idp_ns" get deploy "$idp_deploy" -o jsonpath='{.status.readyReplicas}' 2>/dev/null || true)"
    [[ "${r:-0}" -ge 1 ]]
  }
  poll_until 90 2 "OIDC provider ${idp_deploy} ready again" _oidc_idp_up || return 1

  _oidc_reports_up() {
    rest_call none GET "/auth/config"
    [[ "$REST_STATUS" == "200" ]] && printf '%s' "$REST_BODY" | jq -e '.providerAvailable == true' >/dev/null 2>&1
  }
  poll_until 60 2 "/auth/config reports providerAvailable=true after recovery" _oidc_reports_up || return 1

  rest_call none GET "/auth/login"
  assert_http_in "302 303" "GET /auth/login redirects again after OIDC provider returns" || return 1
}
