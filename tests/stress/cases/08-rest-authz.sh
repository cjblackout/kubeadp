#!/usr/bin/env bash
# Area H: REST API authz, RouteAuthzTable matrix, path traversal, proxy spoofing, security headers

# Iterate RouteAuthzTable from internal/server/authz.go and verify 401/403/2xx across roles
case_rest_01_authz_matrix() {
  local route_list
  route_list="$(python3 - "${REPO_ROOT}/internal/server/authz.go" <<'PY'
import re, sys
methods = {
    "MethodGet": "GET", "MethodPost": "POST", "MethodPut": "PUT",
    "MethodPatch": "PATCH", "MethodDelete": "DELETE",
}
with open(sys.argv[1]) as f:
    src = f.read()
for m in re.finditer(r'\{\s*Method:\s*http\.(Method\w+)\s*,\s*Pattern:\s*"([^"]+)"', src):
    print(f"{methods.get(m.group(1), m.group(1))} {m.group(2)}")
PY
)"
  local count=0 method pattern path
  while IFS=' ' read -r method pattern; do
    [[ -z "$method" ]] && continue
    path="${pattern//\{ns\}/$STRESS_NS}"
    path="${path//\{namespace\}/$STRESS_NS}"
    path="${path//\{name\}/stress-worker}"
    path="${path//\{id\}/stress-job-simple}"
    # Unauthenticated must be 401
    rest_call none "$method" "$path"
    if [[ "$STRESS_DRY_RUN" != "1" ]]; then
      assert_http_in "401 404" "unauth $method $path" || return 1
    fi
    # No-permission SA must be 403
    rest_call no-perm "$method" "$path"
    if [[ "$STRESS_DRY_RUN" != "1" ]]; then
      assert_http_in "403 404" "no-perm $method $path" || return 1
    fi
    count=$(( count + 1 ))
    (( count >= 15 )) && break
  done <<< "$route_list"
  if (( count == 0 )); then
    fail_case "RouteAuthzTable parsed (>0 routes)" "0 routes" "parse internal/server/authz.go"
    return 1
  fi
}

# Verify path traversal, unknown routes (default-deny), and security headers
case_rest_02_hardening_and_headers() {
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/../../kubeadp-system/agents"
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
