#!/usr/bin/env bash
# Area 27: A worker prepares ONLY the home of its configured default engine at
# startup (and prepares the other engines on-demand before a job/session that
# runs them). The worker's HOME is /data/sessions/home, so the engine homes live
# at /data/sessions/home/<engine-subpath>:
#   opencode    -> .config/opencode   (opencode.json + the A2A plugin)
#   antigravity -> .gemini/config     (the antigravity home directory)
#   claude-code -> (none eagerly; its config is written per session)
# The startup log line names the engine that was prepared.

# The worker's persistent HOME (ServerSessionHomePath), where engine homes live.
EH_HOME="/data/sessions/home"

# The name of the pod running the named agent.
eh_pod() {
  kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=$1" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true
}

# EH_POD must be set. Returns 0 when the startup log line for engine $1 is
# present in the pod's log.
eh_log_prepared() {
  [[ -n "$EH_POD" ]] || return 1
  # Read the log completely first: `| grep -q` ends the pipe early, which fails under pipefail.
  local log
  log="$(kctl -n "$STRESS_NS" logs "$EH_POD" -c kubeadp-agent 2>/dev/null)" || return 1
  jq -neR --arg engine "$1" '[inputs | fromjson? | select(.message == "prepared default engine home" and .engine == $engine)] | length > 0' \
    <<<"$log" >/dev/null
}

# EH_POD must be set. Returns 0 when the path exists inside the worker pod.
eh_path_exists() {
  [[ -n "$EH_POD" ]] || return 1
  kctl -n "$STRESS_NS" exec "$EH_POD" -- test -e "$1" >/dev/null 2>&1
}

# EH_POD must be set. Returns 0 when the path is ABSENT inside the worker pod.
eh_path_absent() {
  [[ -n "$EH_POD" ]] || return 1
  if kctl -n "$STRESS_NS" exec "$EH_POD" -- test -e "$1" >/dev/null 2>&1; then
    return 1
  fi
  return 0
}

# An opencode worker prepares ONLY the opencode home at startup: it logs that
# engine's name, /healthz is available, the opencode config dir exists and the
# antigravity home is absent.
case_engine_home_opencode_startup() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  ensure_worker_agent "stress-eng-opencode" "opencode" || return $?
  require_agent_ready "stress-eng-opencode" || return $?
  cleanup_register "kubectl -n '$STRESS_NS' delete agents.kubeadp.io stress-eng-opencode --ignore-not-found >/dev/null 2>&1 || true"

  local pod
  pod="$(eh_pod stress-eng-opencode)"
  [[ -n "$pod" ]] || { fail_case "stress-eng-opencode pod" "empty" "get pod"; return 1; }
  EH_POD="$pod"

  # /healthz is available immediately once the worker is Ready (readiness means
  # the worker's HTTP server is bound, so the startup prep has completed).
  local code
  code="$(kctl -n "$STRESS_NS" exec "$pod" -- curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$(pod_port "$pod")/healthz" 2>/dev/null || echo "000")"
  assert_eq "200" "$code" "opencode worker /healthz returns 200" || return 1
  cover_surface worker_route "GET /healthz (opencode startup)"

  # The startup log names the engine that was prepared.
  eh_log_prepared opencode || { fail_case "log line 'prepared default engine home (opencode)'" "absent" "pod log"; return 1; }
  cover_surface worker_log "prepared default engine home (opencode)"

  # The opencode home exists; the antigravity home does not.
  eh_path_exists "$EH_HOME/.config/opencode" || { fail_case "$EH_HOME/.config/opencode" "absent" "opencode home prepared"; return 1; }
  eh_path_absent "$EH_HOME/.gemini" || { fail_case "$EH_HOME/.gemini" "present" "an opencode worker must not prepare the antigravity home"; return 1; }
}

# An antigravity worker prepares ONLY the antigravity home at startup: it logs
# that engine's name, /healthz is available, the antigravity home exists and the
# opencode home is absent.
case_engine_home_antigravity_startup() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  ensure_worker_agent "stress-eng-antigravity" "antigravity" || return $?
  require_agent_ready "stress-eng-antigravity" || return $?
  cleanup_register "kubectl -n '$STRESS_NS' delete agents.kubeadp.io stress-eng-antigravity --ignore-not-found >/dev/null 2>&1 || true"

  local pod
  pod="$(eh_pod stress-eng-antigravity)"
  [[ -n "$pod" ]] || { fail_case "stress-eng-antigravity pod" "empty" "get pod"; return 1; }
  EH_POD="$pod"

  local code
  code="$(kctl -n "$STRESS_NS" exec "$pod" -- curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$(pod_port "$pod")/healthz" 2>/dev/null || echo "000")"
  assert_eq "200" "$code" "antigravity worker /healthz returns 200" || return 1
  cover_surface worker_route "GET /healthz (antigravity startup)"

  eh_log_prepared antigravity || { fail_case "log line 'prepared default engine home (antigravity)'" "absent" "pod log"; return 1; }
  cover_surface worker_log "prepared default engine home (antigravity)"

  # The antigravity home directory exists; the opencode home does not.
  eh_path_exists "$EH_HOME/.gemini/config" || { fail_case "$EH_HOME/.gemini/config" "absent" "antigravity home prepared"; return 1; }
  eh_path_absent "$EH_HOME/.config/opencode" || { fail_case "$EH_HOME/.config/opencode" "present" "an antigravity worker must not prepare the opencode home"; return 1; }
}

# A claude-code worker prepares NO engine home at startup: it logs that
# engine's name, /healthz is available, and neither the antigravity nor the
# opencode home exists.
case_engine_home_claude_code_startup() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  ensure_worker_agent "stress-eng-claude" "claude-code" || return $?
  require_agent_ready "stress-eng-claude" || return $?
  cleanup_register "kubectl -n '$STRESS_NS' delete agents.kubeadp.io stress-eng-claude --ignore-not-found >/dev/null 2>&1 || true"

  local pod
  pod="$(eh_pod stress-eng-claude)"
  [[ -n "$pod" ]] || { fail_case "stress-eng-claude pod" "empty" "get pod"; return 1; }
  EH_POD="$pod"

  local code
  code="$(kctl -n "$STRESS_NS" exec "$pod" -- curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$(pod_port "$pod")/healthz" 2>/dev/null || echo "000")"
  assert_eq "200" "$code" "claude-code worker /healthz returns 200" || return 1
  cover_surface worker_route "GET /healthz (claude-code startup)"

  eh_log_prepared claude-code || { fail_case "log line 'prepared default engine home (claude-code)'" "absent" "pod log"; return 1; }
  cover_surface worker_log "prepared default engine home (claude-code)"

  eh_path_absent "$EH_HOME/.gemini" || { fail_case "$EH_HOME/.gemini" "present" "a claude-code worker must not prepare the antigravity home"; return 1; }
  eh_path_absent "$EH_HOME/.config/opencode" || { fail_case "$EH_HOME/.config/opencode" "present" "a claude-code worker must not prepare the opencode home"; return 1; }
}

# On-demand prep still runs before a job: deleting the opencode config of a
# running opencode worker and then running a job recreates it, because every
# opencode job re-runs prepare_opencode_home (idempotent, via
# materialize_instructions) before launching opencode.
case_engine_home_on_demand_before_job() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  ensure_worker_agent "stress-worker" "opencode" || return $?
  require_agent_ready "stress-worker" || return $?

  local pod
  pod="$(eh_pod stress-worker)"
  [[ -n "$pod" ]] || { fail_case "stress-worker pod" "empty" "get pod"; return 1; }
  EH_POD="$pod"

  # Precondition: the opencode home exists (the worker prepared it at startup).
  eh_path_exists "$EH_HOME/.config/opencode/opencode.json" || { fail_case "$EH_HOME/.config/opencode/opencode.json" "absent before delete" "startup prep"; return 1; }
  # Remove it, proving the job (not the startup) is what recreates it.
  kctl -n "$STRESS_NS" exec "$pod" -- rm -rf "$EH_HOME/.config/opencode" >/dev/null 2>&1 || true
  eh_path_absent "$EH_HOME/.config/opencode/opencode.json" || { fail_case "$EH_HOME/.config/opencode/opencode.json" "present after rm -rf" "delete opencode home"; return 1; }

  # Run a trivial job; the opencode job's on-demand prep must recreate the home.
  local job="stress-eng-home-ondemand-$$"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: 'RUN: echo "engine-home on-demand" > .eh-ondemand.txt'
EOF
  cleanup_register "kubectl -n '$STRESS_NS' delete jobs.kubeadp.io ${job} --ignore-not-found >/dev/null 2>&1 || true"
  wait_job_phase "$job" "Completed" 120 || return 1

  # The home was recreated by the job's on-demand prep.
  eh_path_exists "$EH_HOME/.config/opencode/opencode.json" || { fail_case "$EH_HOME/.config/opencode/opencode.json" "absent after job" "on-demand prep recreates the opencode home"; return 1; }
  cover_surface worker_home "opencode home re-prepared on-demand before a job"
}
