#!/usr/bin/env bash
# Area L: Engine parity matrix (opencode, claude, antigravity against routes.json)

# Every worker endpoint for opencode returns success or 501 {"code":"unsupported"}, never shelling out to antigravity
case_parity_01_opencode_endpoints() {
  local routes_file="${REPO_ROOT}/src/kubeadp-agent/docs/routes.json"
  if [[ ! -f "$routes_file" ]]; then
    CASE_FAIL_REASON="SKIPPED-BECAUSE(routes.json not present)"
    return 42
  fi
  local endpoints=("models" "remote-control/status")
  local ep
  for ep in "${endpoints[@]}"; do
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/${ep}"
    if [[ "$STRESS_DRY_RUN" != "1" ]]; then
      assert_http_in "200 501" "worker/${ep} returns 200 or 501" || return 1
      assert_not_contains "$REST_BODY" "antigravity" "worker/${ep} must never shell out to antigravity" || return 1
    fi
  done
}
