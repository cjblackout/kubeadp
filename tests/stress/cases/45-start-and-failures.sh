#!/usr/bin/env bash
# Area: start and failures (2027.1.1) -- a job that did not complete carries
# its cause: on the Job condition, in 'job get'/'job result' (exit 1), and in
# the 'get jobs'/'get agents' status cells.

# A job that fails at the engine (a model nobody can resolve) ends failed with
# the cause recorded: the Succeeded=False condition message says why (the
# recorded cause is appended to the generic line), the CLI reports the same
# cause and exits 1, and 'get jobs' shows Failed instead of a bare Completed.
case_startfail_01_failed_job_carries_its_cause() {
  local name="stress-fail-cause"
  cleanup_k8s jobs.kubeadp.io "$name" "$STRESS_NS"
  ensure_worker_agent "stress-worker" || return $?
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${name}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: nope/no-such-model
  description: 'fails at the engine: the model does not resolve'
EOF
  wait_job_phase "$name" "Completed" 240 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local wstatus base msg
    wstatus=$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath='{.status.worker.status}' 2>/dev/null || true)
    assert_eq "failed" "$wstatus" "worker status of the unresolvable-model job" || return 1
    msg="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o 'jsonpath={.status.conditions[?(@.type=="Succeeded")].message}' 2>/dev/null || true)"
    assert_eq "False" "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o 'jsonpath={.status.conditions[?(@.type=="Succeeded")].status}' 2>/dev/null || true)" "Succeeded condition of the failed job" || return 1
    base="Job finished with status failed"
    assert_contains "$msg" "$base" "Succeeded condition message of the failed job" || return 1
    if [[ -z "$msg" || "${#msg}" -le "${#base}" ]]; then
      fail_case "Succeeded message carries the recorded cause (longer than '$base')" "${msg:0:200}" "get job $name condition Succeeded"
      return 1
    fi

    local cli="${KUBEADP_CLI_BIN:-kubeadp-cli}" out rc
    rc=0
    out=$("$cli" job get "$name" -n "$STRESS_NS" 2>&1) || rc=$?
    assert_eq 1 "$rc" "'job get' exits 1 for a failed job" || return 1
    assert_contains "$out" "Reason:" "'job get' prints the terminal condition message" || return 1
    assert_contains "$out" "$base" "'job get' output carries the cause" || return 1

    rc=0
    out=$("$cli" job result "$name" -n "$STRESS_NS" 2>&1) || rc=$?
    assert_eq 1 "$rc" "'job result' exits 1 for a failed job" || return 1
    assert_contains "$out" "Error reported by agent:" "'job result' says why the job failed" || return 1

    rc=0
    out=$("$cli" get jobs -n "$STRESS_NS" 2>&1) || rc=$?
    assert_eq 0 "$rc" "'get jobs' succeeds" || return 1
    local row
    row=$(echo "$out" | grep -F "$name" | head -1)
    [[ -n "$row" ]] || { fail_case "'get jobs' lists ${name}" "no row" "kubeadp-cli get jobs -n $STRESS_NS"; return 1; }
    assert_contains "$row" "Failed" "'get jobs' shows Failed for the failed job, not a bare Completed" || return 1

    rc=0
    out=$("$cli" get agents -n "$STRESS_NS" 2>&1) || rc=$?
    assert_eq 0 "$rc" "'get agents' succeeds" || return 1
    row=$(echo "$out" | grep -F "stress-worker" | head -1)
    [[ -n "$row" ]] || { fail_case "'get agents' lists stress-worker" "no row" "kubeadp-cli get agents -n $STRESS_NS"; return 1; }
    if ! [[ "$row" =~ (Ready|Not\ ready|Suspended|Deleting) ]]; then
      fail_case "'get agents' shows a readiness state (Ready/Not ready/Suspended/Deleting)" "$row" "kubeadp-cli get agents -n $STRESS_NS"
      return 1
    fi
  fi
  return 0
}

# A job stopped with kubeadp.io/stop says so: the worker records the kill
# reason, the Stopped condition carries it, the CLI prints 'Job ended:
# stopped by user' and exits 1, and 'get jobs' shows Killed. Runs on a gVisor
# agent so the stop path is exercised in a sandboxed run.
case_startfail_02_stopped_job_says_so() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local name="stress-stop-job" agent="stress-stop-gvisor"
  if ! kctl get runtimeclass gvisor >/dev/null 2>&1; then
    fail_case "RuntimeClass gvisor" "missing" "get runtimeclass gvisor"; return 1
  fi
  cleanup_k8s jobs.kubeadp.io "$name" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$agent" "$STRESS_NS"
  ensure_worker_agent "stress-worker" || return $?
  kctl -n "$STRESS_NS" get agents.kubeadp.io stress-worker -o json |
    jq --arg n "$agent" '{apiVersion, kind, metadata: {name: $n, namespace: .metadata.namespace}, spec: (.spec | .podSpec.runtimeClassName = "gvisor")}' |
    kctl apply -f - >/dev/null || { fail_case "gVisor agent" "refused" "apply agent"; return 1; }
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${name}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${agent}
  project: stress-worker
  model: mock/mock-model
  description: 'RUN: { sleep 600; }'
EOF
  _job_running() {
    [[ "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath='{.status.phase}' 2>/dev/null || true)" == "Running" ]]
  }
  poll_until 300 5 "job ${name} phase Running" _job_running || return 1
  kctl -n "$STRESS_NS" annotate jobs.kubeadp.io "$name" kubeadp.io/stop=true --overwrite >/dev/null
  wait_job_phase "$name" "Completed" 240 || return 1

  local wstatus msg
  wstatus=$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath='{.status.worker.status}' 2>/dev/null || true)
  assert_eq "killed" "$wstatus" "worker status of the stopped job" || return 1
  msg="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o 'jsonpath={.status.conditions[?(@.type=="Stopped")].message}' 2>/dev/null || true)"
  assert_eq "True" "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o 'jsonpath={.status.conditions[?(@.type=="Stopped")].status}' 2>/dev/null || true)" "Stopped condition of the stopped job" || return 1
  assert_contains "$msg" "Job stopped with status killed" "Stopped condition message of the stopped job" || return 1
  assert_contains "$msg" "stopped by user" "the Stopped condition carries the kill reason" || return 1

  local cli="${KUBEADP_CLI_BIN:-kubeadp-cli}" out rc
  rc=0
  out=$("$cli" job get "$name" -n "$STRESS_NS" 2>&1) || rc=$?
  assert_eq 1 "$rc" "'job get' exits 1 for a stopped job" || return 1
  assert_contains "$out" "stopped by user" "'job get' prints the kill reason" || return 1

  rc=0
  out=$("$cli" job result "$name" -n "$STRESS_NS" 2>&1) || rc=$?
  assert_eq 1 "$rc" "'job result' exits 1 for a stopped job" || return 1
  assert_contains "$out" "Job ended: stopped by user" "'job result' says the job was stopped, not that the agent errored" || return 1

  rc=0
  out=$("$cli" get jobs -n "$STRESS_NS" 2>&1) || rc=$?
  assert_eq 0 "$rc" "'get jobs' succeeds" || return 1
  local row
  row=$(echo "$out" | grep -F "$name" | head -1)
  [[ -n "$row" ]] || { fail_case "'get jobs' lists ${name}" "no row" "kubeadp-cli get jobs -n $STRESS_NS"; return 1; }
  assert_contains "$row" "Killed" "'get jobs' shows Killed for the stopped job, not a bare Completed" || return 1

  cleanup_k8s jobs.kubeadp.io "$name" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$agent" "$STRESS_NS"
  return 0
}
