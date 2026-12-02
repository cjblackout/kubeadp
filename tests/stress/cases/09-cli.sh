#!/usr/bin/env bash
# Area I: CLI (kubeoc and agent-run table-driven commands)

KUBEOC_BIN="${KUBEOC_BIN:-kubeoc}"

# Table-driven kubeoc CLI checks (get agents/jobs/cronjobs/teams/sessions)
case_cli_01_kubeoc_table() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "$KUBEOC_BIN" >/dev/null 2>&1; then
    return 0
  fi
  local cmds=(
    "get agents -n $STRESS_NS"
    "get jobs -n $STRESS_NS"
    "get cronjobs -n $STRESS_NS"
    "team ls -n $STRESS_NS"
    "get sessions -n $STRESS_NS"
    "get projects -n $STRESS_NS"
  )
  local c
  for c in "${cmds[@]}"; do
    # shellcheck disable=SC2086
    "$KUBEOC_BIN" $c >/dev/null || {
      fail_case "exit 0" "non-zero" "$KUBEOC_BIN $c"
      return 1
    }
  done
}
