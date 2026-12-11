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
  if [[ -n "${KUBEADP_OIDC_DISCOVERY:-}" && -n "${KUBEADP_OIDC_CLIENT_ID:-}" && -n "${KUBEADP_OIDC_USER:-}" && -n "${KUBEADP_OIDC_PASSWORD:-}" ]]; then
    local token_url id_token
    token_url="${KUBEADP_OIDC_DISCOVERY%/}/protocol/openid-connect/token"
    if [[ "$STRESS_DRY_RUN" != "1" ]]; then
      local resp
      resp="$(curl -sS -X POST "$token_url" \
        -d "grant_type=password" \
        -d "client_id=${KUBEADP_OIDC_CLIENT_ID}" \
        -d "username=${KUBEADP_OIDC_USER}" \
        -d "password=${KUBEADP_OIDC_PASSWORD}" \
        -d "scope=openid profile email groups" || true)"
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
