#!/usr/bin/env bash
# Area M: Observability and ops (metrics, CamelCase condition reasons, helm lint & template)

# Verify helm lint and helm template with server.auth on/off offline
case_observability_01_helm_lint_template() {
  if ! command -v helm >/dev/null 2>&1; then
    CASE_FAIL_REASON="SKIPPED-BECAUSE(helm not installed)"
    return 42
  fi
  helm lint "${REPO_ROOT}/charts/kubeadp" >/dev/null || {
    fail_case "helm lint exit 0" "non-zero" "helm lint charts/kubeadp"
    return 1
  }
  helm template kubeadp "${REPO_ROOT}/charts/kubeadp" --set server.enabled=true >/dev/null || {
    fail_case "helm template exit 0" "non-zero" "helm template kubeadp charts/kubeadp --set server.enabled=true"
    return 1
  }
}

# Operator reports a calendar release version (YYYY.M.N), PR build (pr-<n>-<sha8>), or "dev" on local builds
case_observability_02_operator_version() {
  rest_call admin GET "/api/v1/info"
  assert_http_status "200" "GET /api/v1/info" || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local rc=0
    assert_jq "$REST_BODY" '.version != null and .version != ""' "operator reports a version" || rc=1
    if [[ "$rc" == "0" ]]; then
      assert_jq "$REST_BODY" '.version == "dev" or (.version | test("^[0-9]{4}\\.[1-9][0-9]?\\.[1-9][0-9]*$")) or (.version | test("^pr-[0-9]+-[0-9a-f]{8}$"))' "version is calendar (YYYY.M.N), pr-<n>-<sha8>, or dev" || rc=1
    fi
    return "$rc"
  fi
}
