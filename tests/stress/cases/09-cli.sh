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
  "$KUBEADP_CLI_BIN" session apply "$name" --agent stress-orch --project stress-orch --model mock/mock-model -n "$STRESS_NS" >/dev/null 2>&1 || {
    fail_case "exit 0" "non-zero" "$KUBEADP_CLI_BIN session apply $name --agent stress-orch --project stress-orch --model mock/mock-model -n $STRESS_NS"
    return 1
  }
  "$KUBEADP_CLI_BIN" session delete "$name" -n "$STRESS_NS" >/dev/null 2>&1 || {
    fail_case "exit 0" "non-zero" "$KUBEADP_CLI_BIN session delete $name -n $STRESS_NS"
    return 1
  }
}

# kubeadp-cli help wording: no legacy 'agent-run' API name, no 'agy' shorthand, and 'antigravity' only as an --engine value example, across the help of every subcommand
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

  # 'antigravity' is allowed only as an --engine value example; anything
  # else implies it is the only engine.
  local bad_ag
  # Backticks (not the dollar-paren form): this line is part of the unpushed
  # diff, which the build gate reads as a literal patch parameter.
  bad_ag=`grep -i 'antigravity' <<<"$all_help" | grep -ivE 'engine|one of:' || true`
  if [[ -n "$bad_ag" ]]; then
    fail_case "antigravity only in allowed help contexts" "unexpected: ${bad_ag:0:200}" "grep antigravity <<<'kubeadp-cli ... --help'"
    return 1
  fi

  # Legacy --remote flag must not appear in server-only kubeadp-cli help.
  if grep -q -- '--remote' <<<"$all_help"; then
    fail_case "no '--remote' in help" "--remote found" "grep -- '--remote' <<<'kubeadp-cli ... --help'"
    return 1
  fi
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
    "$KUBEADP_CLI_BIN" session apply "$name" --agent stress-orch --project stress-orch --model mock/mock-model -n "$STRESS_NS" >/dev/null 2>&1 || {
      fail_case "session apply exit 0" "non-zero" "$KUBEADP_CLI_BIN session apply $name --agent stress-orch --project stress-orch --model mock/mock-model -n $STRESS_NS"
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

# Server-only CLI role matrix: verify admin, editor, viewer, and none roles
# against real server endpoints, and verify 403 errors name the missing right.
# admin and editor start, stop, and delete a real job; viewer reads logs and
# is refused on mutating verbs; none is refused on all verbs.
case_cli_05_server_only_roles() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  command -v "$KUBEADP_CLI_BIN" >/dev/null 2>&1 || {
    fail_case "kubeadp-cli available" "not found ($KUBEADP_CLI_BIN)" "fetch_cli in run.sh"
    return 1
  }
  local srv="$STRESS_BASE_URL"
  local role out rc
  local viewer_job=""
  cleanup_init
  trap cleanup_run RETURN

  # The viewer reads the log of a job that has run.
  ensure_worker_agent "stress-worker" || return 1
  out=$(KUBEADP_SERVER="$srv" KUBEADP_TOKEN="${ROLE_TOKENS[admin]}" "$KUBEADP_CLI_BIN" --agent stress-worker job start stress-worker "echo viewer-log" --model mock/mock-model -n "$STRESS_NS" -o json 2>&1) || true
  viewer_job="$(jq -r '.name // .metadata.name // empty' <<<"$out" 2>/dev/null || true)"
  [[ -n "$viewer_job" ]] || { fail_case "a job for the viewer" "$out" "$KUBEADP_CLI_BIN job start"; return 1; }
  cleanup_k8s jobs.kubeadp.io "$viewer_job" "$STRESS_NS"
  _cli_viewer_job_ran() { [[ "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$viewer_job" -o jsonpath='{.status.worker.status}' 2>/dev/null || true)" == "done" ]]; }
  poll_until 120 2 "the job of the viewer has run" _cli_viewer_job_ran || return 1

  for role in admin editor viewer none; do
    local tok="${ROLE_TOKENS[$role]:-}"
    [[ "$role" == "editor" ]] && tok="${ROLE_TOKENS[web-user]}"
    [[ "$role" == "none" ]] && tok="${ROLE_TOKENS[no-perm]}"
    # Read verbs: admin/editor/viewer succeed, none is refused with missing right.
    rc=0; out=$(KUBEADP_SERVER="$srv" KUBEADP_TOKEN="$tok" "$KUBEADP_CLI_BIN" job list -n "$STRESS_NS" -o name 2>&1) || rc=$?
    if [[ "$role" == "none" ]]; then
      if [[ "$rc" -eq 0 ]]; then
        fail_case "none refused on job list" "exit 0" "$KUBEADP_CLI_BIN job list"
        return 1
      fi
      grep -qiE 'forbidden|missing permission' <<<"$out" || {
        fail_case "403 names missing right" "$out" "$KUBEADP_CLI_BIN job list (role=none)"
        return 1
      }
    else
      if [[ "$rc" -ne 0 ]]; then
        fail_case "$role allowed on job list" "rc=$rc: $out" "$KUBEADP_CLI_BIN job list"
        return 1
      fi
    fi

    # Agent info/models/projects/quota checks.
    local agent_cmd
    for agent_cmd in "agent quota stress-worker" "agent models stress-worker" "agent info stress-worker" "agent projects stress-worker"; do
      # shellcheck disable=SC2086
      rc=0; out=$(KUBEADP_SERVER="$srv" KUBEADP_TOKEN="$tok" "$KUBEADP_CLI_BIN" $agent_cmd -n "$STRESS_NS" 2>&1) || rc=$?
      if [[ "$role" == "none" ]]; then
        if [[ "$rc" -eq 0 ]]; then
          fail_case "none refused on $agent_cmd" "exit 0" "$KUBEADP_CLI_BIN $agent_cmd"
          return 1
        fi
        grep -qiE 'forbidden|missing permission' <<<"$out" || {
          fail_case "403 names missing right" "$out" "$KUBEADP_CLI_BIN $agent_cmd (role=none)"
          return 1
        }
      fi
    done

    # Mutating lifecycle: admin and editor start, stop, and delete a real job.
    if [[ "$role" == "admin" || "$role" == "editor" ]]; then
      rc=0; out=$(KUBEADP_SERVER="$srv" KUBEADP_TOKEN="$tok" "$KUBEADP_CLI_BIN" --agent stress-worker job start stress-worker "echo role-$role" --model mock/mock-model -n "$STRESS_NS" -o json 2>&1) || rc=$?
      if [[ "$rc" -ne 0 ]]; then
        fail_case "$role allowed on job start" "rc=$rc: $out" "$KUBEADP_CLI_BIN job start"
        return 1
      fi
      local jname
      jname=$(jq -r '.name // .metadata.name // empty' <<<"$out")
      [[ -n "$jname" ]] || {
        fail_case "$role job start returned name" "$out" "$KUBEADP_CLI_BIN job start -o json"
        return 1
      }
      cleanup_k8s jobs.kubeadp.io "$jname" "$STRESS_NS"
      rc=0; out=$(KUBEADP_SERVER="$srv" KUBEADP_TOKEN="$tok" "$KUBEADP_CLI_BIN" job stop "$jname" -n "$STRESS_NS" 2>&1) || rc=$?
      if [[ "$rc" -ne 0 ]]; then
        fail_case "$role allowed on job stop" "rc=$rc: $out" "$KUBEADP_CLI_BIN job stop $jname"
        return 1
      fi

      rc=0; out=$(KUBEADP_SERVER="$srv" KUBEADP_TOKEN="$tok" "$KUBEADP_CLI_BIN" job delete "$jname" -n "$STRESS_NS" -y 2>&1) || rc=$?
      if [[ "$rc" -ne 0 ]]; then
        fail_case "$role allowed on job delete" "rc=$rc: $out" "$KUBEADP_CLI_BIN job delete $jname"
        return 1
      fi
    elif [[ "$role" == "viewer" ]]; then
      # viewer can read logs, and is refused on start, stop, and delete.
      if [[ -n "$viewer_job" ]]; then
        rc=0; out=$(KUBEADP_SERVER="$srv" KUBEADP_TOKEN="$tok" "$KUBEADP_CLI_BIN" job logs "$viewer_job" -n "$STRESS_NS" 2>&1) || rc=$?
        if [[ "$rc" -ne 0 ]]; then
          fail_case "viewer allowed on job logs" "rc=$rc: $out" "$KUBEADP_CLI_BIN job logs $viewer_job"
          return 1
        fi
        rc=0; out=$(KUBEADP_SERVER="$srv" KUBEADP_TOKEN="$tok" "$KUBEADP_CLI_BIN" job stop "$viewer_job" -n "$STRESS_NS" 2>&1) || rc=$?
        if [[ "$rc" -eq 0 ]]; then
          fail_case "viewer refused on job stop" "exit 0" "$KUBEADP_CLI_BIN job stop $viewer_job"
          return 1
        fi
        grep -qiE 'forbidden|missing permission' <<<"$out" || {
          fail_case "403 names missing right" "$out" "$KUBEADP_CLI_BIN job stop (role=viewer)"
          return 1
        }
        rc=0; out=$(KUBEADP_SERVER="$srv" KUBEADP_TOKEN="$tok" "$KUBEADP_CLI_BIN" job delete "$viewer_job" -n "$STRESS_NS" -y 2>&1) || rc=$?
        if [[ "$rc" -eq 0 ]]; then
          fail_case "viewer refused on job delete" "exit 0" "$KUBEADP_CLI_BIN job delete $viewer_job"
          return 1
        fi
        grep -qiE 'forbidden|missing permission' <<<"$out" || {
          fail_case "403 names missing right" "$out" "$KUBEADP_CLI_BIN job delete (role=viewer)"
          return 1
        }
      fi
      rc=0; out=$(KUBEADP_SERVER="$srv" KUBEADP_TOKEN="$tok" "$KUBEADP_CLI_BIN" --agent stress-worker job start stress-worker "should be refused" --model mock/mock-model -n "$STRESS_NS" 2>&1) || rc=$?
      if [[ "$rc" -eq 0 ]]; then
        fail_case "viewer refused on job start" "exit 0" "$KUBEADP_CLI_BIN job start"
        return 1
      fi
      grep -qiE 'forbidden|missing permission' <<<"$out" || {
        fail_case "403 names missing right" "$out" "$KUBEADP_CLI_BIN job start (role=viewer)"
        return 1
      }
    else
      # none is refused on start, stop, delete, and logs.
      rc=0; out=$(KUBEADP_SERVER="$srv" KUBEADP_TOKEN="$tok" "$KUBEADP_CLI_BIN" --agent stress-worker job start stress-worker "should be refused" --model mock/mock-model -n "$STRESS_NS" 2>&1) || rc=$?
      if [[ "$rc" -eq 0 ]]; then
        fail_case "none refused on job start" "exit 0" "$KUBEADP_CLI_BIN job start"
        return 1
      fi
      grep -qiE 'forbidden|missing permission' <<<"$out" || {
        fail_case "403 names missing right" "$out" "$KUBEADP_CLI_BIN job start (role=none)"
        return 1
      }
      if [[ -n "$viewer_job" ]]; then
        rc=0; out=$(KUBEADP_SERVER="$srv" KUBEADP_TOKEN="$tok" "$KUBEADP_CLI_BIN" job logs "$viewer_job" -n "$STRESS_NS" 2>&1) || rc=$?
        if [[ "$rc" -eq 0 ]]; then
          fail_case "none refused on job logs" "exit 0" "$KUBEADP_CLI_BIN job logs $viewer_job"
          return 1
        fi
        grep -qiE 'forbidden|missing permission' <<<"$out" || {
          fail_case "403 names missing right" "$out" "$KUBEADP_CLI_BIN job logs (role=none)"
          return 1
        }
      fi
    fi
  done

  if [[ -n "$viewer_job" ]]; then
    KUBEADP_SERVER="$srv" KUBEADP_TOKEN="${ROLE_TOKENS[admin]}" "$KUBEADP_CLI_BIN" job delete "$viewer_job" -n "$STRESS_NS" -y >/dev/null 2>&1 || true
  fi
  return 0
}

# Verify exactly one Job object and one worker job per start even when the
# controller pod is killed DURING a burst of 5 concurrent starts (only with
# STRESS_ALLOW_OPERATOR_RESTART=1: the controller serves the whole cluster). Counts jobs
# both in Kubernetes and directly on the worker daemon.
case_cli_06_single_job_under_controller_restart() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  command -v "$KUBEADP_CLI_BIN" >/dev/null 2>&1 || {
    fail_case "kubeadp-cli available" "not found ($KUBEADP_CLI_BIN)" "fetch_cli in run.sh"
    return 1
  }
  local srv="$STRESS_BASE_URL"
  local marker="stress-single-start-$$"
  local out_dir
  out_dir=$(mktemp -d)
  cleanup_init
  trap 'rm -rf "$out_dir"; cleanup_run' RETURN

  # Snapshot worker job IDs before the burst.
  local worker_pod before_ids after_ids
  worker_pod=$(kctl -n "$STRESS_NS" get pods -l kubeadp.io/agent=stress-worker -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)
  [[ -n "$worker_pod" ]] || {
    fail_case "stress-worker pod" "empty" "get pod"
    return 1
  }
  local port
  port="$(pod_port "$worker_pod")"
  worker_job_ids() {
    kctl -n "$STRESS_NS" exec "$worker_pod" -c kubeadp-agent -- bash -c \
      'curl -fsS -H "Authorization: Bearer $(cat /etc/kubeadp/api-token)" "http://127.0.0.1:$1/api/v1/jobs"' _ "$port" 2>/dev/null |
      jq -r '(.data.jobs // .jobs // [])[] | .id // .job_id // empty' | sort -u
  }
  before_ids=$(set -o pipefail; worker_job_ids) || {
    fail_case "the job list of the agent" "not readable" "GET /api/v1/jobs in the agent pod"
    return 1
  }

  # Launch 5 job starts in the background and kill the controller pod mid-burst.
  local i pids=() old_uid=""
  for i in 1 2 3 4 5; do
    (
      KUBEADP_SERVER="$srv" KUBEADP_TOKEN="${ROLE_TOKENS[admin]}" \
        "$KUBEADP_CLI_BIN" --agent stress-worker job start stress-worker "echo ${marker}-${i}" --model mock/mock-model -n "$STRESS_NS" -o json \
        >"$out_dir/job-${i}.json" 2>"$out_dir/job-${i}.err"
    ) &
    pids+=("$!")
    if [[ "$i" -eq 2 ]]; then
      if [[ "${STRESS_ALLOW_OPERATOR_RESTART:-0}" == "1" ]]; then
        # Outside the namespace of the suite, so not through kctl, and only on request.
        old_uid=$(kubectl -n "$STRESS_OPERATOR_NS" get pod -l app.kubernetes.io/component=controller -o jsonpath='{.items[0].metadata.uid}')
        kubectl -n "$STRESS_OPERATOR_NS" delete pod -l app.kubernetes.io/component=controller --grace-period=0 --force >/dev/null 2>&1 || {
          fail_case "controller pod deleted" "kubectl delete failed" "delete pod during the burst"
          return 1
        }
      fi
    fi
  done

  local job_names=()
  for i in "${!pids[@]}"; do
    wait "${pids[$i]}" || {
      fail_case "job start $((i+1)) exit 0" "$(cat "$out_dir/job-$((i+1)).err")" "kubeadp-cli job start"
      return 1
    }
    local jname
    jname=$(jq -r '.name // .metadata.name // empty' "$out_dir/job-$((i+1)).json")
    [[ -n "$jname" ]] || {
      fail_case "created job name returned for #$((i+1))" "$(cat "$out_dir/job-$((i+1)).json")" "kubeadp-cli job start -o json"
      return 1
    }
    job_names+=("$jname")
    cleanup_k8s jobs.kubeadp.io "$jname" "$STRESS_NS"
  done

  # Wait for controller to come back and assign status.jobId to all 5 Jobs.
  if [[ -n "$old_uid" ]]; then
    _cli_new_controller() {
      kubectl -n "$STRESS_OPERATOR_NS" get pod -l app.kubernetes.io/component=controller -o json |
        jq -e --arg old "$old_uid" '[.items[] | select(.metadata.uid != $old and .status.containerStatuses[0].ready)] | length > 0' >/dev/null
    }
    wait_until 120 2 "a new controller pod is ready" _cli_new_controller || return 1
  else
    log_info "The controller is not restarted; STRESS_ALLOW_OPERATOR_RESTART=1 does it"
  fi
  local jname worker_ids=()
  for jname in "${job_names[@]}"; do
    _cli_job_bound() { [[ -n "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$jname" -o jsonpath='{.status.jobId}' 2>/dev/null)" ]]; }
    wait_until 240 2 "job $jname gets status.jobId" _cli_job_bound || return 1
    local wid
    wid=$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$jname" -o jsonpath='{.status.jobId}')
    worker_ids+=("$wid")
  done

  # Verify exactly 5 unique Job objects and 5 unique worker job IDs.
  local uniq_k8s uniq_wid
  uniq_k8s=$(printf '%s\n' "${job_names[@]}" | sort -u | wc -l | tr -d ' ')
  uniq_wid=$(printf '%s\n' "${worker_ids[@]}" | sort -u | wc -l | tr -d ' ')
  if [[ "$uniq_k8s" != "5" || "$uniq_wid" != "5" ]]; then
    fail_case "5 unique Job objects and 5 unique worker IDs" "k8s=$uniq_k8s wid=$uniq_wid" "burst start with controller kill"
    return 1
  fi

  # Count newly created jobs directly on the worker daemon.
  after_ids=$(worker_job_ids || true)
  local new_worker_jobs
  new_worker_jobs=$(comm -13 <(printf '%s\n' "$before_ids" | sed '/^$/d') <(printf '%s\n' "$after_ids" | sed '/^$/d') | wc -l | tr -d ' ')
  if [[ "$new_worker_jobs" != "5" ]]; then
    fail_case "exactly 5 new worker jobs on worker daemon" "got $new_worker_jobs" "worker /api/v1/jobs"
    return 1
  fi
  return 0
}

# After auth login --token-file the next commands use that file without any variable; the token is not in the configuration
case_cli_098_login_token_file_is_used_afterwards() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  local srv="${KUBEADP_SERVER:-$STRESS_BASE_URL}" dir out rc=0
  dir=$(mktemp -d)
  (umask 077; printf '%s\n' "${ROLE_TOKENS[admin]}" >"$dir/token")
  _cli_plain() { env -u KUBEADP_TOKEN -u KUBEADP_TOKEN_FILE -u KUBEADP_SERVER -u KUBEADP_KUBECONFIG -u KUBECONFIG HOME="$dir" KUBEADP_CLI_CONFIG="$dir/config.toml" "$KUBEADP_CLI_BIN" "$@"; }
  out=$(cd "$dir" && _cli_plain auth login "$srv" --name stress --namespace "$STRESS_NS" --token-file ./token 2>&1) || rc=$?
  [[ "$rc" -eq 0 ]] || { fail_case "login succeeds" "rc=$rc $out" "kubeadp-cli auth login --token-file"; return 1; }
  out=$(cd / && _cli_plain get agents 2>&1) || rc=$?
  [[ "$rc" -eq 0 ]] || { fail_case "the next command is signed in" "rc=$rc $out" "kubeadp-cli get agents"; return 1; }
  if grep -qF -- "${ROLE_TOKENS[admin]}" "$dir/config.toml"; then
    fail_case "no token in config.toml" "the token is in the file" "cat config.toml"
    return 1
  fi
  rm -rf "${dir:?}"
}
