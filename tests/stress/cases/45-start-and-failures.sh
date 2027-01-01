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


# The Ready reason (and message) of a job, read into _JOBS52_REASON and
# _JOBS52_MSG; succeeds while the reason is AgentPreparing.
_jobs52_read_ready_condition() {
  local name="$1"
  local rp='{.status.conditions[?(@.type=="Ready")].reason}'
  local mp='{.status.conditions[?(@.type=="Ready")].message}'
  _JOBS52_REASON=`kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath="$rp" 2>/dev/null`
  _JOBS52_MSG=`kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath="$mp" 2>/dev/null`
  [[ "$_JOBS52_REASON" == "AgentPreparing" ]]
}

# The agent's memory recall of a job takes 20 s (the mock sleeps on the
# __SLOW20__ marker in the recall query), longer than the operator's 15 s
# submit timeout: the first answer is always lost, the repeated requests with
# the same idempotency key must be answered at once (409, then idempotent)
# instead of each paying for a second full preparation, and the job must
# still bind exactly once.
case_jobs_52_agent_preparing_binds_once() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local job="stress-slow-recall"
  local bank="start-slow-bank"
  local jobid reqs

  ensure_memory_mock || return 1
  ensure_hindsight_agent || return 1
  memory_mock_reset || return 1

  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  cleanup_register "kctl -n '${STRESS_NS}' patch projects.kubeadp.io '${HINDSIGHT_PROJECT_A}' --type=merge -p '{\"spec\":{\"hindsight\":{\"bank\":null}}}' >/dev/null 2>&1 || true"

  # The job's bank: the project's hindsight bank (the agent has none).
  if ! kctl -n "$STRESS_NS" patch projects.kubeadp.io "$HINDSIGHT_PROJECT_A" --type=merge \
    -p "{\"spec\":{\"hindsight\":{\"bank\":\"${bank}\"}}}" >/dev/null; then
    return 1
  fi

  local j
  j="apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${HINDSIGHT_AGENT}
  project: ${HINDSIGHT_PROJECT_A}
  model: mock/mock-model
  description: 'RUN: echo slow-recall-probe __SLOW20__'
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$j" >/dev/null; then
    return 1
  fi

  # The first submit times out before the recall answers: the Job is Pending
  # and reports AgentPreparing (the agent prepares the job), not a raw error.
  if ! poll_until 60 2 "job ${job} reports AgentPreparing while Pending" \
    _jobs52_read_ready_condition "$job"; then
    fail_case "Ready condition reason AgentPreparing" "${_JOBS52_REASON:-<none>}" "job ${job} did not report AgentPreparing within 60 s"
    return 1
  fi
  assert_not_contains "$_JOBS52_MSG" "kubeadp api error" "the AgentPreparing message must not carry the raw error text" || return 1
  assert_not_contains "$_JOBS52_MSG" "context deadline" "the AgentPreparing message must not carry the raw error text" || return 1

  # The job binds (an idempotent or late-conflict answer lands) and completes.
  wait_job_phase "$job" "Completed" 150 || return 1
  jobid=`kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.jobId}' 2>/dev/null`
  assert_ne "" "$jobid" "the job must be bound to an agent job" || return 1

  # The agent prepared the job once: one recall for the first start, and the
  # repeated request may have started (and recalled) at most once before the
  # first claim landed. With the old behaviour every repeated request paid
  # for a full re-preparation (and the job never bound).
  reqs=`memory_mock_requests "$bank"`
  assert_jq "$reqs" \
    '([.[] | select(.path | endswith("/memories/recall"))] | length) as $n | $n >= 1 and $n <= 2' \
    "the agent recalls at most once per start attempt, not once per repeated request" || return 1
  return 0
}

# A fork (and every start with fromWorktree) on a gVisor agent: the proxy of the
# sandbox has to start in a launcher that has unshared its process namespace.
# The child fork job of `src` exists (we do not predict its generated name; it
# is found by the kubeadp.io/forked-from label).
stress_gfork_child_exists() {
  local src="$1"
  kctl -n "$STRESS_NS" get jobs.kubeadp.io -l "kubeadp.io/forked-from=${src}" -o name 2>/dev/null | grep -q .
}

case_startfail_03_gvisor_fork_has_the_files() {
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
  [[ "$REST_STATUS" == 2* ]] || { fail_case "fork" "http $REST_STATUS" "the fork is accepted"; return 1; }

  poll_until 90 2 "fork child of ${src}" stress_gfork_child_exists "$src" || return 1
  local child
  child="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io -l "kubeadp.io/forked-from=${src}" -o jsonpath='{.items[0].metadata.name}')"
  [[ -n "$child" ]] || { fail_case "fork child" "absent" "a fork child job exists"; return 1; }
  wait_job_phase "$child" "Completed" 300 || return 1
  # Completed is also the phase of a failed job: the worker status says done,
  # and the fork holds the file of its source.
  assert_eq "done" "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$child" -o jsonpath='{.status.worker.status}')" \
    "worker status of the fork ${child}" || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/${child}/cat?path=src.txt" || return 1
  assert_contains "$REST_BODY" "source" "file of the source job in the fork" || return 1

  cleanup_k8s jobs.kubeadp.io "$child" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "$src" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$agent" "$STRESS_NS"
  return 0
}

# A retry reads spec.compaction.beforeRetry of the Job when it is asked for,
# also when it was changed after the Job finished, and continues the work in the
# same worktree: the file of the second attempt lies next to the first one.
case_startfail_04_retry_reads_the_current_compaction() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local job="stress-startfail-04" before value path
  cleanup_init
  trap cleanup_run RETURN
  ensure_worker_agent "stress-worker" || return $?

  for before in false true; do
    cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
    kctl -n "$STRESS_NS" apply -f - >/dev/null <<YAML || return 1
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
  description: 'RUN: echo one > first.txt'
YAML
    wait_job_phase "$job" "Completed" 120 || return 1
    kctl -n "$STRESS_NS" patch jobs.kubeadp.io "$job" --type=merge \
      -p "{\"spec\":{\"compaction\":{\"beforeRetry\":${before}}}}" >/dev/null || return 1
    kctl -n "$STRESS_NS" annotate jobs.kubeadp.io "$job" --overwrite \
      "kubeadp.io/retry=${before}" "kubeadp.io/retry-prompt=RUN: echo two > second.txt" >/dev/null || return 1

    value=""
    for _ in $(seq 1 60); do
      if rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/${job}/cat?path=second.txt" >/dev/null 2>&1 \
        && [[ "$REST_BODY" == *two* ]]; then
        value="two"
        break
      fi
      sleep 3
    done
    assert_eq "two" "$value" "file of the retry with beforeRetry=${before}" || return 1
    path="/api/v1/namespaces/${STRESS_NS}/jobs/${job}/cat?path=first.txt"
    rest_call admin GET "$path" || return 1
    assert_contains "$REST_BODY" "one" "file of the first attempt" || return 1
  done

  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  return 0
}
