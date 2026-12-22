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

# kubeadp-cli help wording: no legacy 'agent-run' API name, no 'agy' shorthand, and 'antigravity' only in allowed contexts (the Antigravity remote-control daemon / --engine value examples), across the help of every subcommand
case_cli_03_help_wording() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "$KUBEADP_CLI_BIN" >/dev/null 2>&1; then
    return 0
  fi

  # Recursively print `kubeadp-cli` --help and every subcommand's help,
  # following the subcommand names listed under each "Commands:" section.
  collect_help() {
    local depth="$1"
    shift
    local -a p=("$@")
    local h sub
    h=$("$KUBEADP_CLI_BIN" ${p[@]+"${p[@]}"} --help 2>&1) || return 0
    printf '\n=== %s ===\n%s\n' "${p[*]:-root}" "$h"
    (( depth >= 6 )) && return 0
    while IFS= read -r sub; do
      [[ -n "$sub" ]] || continue
      collect_help $((depth + 1)) ${p[@]+"${p[@]}"} "$sub"
    done < <(printf '%s\n' "$h" | awk '/^Commands:/{f=1;next} f && /^$/{f=0} f && NF{print $1}')
  }
  local all_help
  all_help=$(collect_help 0) || {
    fail_case "kubeadp-cli --help succeeds" "command failed" "$KUBEADP_CLI_BIN --help"
    return 1
  }
  [[ -n "$all_help" ]] || {
    fail_case "help text collected" "empty" "$KUBEADP_CLI_BIN --help"
    return 1
  }

  # Legacy 'agent-run' API name must not be user-facing (env vars are
  # AGENT_RUN_* with underscores, so they do not match this hyphenated term).
  if grep -qi 'agent-run' <<<"$all_help"; then
    fail_case "no 'agent-run' in help" "agent-run found" "grep -qi agent-run <<<'kubeadp-cli ... --help'"
    return 1
  fi

  # The 'agy' shorthand must not appear as a standalone word.
  if grep -qiE '\bagy\b' <<<"$all_help"; then
    fail_case "no 'agy' in help" "agy found" "grep -qiE '\\bagy\\b' <<<'kubeadp-cli ... --help'"
    return 1
  fi

  # 'antigravity' is allowed only in the Antigravity remote-control daemon
  # docs and as an --engine value example; anything else implies it is the
  # only engine.
  local bad_ag
  bad_ag=$(grep -i 'antigravity' <<<"$all_help" | grep -ivE 'remote-control daemon|engine|one of:')
  if [[ -n "$bad_ag" ]]; then
    fail_case "antigravity only in allowed help contexts" "unexpected: ${bad_ag:0:200}" "grep antigravity <<<'kubeadp-cli ... --help'"
    return 1
  fi

  # The shared global --remote flag must say it talks to the kubeadp worker.
  grep -q 'kubeadp worker' <<<"$all_help" || {
    fail_case "help mentions 'kubeadp worker'" "missing" "grep 'kubeadp worker' <<<'kubeadp-cli ... --help'"
    return 1
  }
}
