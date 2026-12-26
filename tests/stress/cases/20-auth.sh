#!/usr/bin/env bash
# Area: Authentication paths (bearer token and OIDC ID-token bearer)

# Verify ServiceAccount bearer token and OIDC ID-token bearer authentication
case_auth_01_bearer_and_oidc() {
  # 1. Valid ServiceAccount bearer token succeeds; unauthenticated returns 401
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    assert_http_status "200" "admin bearer token accepted" || return 1
  fi

  rest_call none GET "/api/v1/namespaces/${STRESS_NS}/agents"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    assert_http_status "401" "unauthenticated request rejected" || return 1
  fi

  # 2. An ID token of the identity provider is a bearer token too; a changed one is refused.
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  local STRESS_BASE_URL="$STRESS_BASE_URL" STRESS_SERVER_SVC="$STRESS_SERVER_SVC"
  local STRESS_SERVER_DEPLOY="$STRESS_SERVER_DEPLOY" STRESS_OPERATOR_NS="$STRESS_OPERATOR_NS"
  local -x CURL_CA_BUNDLE="${CURL_CA_BUNDLE:-}"
  local side_dir
  side_dir="$(mktemp -d)"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_register "rm -rf '${side_dir}'"
  use_side_server "$side_dir" || return 1
  local id_token
  id_token="$(side_id_token)" || return 1
  [[ -n "$id_token" ]] || { fail_case "the provider issues an ID token" "(empty)" "side_id_token"; return 1; }
  local url="${STRESS_BASE_URL}/api/v1/namespaces/${STRESS_NS}/agents" code
  code="$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer ${id_token}" "$url")"
  assert_eq "200" "$code" "an ID token is accepted" || return 1
  code="$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer ${id_token%.*}.AAAA" "$url")"
  assert_eq "401" "$code" "an ID token with another signature is refused" || return 1
}

# When OIDC is enabled the server reports its own view of the provider from its
# last probe (/auth/config carries providerAvailable), so the sign-in page can
# show an outage instead of redirecting to a provider that will not answer.
case_auth_02_oidc_config_reports_availability() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  local STRESS_BASE_URL="$STRESS_BASE_URL" STRESS_SERVER_SVC="$STRESS_SERVER_SVC"
  local STRESS_SERVER_DEPLOY="$STRESS_SERVER_DEPLOY" STRESS_OPERATOR_NS="$STRESS_OPERATOR_NS"
  local -x CURL_CA_BUNDLE="${CURL_CA_BUNDLE:-}"
  local side_dir
  side_dir="$(mktemp -d)"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_register "rm -rf '${side_dir}'"
  use_side_server "$side_dir" || return 1
  rest_call none GET "/auth/config"
  assert_http_status "200" "GET /auth/config is public" || return 1
  assert_jq "$REST_BODY" '.providerAvailable == true' "config reports that the provider answers" || return 1
}
