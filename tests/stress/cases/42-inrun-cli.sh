#!/usr/bin/env bash
# Area: in-run CLI (kubeadp-cli inside a run without options and without spec.access)

# A job without spec.access runs kubeadp-cli without any flag or token: the daemon
# exports KUBEADP_SERVER and KUBEADP_TOKEN_FILE (the token of the job's own
# ServiceAccount with the kubeadp-server audience) and the server accepts it. The
# whoami output must name the job's own ServiceAccount as the user.
case_inrun_01_cli_in_a_job() {
  local name="stress-inrun-job"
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
  model: mock/mock-model
  description: 'RUN: { kubeadp-cli auth whoami > whoami.out 2>&1; echo "rc=\$?" >> whoami.out; }'
EOF
  wait_job_phase "$name" "Completed" 240 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local pod wid out
    pod=$(kctl -n "$STRESS_NS" get pods -l kubeadp.io/agent=stress-worker -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)
    [[ -n "$pod" ]] || { fail_case "stress-worker pod" "empty" "get pod"; return 1; }
    wid=$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath='{.status.jobId}' 2>/dev/null || true)
    [[ -n "$wid" ]] || { fail_case "the job got a worker id" "empty" "get status.jobId"; return 1; }
    out=$(kctl -n "$STRESS_NS" exec "$pod" -c kubeadp-agent -- cat "/workspace/stress-worker/jobs/${wid}/whoami.out" 2>/dev/null || true)
    assert_contains "$out" "User: system:serviceaccount:${STRESS_NS}:kubeadp-job-${name}" "the in-run CLI is signed in as the job's own ServiceAccount" || return 1
    assert_contains "$out" "rc=0" "whoami exited 0" || return 1
  fi
  return 0
}

# The same on an Agent in gVisor: its sandbox clears the environment of its
# process before the run starts, the variables of the run must survive that.
case_inrun_03_cli_in_a_gvisor_job() {
  local name="stress-inrun-gvisor" agent="stress-gvisor"
  if [[ "$STRESS_DRY_RUN" != "1" ]] && ! kctl get runtimeclass gvisor >/dev/null 2>&1; then
    fail_case "RuntimeClass gvisor" "missing" "get runtimeclass gvisor"; return 1
  fi
  cleanup_k8s jobs.kubeadp.io "$name" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$agent" "$STRESS_NS"
  ensure_worker_agent "stress-worker" || return $?
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    kctl -n "$STRESS_NS" get agents.kubeadp.io stress-worker -o json |
      jq --arg n "$agent" '{apiVersion, kind, metadata: {name: $n, namespace: .metadata.namespace}, spec: (.spec | .podSpec.runtimeClassName = "gvisor")}' |
      kctl apply -f - >/dev/null || { fail_case "gVisor agent" "refused" "apply agent"; return 1; }
  fi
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
  description: 'RUN: { kubeadp-cli auth whoami > whoami.out 2>&1; echo "rc=\$?" >> whoami.out; }'
EOF
  wait_job_phase "$name" "Completed" 300 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local wid out
    wid=$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath='{.status.jobId}' 2>/dev/null || true)
    out=$(kctl -n "$STRESS_NS" exec "deploy/${agent}-server" -c kubeadp-agent -- cat "/workspace/stress-worker/jobs/${wid}/whoami.out" 2>/dev/null || true)
    assert_contains "$out" "User: system:serviceaccount:${STRESS_NS}:kubeadp-job-${name}" "the in-run CLI is signed in as the job's own ServiceAccount" || return 1
    assert_contains "$out" "rc=0" "whoami exited 0" || return 1
  fi
  cleanup_k8s jobs.kubeadp.io "$name" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$agent" "$STRESS_NS"
  return 0
}

# A session without spec.access gets the same: the daemon exports the variables
# into the session environment and the whoami output names the session's own
# ServiceAccount.
case_inrun_02_cli_in_a_session() {
  local sess="stress-inrun-sess"
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"
  ensure_orchestrator "stress-orch" "stress-team" || return $?
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  project: stress-orch
  model: mock/mock-model
EOF
  _inrun_sess_running() {
    [[ "$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" -o jsonpath='{.status.phase}' 2>/dev/null || true)" == "Running" ]]
  }
  poll_until 120 2 "session ${sess} phase Running" _inrun_sess_running || return 1
  local body
  body=$(jq -cn --arg t 'RUN: { kubeadp-cli auth whoami > whoami.out 2>&1; echo "rc=$?" >> whoami.out; }' '{text: $t}')
  _inrun_msg_ok() {
    rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions/${sess}/message" "$body"
    [[ "$REST_STATUS" == "200" || "$REST_STATUS" == "202" ]]
  }
  poll_until 90 3 "session ${sess} accepts the message" _inrun_msg_ok || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local pod out
    pod=$(kctl -n "$STRESS_NS" get pods -l kubeadp.io/agent=stress-orch -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)
    [[ -n "$pod" ]] || { fail_case "stress-orch pod" "empty" "get pod"; return 1; }
    _inrun_out_done() {
      kctl -n "$STRESS_NS" exec "$pod" -c kubeadp-agent -- grep -rq "rc=" /workspace/stress-orch/sessions 2>/dev/null
    }
    poll_until 180 3 "the session wrote whoami.out" _inrun_out_done || {
      fail_case "whoami.out written by the session" "missing or incomplete" "find /workspace/stress-orch/sessions"
      return 1
    }
    out=$(kctl -n "$STRESS_NS" exec "$pod" -c kubeadp-agent -- sh -c 'cat $(find /workspace/stress-orch/sessions -name whoami.out | head -1)' 2>/dev/null || true)
    assert_contains "$out" "User: system:serviceaccount:${STRESS_NS}:kubeadp-session-${sess}" "the in-run CLI is signed in as the session's own ServiceAccount" || return 1
    assert_contains "$out" "rc=0" "whoami exited 0" || return 1
  fi
  return 0
}
