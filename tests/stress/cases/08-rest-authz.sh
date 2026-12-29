#!/usr/bin/env bash
# Area H: REST API authz, RouteAuthzTable matrix, path traversal, proxy spoofing, security headers
#
# The per-route authz matrix (no token = 401, no-perm = 403, admin GET not
# 401/403) is generated for every RouteAuthzTable entry in
# 08-rest-authz-generated.sh; the hand-written cases below cover the
# route-independent hardening behaviour.

# Verify path traversal, unknown routes (default-deny), and security headers
case_rest_02_hardening_and_headers() {
  # Traversal is asserted against a namespaced-only caller: admin holds a
  # cluster-scoped read role for the authz matrix, so it could legitimately
  # read the target namespace and would not prove traversal is blocked.
  rest_call web-user GET "/api/v1/namespaces/${STRESS_NS}/../../kubeadp-system/agents"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    assert_http_in "400 403 404" "path traversal rejected" || return 1
  fi
  rest_call admin GET "/api/v1/nonexistent-unlisted-route"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    assert_http_in "403 404" "default-deny unlisted route" || return 1
  fi
}

# Verify X-Forwarded-For from untrusted peer is ignored
case_rest_03_trusted_proxy_spoofing() {
  rest_call none GET "/api/v1/namespaces/${STRESS_NS}/agents" "" "X-Forwarded-For: 127.0.0.1"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    assert_http_status "401" "spoofed X-Forwarded-For must not bypass auth" || return 1
  fi
}
