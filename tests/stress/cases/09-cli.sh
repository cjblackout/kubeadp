#!/usr/bin/env bash
# Area I: CLI (kubeadp-cli table-driven commands)

KUBEADP_CLI_BIN="${KUBEADP_CLI_BIN:-kubeadp-cli}"

# Table-driven kubeadp-cli CLI checks (get agents/jobs/cronjobs/teams/sessions)
case_cli_01_table() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "$KUBEADP_CLI_BIN" >/dev/null 2>&1; then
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
    "$KUBEADP_CLI_BIN" $c >/dev/null || {
      fail_case "exit 0" "non-zero" "$KUBEADP_CLI_BIN $c"
      return 1
    }
  done
}

# Verify kubeadp-cli session apply/delete create and remove an AgentSession via the server
case_cli_02_session_apply_delete() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "$KUBEADP_CLI_BIN" >/dev/null 2>&1; then
    return 0
  fi
  local name="stress-sess-cli"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io "$name" "$STRESS_NS"
  "$KUBEADP_CLI_BIN" session apply "$name" --agent stress-orch -n "$STRESS_NS" >/dev/null 2>&1 || {
    fail_case "exit 0" "non-zero" "$KUBEADP_CLI_BIN session apply $name --agent stress-orch -n $STRESS_NS"
    return 1
  }
  "$KUBEADP_CLI_BIN" session delete "$name" -n "$STRESS_NS" >/dev/null 2>&1 || {
    fail_case "exit 0" "non-zero" "$KUBEADP_CLI_BIN session delete $name -n $STRESS_NS"
    return 1
  }
}
