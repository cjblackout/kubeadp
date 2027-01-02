#!/usr/bin/env bash
# Area 27: A worker prepares ONLY the home of its configured default engine at
# startup (and prepares the other engines on-demand before a job/session that
# runs them). The worker's HOME is /data/sessions/home, so the engine homes live
# at /data/sessions/home/<engine-subpath>:
#   opencode    -> .config/opencode   (opencode.json + the A2A plugin)
#   antigravity -> .gemini/config     (the antigravity home directory)
#   claude-code -> (none eagerly; its config is written per session)

# The worker's persistent HOME (ServerSessionHomePath), where engine homes live.
EH_HOME="/data/sessions/home"

# The name of the pod running the named agent.
eh_pod() {
  kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=$1" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true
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

# An opencode worker prepares ONLY the opencode home at startup:
# /healthz is available, the opencode config dir exists and the antigravity home
# is absent.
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

  # The opencode home exists; the antigravity home does not.
  eh_path_exists "$EH_HOME/.config/opencode" || { fail_case "$EH_HOME/.config/opencode" "absent" "opencode home prepared"; return 1; }
  eh_path_absent "$EH_HOME/.gemini" || { fail_case "$EH_HOME/.gemini" "present" "an opencode worker must not prepare the antigravity home"; return 1; }
}

# The first start of an opencode agent answers its first job in under 25 s
# after the agent is Ready: the prebaked dependency tree is LINKED into the
# opencode config dir (not copied), so the first job does not wait on a
# whole-tree copy (~60 s on gVisor) or an npm install. The check after the job
# also proves the engine did not reinstall: the tree keeps its linked shape.
case_engine_home_opencode_first_job_is_fast() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  # The bound only measures the gVisor path (the whole-tree copy took about
  # 60 s there). Without a gvisor RuntimeClass the case is not run.
  if ! kctl get runtimeclass gvisor >/dev/null 2>&1; then
    CASE_FAIL_REASON="SKIPPED-BECAUSE(cluster has no gvisor RuntimeClass)"
    return 42
  fi
  ensure_worker_agent "stress-eng-opencode" "opencode" || return $?
  require_agent_ready "stress-eng-opencode" || return $?
  cleanup_register "kubectl -n '$STRESS_NS' delete agents.kubeadp.io stress-eng-opencode --ignore-not-found >/dev/null 2>&1 || true"

  local pod
  pod="$(eh_pod stress-eng-opencode)"
  [[ -n "$pod" ]] || { fail_case "stress-eng-opencode pod" "empty" "get pod"; return 1; }
  EH_POD="$pod"

  # The case must measure gVisor: the agent pod runs with the gvisor
  # runtime, or the case is not run.
  if [[ "$(kctl -n "$STRESS_NS" get pod "$pod" -o jsonpath='{.spec.runtimeClassName}' 2>/dev/null || true)" != "gvisor" ]]; then
    CASE_FAIL_REASON="SKIPPED-BECAUSE(agent pod does not run with the gvisor runtime)"
    return 42
  fi

  # T0: the agent is Ready. Start the first job immediately after.
  local t0 job
  t0="$(date +%s)"
  job="stress-eng-home-first-$$"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-eng-opencode
  project: stress-eng-opencode
  model: mock/mock-model
  description: 'RUN: echo "first start" > .eh-first.txt'
EOF
  cleanup_register "kubectl -n '$STRESS_NS' delete jobs.kubeadp.io ${job} --ignore-not-found >/dev/null 2>&1 || true"
  wait_job_phase "$job" "Completed" 90 || return 1
  local t1 elapsed
  t1="$(date +%s)"
  # Completed is also the phase of a failed job: the worker must have
  # finished its work, and the file the job wrote must exist.
  local worker_status
  worker_status="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.worker.status}' 2>/dev/null || true)"
  assert_eq "done" "$worker_status" "the first job finished its work" || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/${job}/files"
  assert_http_status 200 "GET files of the first job" || return 1
  assert_contains "$REST_BODY" ".eh-first.txt" "the file the first job wrote exists" || return 1
  elapsed=$((t1 - t0))
  if (( elapsed >= 25 )); then
    fail_case "first job answered after ${elapsed}s" "<25s" "the first start must not wait on a dependency install"
    return 1
  fi
  cover_surface worker_home "opencode first start answers its first job fast"

  # The seeded tree is linked into the image, and the job did not reinstall:
  # node_modules and the scope dir are real directories, the plugin is a
  # symlink into /opt/opencode-deps.
  local nm
  nm="$EH_HOME/.config/opencode/node_modules"
  eh_real_dir "$nm" || { fail_case "$nm" "not a real dir" "the seeded node_modules must be a real directory"; return 1; }
  eh_real_dir "$nm/@opencode" || { fail_case "$nm/@opencode" "not a real dir" "the scope dir must be a real directory"; return 1; }
  local plugin_link
  plugin_link="$(kctl -n "$STRESS_NS" exec "$pod" -- readlink "$nm/@opencode/plugin" 2>/dev/null || true)"
  [[ "$plugin_link" == "/opt/opencode-deps/node_modules/@opencode/plugin" ]] \
    || { fail_case "$nm/@opencode/plugin" "link=${plugin_link:-none}" "a symlink into /opt/opencode-deps"; return 1; }
  cover_surface worker_home "opencode deps tree keeps its linked shape after the job"
}

# An antigravity worker prepares ONLY the antigravity home at startup:
# /healthz is available, the antigravity home exists and the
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

  # The antigravity home directory exists; the opencode home does not.
  eh_path_exists "$EH_HOME/.gemini/config" || { fail_case "$EH_HOME/.gemini/config" "absent" "antigravity home prepared"; return 1; }
  eh_path_absent "$EH_HOME/.config/opencode" || { fail_case "$EH_HOME/.config/opencode" "present" "an antigravity worker must not prepare the opencode home"; return 1; }
}

# A claude-code worker prepares NO engine home at startup: /healthz is available,
# and neither the antigravity nor the opencode home exists.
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

  eh_path_absent "$EH_HOME/.gemini" || { fail_case "$EH_HOME/.gemini" "present" "a claude-code worker must not prepare the antigravity home"; return 1; }
  eh_path_absent "$EH_HOME/.config/opencode" || { fail_case "$EH_HOME/.config/opencode" "present" "a claude-code worker must not prepare the opencode home"; return 1; }
}

# EH_POD must be set. Returns 0 when the path is a REAL directory (not a
# symlink) inside the worker pod.
eh_real_dir() {
  [[ -n "$EH_POD" ]] || return 1
  kctl -n "$STRESS_NS" exec "$EH_POD" -- test -d "$1" >/dev/null 2>&1 || return 1
  local target
  target="$(kctl -n "$STRESS_NS" exec "$EH_POD" -- readlink "$1" 2>/dev/null || true)"
  [[ -z "$target" ]]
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
