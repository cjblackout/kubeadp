# Start-and-failure suite (release note: 2027.1.1).
#
# Regression for the sandbox fixes shipped in 2027.1.1:
#   - A fork of a job (and every start with `fromWorktree`) failed on gVisor
#     nodes with "Not a git checkout ... failed to spawn thread: Os { code: 22 }"
#     (EINVAL): the relay egress proxy used to be started as threads in the
#     launcher, which a process that has unshared CLONE_NEWPID cannot do. The
#     proxy is now a forked child process, so forking a job on a gVisor agent
#     must complete.
#
# case_45_01 forks a completed job on a gVisor agent (a from-worktree start in
# the worker) and waits for the fork to complete.

# The child fork job of `src` exists (we do not predict its generated name; it
# is found by the kubeadp.io/forked-from label).
stress_gfork_child_exists() {
  local src="$1"
  kctl -n "$STRESS_NS" get jobs.kubeadp.io -l "kubeadp.io/forked-from=${src}" -o name 2>/dev/null | grep -q .
}

case_45_01_gvisor_fork_completes() {
  local src="stress-gfork-src" agent="stress-gfork"
  if [[ "$STRESS_DRY_RUN" != "1" ]] && ! kctl get runtimeclass gvisor >/dev/null 2>&1; then
    fail_case "RuntimeClass gvisor" "missing" "get runtimeclass gvisor"; return 1
  fi
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io "$src" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$agent" "$STRESS_NS"
  ensure_worker_agent "stress-worker" || return $?
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    # A gVisor agent, cloned from the worker agent (cf. case_inrun_03).
    kctl -n "$STRESS_NS" get agents.kubeadp.io stress-worker -o json |
      jq --arg n "$agent" '{apiVersion, kind, metadata: {name: $n, namespace: .metadata.namespace}, spec: (.spec | .podSpec.runtimeClassName = "gvisor")}' |
      kctl apply -f - >/dev/null || { fail_case "gVisor agent" "refused" "apply agent"; return 1; }
    require_agent_ready "$agent" || return 1
  fi

  # A completed source job on the gVisor agent with a known worktree.
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${src}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${agent}
  project: stress-worker
  model: mock/mock-model
  description: 'RUN: { echo source > src.txt; }'
EOF
  wait_job_phase "$src" "Completed" 300 || return 1

  # Fork it: the worker branches the completed job's worktree, which on gVisor
  # runs the relay git helper that regressed with EINVAL before 2027.1.1.
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs/${src}/fork" \
    '{"prompt":"RUN: { echo forked; }"}' || return 1
  [[ "$REST_STATUS" != "000" ]] || { fail_case "fork" "http $REST_STATUS" "fork request reached server"; return 1; }

  poll_until 90 2 "fork child of ${src}" stress_gfork_child_exists "$src" || return 1
  local child
  child="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io -l "kubeadp.io/forked-from=${src}" -o jsonpath='{.items[0].metadata.name}')"
  [[ -n "$child" ]] || { fail_case "fork child" "absent" "a fork child job exists"; return 1; }
  wait_job_phase "$child" "Completed" 300 || return 1
  # The fork completed on the gVisor agent -- the relay proxy started.
  assert_eq "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$child" -o jsonpath='{.status.phase}')" \
    "Completed" "fork job ${child} completed" || return 1

  cleanup_k8s jobs.kubeadp.io "$child" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "$src" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$agent" "$STRESS_NS"
  return 0
}
