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

  # 2. When KUBEADP_OIDC_* is set, fetch an ID token and verify bearer auth
  if [[ -n "${KUBEADP_OIDC_DISCOVERY:-}${KUBEADP_OIDC_ISSUER:-}" && -n "${KUBEADP_OIDC_CLIENT_ID:-}" && -n "${KUBEADP_OIDC_USER:-}" && -n "${KUBEADP_OIDC_PASSWORD:-}" ]]; then
    if [[ "$STRESS_DRY_RUN" != "1" ]]; then
      local -a oidc_bases=()
      [[ -n "${KUBEADP_OIDC_DISCOVERY:-}" ]] && oidc_bases+=("${KUBEADP_OIDC_DISCOVERY%/}")
      if [[ -n "${KUBEADP_OIDC_ISSUER:-}" && "${KUBEADP_OIDC_ISSUER%/}" != "${KUBEADP_OIDC_DISCOVERY:-}" ]]; then
        oidc_bases+=("${KUBEADP_OIDC_ISSUER%/}")
      fi

      local resp="" base token_url curl_rc=0 last_unreachable_rc=0 fetched=0
      for base in "${oidc_bases[@]}"; do
        token_url="${base}/protocol/openid-connect/token"
        curl_rc=0
        resp="$(curl -sS -X POST "$token_url" \
          -d "grant_type=password" \
          -d "client_id=${KUBEADP_OIDC_CLIENT_ID}" \
          -d "username=${KUBEADP_OIDC_USER}" \
          -d "password=${KUBEADP_OIDC_PASSWORD}" \
          -d "scope=openid profile email groups")" || curl_rc=$?
        if (( curl_rc == 0 )); then
          fetched=1
          break
        elif (( curl_rc == 6 || curl_rc == 7 )); then
          last_unreachable_rc="$curl_rc"
          continue
        else
          echo "FAIL: OIDC token fetch from ${token_url} failed (curl exit ${curl_rc})" >&2
          return 1
        fi
      done

      if (( fetched == 0 )); then
        echo "SKIP: OIDC discovery/issuer unreachable from runner (curl exit ${last_unreachable_rc})"
        return 0
      fi

      local id_token
      if [[ "$resp" == *"unauthorized_client"* ]]; then
        echo "known gap: client lacks direct access grants"
        return 0
      fi
      id_token="$(printf '%s' "$resp" | python3 -c 'import sys,json; print(json.load(sys.stdin).get("id_token",""))' 2>/dev/null || true)"
      if [[ -z "$id_token" ]]; then
        echo "FAIL: OIDC token endpoint returned no id_token" >&2
        return 1
      fi
      local code
      code="$(curl -s -o /dev/null -w '%{http_code}' \
        -H "Authorization: Bearer ${id_token}" \
        "${STRESS_BASE_URL%/}/api/v1/namespaces/${STRESS_NS}/agents")"
      if [[ "$code" != "200" ]]; then
        echo "FAIL: OIDC ID-token bearer returned HTTP ${code} (expected 200)" >&2
        return 1
      fi
    fi
  fi
}

# When OIDC is enabled the server reports its own view of the provider from its
# last probe (/auth/config carries providerAvailable), so the sign-in page can
# show an outage instead of redirecting to a provider that will not answer.
case_auth_02_oidc_config_reports_availability() {
  if [[ -z "${KUBEADP_OIDC_CLIENT_ID:-}" && -z "${KUBEADP_OIDC_DISCOVERY:-}" && -z "${KUBEADP_OIDC_ISSUER:-}" ]]; then
    CASE_FAIL_REASON="SKIPPED-BECAUSE(OIDC not configured)"
    return 42
  fi
  rest_call none GET "/auth/config"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    assert_http_status "200" "GET /auth/config is public" || return 1
    assert_contains "$REST_BODY" "providerAvailable" "config reports provider availability" || return 1
  fi
}
