#!/usr/bin/env bash
# Area I: CLI (kubeadp-cli table-driven commands)

KUBEADP_CLI_BIN="${KUBEADP_CLI_BIN:-kubeadp-cli}"

# Table-driven kubeadp-cli CLI checks (get agents/jobs/cronjobs/teams/sessions)
case_cli_01_table() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  command -v "$KUBEADP_CLI_BIN" >/dev/null 2>&1 || {
    fail_case "kubeadp-cli available" "not found ($KUBEADP_CLI_BIN)" "fetch_cli in run.sh"
    return 1
  }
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
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  command -v "$KUBEADP_CLI_BIN" >/dev/null 2>&1 || {
    fail_case "kubeadp-cli available" "not found ($KUBEADP_CLI_BIN)" "fetch_cli in run.sh"
    return 1
  }
  local name="stress-sess-cli"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io "$name" "$STRESS_NS"
  ensure_orchestrator "stress-orch" "stress-team" || return $?
  "$KUBEADP_CLI_BIN" session apply "$name" --agent stress-orch --project stress-orch -n "$STRESS_NS" >/dev/null 2>&1 || {
    fail_case "exit 0" "non-zero" "$KUBEADP_CLI_BIN session apply $name --agent stress-orch --project stress-orch -n $STRESS_NS"
    return 1
  }
  "$KUBEADP_CLI_BIN" session delete "$name" -n "$STRESS_NS" >/dev/null 2>&1 || {
    fail_case "exit 0" "non-zero" "$KUBEADP_CLI_BIN session delete $name -n $STRESS_NS"
    return 1
  }
}

# kubeadp-cli help wording: no legacy 'agent-run' API name, no 'agy' shorthand, and 'antigravity' only in allowed contexts (the Antigravity remote-control daemon / --engine value examples), across the help of every subcommand
case_cli_03_help_wording() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  command -v "$KUBEADP_CLI_BIN" >/dev/null 2>&1 || {
    fail_case "kubeadp-cli available" "not found ($KUBEADP_CLI_BIN)" "fetch_cli in run.sh"
    return 1
  }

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
  bad_ag=$(grep -i 'antigravity' <<<"$all_help" | grep -ivE 'remote-control daemon|engine|one of:' || true)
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

# Deletion confirmation: a deletion command without a terminal (piped stdin)
# proceeds exactly as before (no question), --yes always proceeds, and on a
# terminal a "no" answer changes nothing and exits non-zero. Uses session
# apply/delete so the deletion is real and verifiable.
case_cli_04_deletion_confirmation() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  command -v "$KUBEADP_CLI_BIN" >/dev/null 2>&1 || {
    fail_case "kubeadp-cli available" "not found ($KUBEADP_CLI_BIN)" "fetch_cli in run.sh"
    return 1
  }
  ensure_orchestrator "stress-orch" "stress-team" || return $?
  local name="stress-sess-confirm"
  cleanup_k8s agentsessions.kubeadp.io "$name" "$STRESS_NS"
  apply_session() {
    "$KUBEADP_CLI_BIN" session apply "$name" --agent stress-orch --project stress-orch -n "$STRESS_NS" >/dev/null 2>&1 || {
      fail_case "session apply exit 0" "non-zero" "$KUBEADP_CLI_BIN session apply $name --agent stress-orch --project stress-orch -n $STRESS_NS"
      return 1
    }
  }
  session_exists() {
    "$KUBEADP_CLI_BIN" get sessions -n "$STRESS_NS" 2>/dev/null | grep -q "$name"
  }

  # The deletion is accepted at once; the finalizer removes the object later.
  _session_gone() { ! session_exists; }
  expect_gone() { wait_until 30 2 "session $name removed ($1)" _session_gone; }

  # 1. No terminal (piped stdin): no question is asked, the deletion proceeds
  #    and the session is removed -> exit 0.
  if apply_session; then
    printf 'n\n' | "$KUBEADP_CLI_BIN" session delete "$name" -n "$STRESS_NS" >/dev/null 2>&1 || {
      fail_case "no-tty delete proceeds (exit 0)" "non-zero" "$KUBEADP_CLI_BIN session delete $name -n $STRESS_NS (stdin piped)"
      return 1
    }
    expect_gone "no-tty delete" || return 1
  fi

  # 2. --yes skips the question and deletes -> exit 0.
  if apply_session; then
    "$KUBEADP_CLI_BIN" session delete "$name" -n "$STRESS_NS" --yes >/dev/null 2>&1 || {
      fail_case "--yes delete proceeds (exit 0)" "non-zero" "$KUBEADP_CLI_BIN session delete $name -n $STRESS_NS --yes"
      return 1
    }
    expect_gone "--yes delete" || return 1
  fi

  # 3. On a terminal, a "no" answer aborts: non-zero exit and the session is
  #    unchanged. The terminal is opened in the worker pod, which has the same
  #    CLI and `script`; the host running the suite may not allow one.
  local pod
  pod="$(kctl -n "$STRESS_NS" get pods -l kubeadp.io/agent=stress-worker -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  [[ -n "$pod" ]] || { fail_case "stress-worker pod" "empty" "get pod"; return 1; }
  # `bash -s -`: kctl passes stdin on only with a lone "-" among its arguments.
  delete_on_tty() {
    printf 'export KUBEADP_SERVER=%q KUBEADP_TOKEN=%q\nprintf "%s\\n" | script -qec "kubeadp-cli session delete %s -n %s" /dev/null\n' \
      "http://${STRESS_SERVER_SVC}.${STRESS_OPERATOR_NS}.svc:${STRESS_SERVER_PORT}" "${ROLE_TOKENS[admin]}" "$1" "$name" "$STRESS_NS" |
      kctl -n "$STRESS_NS" exec -i "$pod" -c kubeadp-agent -- bash -s - >/dev/null 2>&1
  }
  apply_session || { fail_case "session apply exit 0" "non-zero" "session apply $name"; return 1; }
  if delete_on_tty n; then
    fail_case "tty 'no' answer aborts (non-zero)" "exit 0" "session delete $name (answered no)"
    return 1
  fi
  session_exists || {
    fail_case "tty 'no' answer leaves the session" "deleted" "session delete $name (answered no)"
    return 1
  }
  # 4. On a terminal, a "yes" answer proceeds and deletes -> exit 0.
  if ! delete_on_tty y; then
    fail_case "tty 'yes' answer proceeds (exit 0)" "non-zero" "session delete $name (answered yes)"
    return 1
  fi
  expect_gone "answered yes" || return 1
  return 0
}
