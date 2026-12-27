#!/usr/bin/env bash
# Stress suite: Agent spec.hosts (jobs, sessions, both, blocking removal,
# rejection messages, template default and override, concurrency across all
# engines, pod restart recovery, same-agent A2A deduplication, sandbox
# isolation, and legacy KUBEADP_ROLE upgrade migration).

case_hosts_01_both_blocks_and_refusals() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  cleanup_init
  trap cleanup_run RETURN
  local team="stress-host-team"
  ensure_project "stress-host-proj" || return 1
  cleanup_k8s "projects.kubeadp.io" "stress-host-proj"
  cleanup_k8s "teams.kubeadp.io" "stress-host-team"
  cleanup_k8s "agenttemplates.kubeadp.io" "stress-host-tpl"
  cleanup_k8s "agents.kubeadp.io" "stress-host-both"
  cleanup_k8s "agents.kubeadp.io" "stress-host-jobs-only"
  cleanup_k8s "agents.kubeadp.io" "stress-host-sessions-only"
  cleanup_k8s "agents.kubeadp.io" "stress-host-inherit"
  cleanup_k8s "agents.kubeadp.io" "stress-host-override"
  cleanup_k8s "agentsessions.kubeadp.io" "stress-host-refused-sess"
  cleanup_k8s "agentsessions.kubeadp.io" "stress-host-live-sess"
  cleanup_k8s "jobs.kubeadp.io" "stress-host-refused-job"
  cleanup_k8s "jobs.kubeadp.io" "stress-host-live-job"

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Team
metadata:
  name: ${team}
spec:
  displayName: Hosts Test Team
---
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata:
  name: stress-host-tpl
spec:
  engine: opencode
  hosts: [sessions]
  workspaceDir: /workspace
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-host-both
spec:
  teamRef: { name: ${team} }
  projects: [{ name: stress-host-proj }]
  hosts: [jobs, sessions]
  workspaceDir: /workspace
  config: $(mock_config)
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-host-jobs-only
spec:
  teamRef: { name: ${team} }
  projects: [{ name: stress-host-proj }]
  hosts: [jobs]
  workspaceDir: /workspace
  config: $(mock_config)
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-host-sessions-only
spec:
  teamRef: { name: ${team} }
  projects: [{ name: stress-host-proj }]
  hosts: [sessions]
  workspaceDir: /workspace
  config: $(mock_config)
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-host-inherit
spec:
  teamRef: { name: ${team} }
  templateRef: { name: stress-host-tpl }
  projects: [{ name: stress-host-proj }]
  suspend: true
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-host-override
spec:
  teamRef: { name: ${team} }
  templateRef: { name: stress-host-tpl }
  projects: [{ name: stress-host-proj }]
  hosts: [jobs]
  suspend: true
EOF

  # Template default and Agent override
  _hosts_check_1() { [[ "$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-host-inherit -o jsonpath='{.status.hosts[0]}')" == 'sessions' ]]; }
  poll_until 60 2 "hosts-inherit takes template hosts" _hosts_check_1 || return 1
  _hosts_check_2() { [[ "$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-host-override -o jsonpath='{.status.hosts[0]}')" == 'jobs' ]]; }
  poll_until 60 2 "hosts-override keeps own hosts" _hosts_check_2 || return 1

  # Jobs-only refuses a session; sessions-only refuses a job
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata: { name: stress-host-refused-sess }
spec:
  agentRef: { name: stress-host-jobs-only }
  project: stress-host-proj
  model: mock/mock-model
---
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata: { name: stress-host-refused-job }
spec:
  agentRef: { name: stress-host-sessions-only }
  project: stress-host-proj
  model: mock/mock-model
  description: should be refused
EOF
  _hosts_check_3() { kctl -n "$STRESS_NS" get agentsessions.kubeadp.io stress-host-refused-sess -o jsonpath='{.status.conditions[*].message}' | grep -q 'does not host sessions'; }
  poll_until 60 2 "jobs-only refuses session" _hosts_check_3 || return 1
  _hosts_check_4() { kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-host-refused-job -o jsonpath='{.status.conditions[*].message}' | grep -q 'does not host jobs'; }
  poll_until 60 2 "sessions-only refuses job" _hosts_check_4 || return 1

  # Both hosts a job and a session simultaneously; removal blocked by each
  wait_agent_ready "stress-host-both" 120 || return 1
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata: { name: stress-host-live-sess }
spec:
  agentRef: { name: stress-host-both }
  project: stress-host-proj
  model: mock/mock-model
---
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata: { name: stress-host-live-job }
spec:
  agentRef: { name: stress-host-both }
  project: stress-host-proj
  model: mock/mock-model
  description: 'RUN: sleep 60'
EOF

  # Attempt to remove sessions while session exists -> blocked
  kctl -n "$STRESS_NS" patch agents.kubeadp.io stress-host-both --type=merge -p '{"spec":{"hosts":["jobs"]}}' >/dev/null || return 1
  _hosts_check_5() { kctl -n "$STRESS_NS" get agents.kubeadp.io stress-host-both -o jsonpath='{.status.conditions[?(@.type=="HostsChangeBlocked")].message}' | grep -q 'stress-host-live-sess'; }
  poll_until 60 2 "HostsChangeBlocked names session" _hosts_check_5 || return 1

  # Delete session -> removal now succeeds
  kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io stress-host-live-sess --wait=false >/dev/null 2>&1 || true
  _hosts_check_6() { [[ "$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-host-both -o jsonpath='{.status.hosts[*]}')" == 'jobs' ]]; }
  poll_until 60 2 "hosts-both drops sessions after session removed" _hosts_check_6 || return 1

  return 0
}

# Helper: render podSpec snippet mounting stand-in binaries for claude-code and
# antigravity (matching tests/stress/cases/33-a2a-sessions.sh:156-185).
_hosts_engine_spec_extra() {
  local eng="$1"
  case "$eng" in
    opencode)
      printf '  config: %s\n' "$(mock_config)"
      ;;
    claude-code|antigravity)
      local mount_path
      if [[ "$eng" == "claude-code" ]]; then
        mount_path="/usr/local/bin/claude"
      else
        mount_path="/usr/local/libexec/agy"
      fi
      cat <<EOF
  podSpec:
    extraVolumes:
    - name: standins
      configMap:
        name: ${A2A_STANDINS_CM:-stress-a2a-sess-standins}
        defaultMode: 0755
    extraVolumeMounts:
    - name: standins
      mountPath: ${mount_path}
      subPath: ${eng}
      readOnly: true
EOF
      ;;
  esac
}

# Removes the agent with its jobs and sessions when the case ends: the test
# cluster has ten volumes, an agent takes two of them.
_hosts_cleanup() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  local ag="$1" run
  cleanup_k8s agents.kubeadp.io "$ag" "$STRESS_NS"
  for run in s1 s2 s-block; do cleanup_k8s agentsessions.kubeadp.io "${ag}-${run}" "$STRESS_NS"; done
  for run in j1 j2 j3 busy; do cleanup_k8s jobs.kubeadp.io "${ag}-${run}" "$STRESS_NS"; done
}

# Case (a): one agent without spec.hosts, for each of the three engines:
# three jobs and two sessions running at the same time (single read confirms
# all five are simultaneously running as CRs and in the daemon HTTP API).
case_hosts_02_three_jobs_two_sessions_all_engines() {
  ensure_team "hosts-team" || return 1
  ensure_project "hosts-proj" || return 1
  if declare -F _ensure_a2a_session_standins >/dev/null 2>&1; then
    _ensure_a2a_session_standins || return 1
  fi
  local team="hosts-team"
  local eng
  cleanup_init
  trap cleanup_run RETURN
  for eng in opencode claude-code antigravity; do
    local ag="hosts-all-${eng}"
    _hosts_cleanup "$ag"
    local extra
    extra="$(_hosts_engine_spec_extra "$eng")"
    kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata: { name: ${ag} }
spec:
  teamRef: { name: ${team} }
  projects: [{ name: hosts-proj }]
  engine: ${eng}
  workspaceDir: /workspace
${extra}
EOF
    if [[ "$STRESS_DRY_RUN" == "1" ]]; then
      continue
    fi
    wait_agent_ready "$ag" 120 || return 1

    # Verify daemon started via `kubeadp-agent run` with both hosts
    local hosts_env
    hosts_env="$(kctl -n "$STRESS_NS" get deployment "${ag}-server" -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="KUBEADP_HOSTS")].value}')"
    assert_eq "jobs,sessions" "$hosts_env" "${ag} KUBEADP_HOSTS env" || return 1

    local i
    for i in 1 2 3; do
      kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata: { name: ${ag}-j${i} }
spec:
  agentRef: { name: ${ag} }
  project: hosts-proj
  model: mock/mock-model
  description: 'RUN: sleep 60'
EOF
    done
    for i in 1 2; do
      kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata: { name: ${ag}-s${i} }
spec:
  agentRef: { name: ${ag} }
  project: hosts-proj
  model: mock/mock-model
EOF
    done

    # Single atomic snapshot showing all 3 jobs Running AND 2 sessions Running at once
    _hosts_check_21() {
      jr=$(kctl -n "$STRESS_NS" get jobs.kubeadp.io -o json | jq -r --arg ag "$ag" '[.items[] | select(.spec.agentRef.name==$ag and .status.worker.status=="running")] | length')
      sr=$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io -o json | jq -r --arg ag "$ag" '[.items[] | select(.spec.agentRef.name==$ag and .status.phase=="Running")] | length')
      [[ "$jr" -eq 3 && "$sr" -eq 2 ]]
    }
    poll_until 120 3 "${ag} has 3 running jobs and 2 running sessions simultaneously" _hosts_check_21 || return 1

    # Confirm the daemon API reports all 3 jobs and 2 sessions at the same time
    _hosts_check_22() {
      pod=$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${ag}" -o jsonpath='{.items[0].metadata.name}')
      tok=$(kctl -n "$STRESS_NS" get secret "${ag}-kubeadp" -o jsonpath='{.data.api-token}' | base64 -d)
      j=$(kctl -n "$STRESS_NS" exec "$pod" -- curl -sfS -H "Authorization: Bearer $tok" http://127.0.0.1:8002/api/v1/jobs | jq -r '(.jobs // .data.jobs // .items // .) | length')
      s=$(kctl -n "$STRESS_NS" exec "$pod" -- curl -sfS -H "Authorization: Bearer $tok" http://127.0.0.1:8002/api/v1/sessions | jq -r '(.sessions // .data.sessions // .items // .) | length')
      [[ "$j" -ge 3 && "$s" -ge 2 ]]
    }
    poll_until 60 3 "${ag} API lists all 3 jobs and 2 sessions" _hosts_check_22 || return 1
    cleanup_run
  done
  return 0
}

# Case (b): delete the pod of a both-agent while a long mock job is running;
# sessions come back Running, running job keeps the same jobId, new pod log
# reports "continued job after restart" for that jobId, and job finishes Completed.
case_hosts_03_pod_restart_continues_both() {
  ensure_team "hosts-team" || return 1
  ensure_project "hosts-proj" || return 1
  local ag="hosts-restart-both"
  cleanup_init
  trap cleanup_run RETURN
  _hosts_cleanup "$ag"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata: { name: ${ag} }
spec:
  teamRef: { name: hosts-team }
  projects: [{ name: hosts-proj }]
  workspaceDir: /workspace
  config: $(mock_config)
EOF
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  wait_agent_ready "$ag" 120 || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata: { name: ${ag}-s1 }
spec:
  agentRef: { name: ${ag} }
  project: hosts-proj
  model: mock/mock-model
---
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata: { name: ${ag}-j1 }
spec:
  agentRef: { name: ${ag} }
  project: hosts-proj
  model: mock/mock-model
  description: 'RUN: sleep 60'
EOF

  # Confirm the job is actively running (status.worker.status == running) right before deleting the pod
  _hosts_check_23() {
    jid=$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "${ag}-j1" -o jsonpath='{.status.jobId}')
    wst=$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "${ag}-j1" -o jsonpath='{.status.worker.status}')
    [[ -n "$jid" && "$wst" == 'running' ]]
  }
  poll_until 90 2 "${ag}-j1 running with jobId" _hosts_check_23 || return 1
  local job_id_before old_pod new_pod
  job_id_before="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "${ag}-j1" -o jsonpath='{.status.jobId}')"
  old_pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${ag}" -o jsonpath='{.items[0].metadata.name}')"

  # Verify status.worker.status is still running immediately before pod deletion
  local wst_now
  wst_now="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "${ag}-j1" -o jsonpath='{.status.worker.status}')"
  assert_eq "running" "$wst_now" "${ag}-j1 status.worker.status right before pod delete" || return 1

  kctl -n "$STRESS_NS" delete pod "$old_pod" --wait=false >/dev/null || return 1
  _hosts_check_24() {
    p=$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${ag}" -o jsonpath='{.items[0].metadata.name}')
    [[ -n "$p" && "$p" != "${old_pod}" ]] && kctl -n "$STRESS_NS" get pod "$p" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' | grep -q True
  }
  poll_until 120 3 "replacement pod ready for ${ag}" _hosts_check_24 || return 1
  new_pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${ag}" -o jsonpath='{.items[0].metadata.name}')"

  # Wait for session phase Running (not Pending)
  _hosts_check_7() { [[ "$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "${ag}-s1" -o jsonpath='{.status.phase}')" == 'Running' ]]; }
  poll_until 120 3 "session phase Running after restart" _hosts_check_7 || return 1

  local job_id_after
  job_id_after="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "${ag}-j1" -o jsonpath='{.status.jobId}')"
  assert_eq "$job_id_before" "$job_id_after" "jobId preserved across pod restart" || return 1

  # Exact recovery log line from src/kubeadp-agent/src/worker/recovery.rs:130
  _hosts_check_25() {
    kctl -n "$STRESS_NS" logs "${new_pod}" -c kubeadp-agent --tail=500 | grep 'continued job after restart' | grep -q "${job_id_before}"
  }
  poll_until 60 2 "new pod logs continued job after restart for ${job_id_before}" _hosts_check_25 || return 1

  _hosts_check_8() { [[ "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "${ag}-j1" -o jsonpath='{.status.phase}')" == 'Completed' ]]; }
  poll_until 150 3 "${ag}-j1 ends Completed" _hosts_check_8 || return 1
  return 0
}

# Case (c): A2A message POST through the kubeadp server (33-a2a-sessions.sh)
# from a job to a session on the same agent and from the session to the job.
# Verifies /tasks/<run_id> (NOT messageId), server audit count == 1 via
# GET /api/v1/a2a/v1/audit (internal/server/authz.go:209), and idempotent
# duplicate send still delivers exactly once on the receiver.
case_hosts_04_same_agent_a2a_roundtrip() {
  ensure_team "hosts-team" || return 1
  ensure_project "hosts-proj" || return 1
  local ag="hosts-a2a-both"
  cleanup_init
  trap cleanup_run RETURN
  _hosts_cleanup "$ag"
  [[ "$STRESS_DRY_RUN" == "1" ]] || cleanup_k8s a2apolicies.kubeadp.io hosts-same-agent-allow "$STRESS_NS"
  local msg_j2s="hosts-j2s-$(date +%s)"
  local msg_s2j="hosts-s2j-$(date +%s)"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: A2APolicy
metadata: { name: hosts-same-agent-allow }
spec:
  rules:
  - name: allow-same-agent-roundtrip
    effect: Allow
    from: { agent: ${ag} }
    to: { agent: ${ag} }
    actions: [send, reply, read-task]
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata: { name: ${ag} }
spec:
  teamRef: { name: hosts-team }
  projects: [{ name: hosts-proj }]
  workspaceDir: /workspace
  config: $(mock_config)
---
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata: { name: ${ag}-s1 }
spec:
  agentRef: { name: ${ag} }
  project: hosts-proj
  model: mock/mock-model
---
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata: { name: ${ag}-j1 }
spec:
  agentRef: { name: ${ag} }
  project: hosts-proj
  model: mock/mock-model
  description: 'RUN: sleep 60'
EOF
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  wait_agent_ready "$ag" 120 || return 1
  _hosts_check_9() { [[ -n "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "${ag}-j1" -o jsonpath='{.status.jobId}')" ]]; }
  poll_until 90 2 "${ag}-j1 has jobId" _hosts_check_9 || return 1

  local job_id pod token api_tok p1 p2 out1 out2 st1 st2
  job_id="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "${ag}-j1" -o jsonpath='{.status.jobId}')"
  pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${ag}" -o jsonpath='{.items[0].metadata.name}')"
  token="$(kctl -n "$STRESS_NS" exec "$pod" -- cat /var/run/secrets/kubeadp/mesh/token)"
  api_tok="$(kctl -n "$STRESS_NS" get secret "${ag}-kubeadp" -o jsonpath='{.data.api-token}' | base64 -d)"

  p1="$(jq -cn --arg id "$msg_j2s" --arg ns "$STRESS_NS" --arg ag "$ag" --arg jid "$job_id" \
    '{messageId:$id,from:{kind:"job",name:$jid},to:{namespace:$ns,agent:$ag,kind:"session",name:($ag+"-s1")},text:"hello-from-job-marker"}')"
  out1="$(curl -sS -w '\n%{http_code}' -X POST "${STRESS_BASE_URL}/api/v1/a2a/v1/messages" \
    -H "Authorization: Bearer ${token}" -H 'Content-Type: application/json' --data-binary "$p1")"
  st1="${out1##*$'\n'}"
  assert_eq "200" "$st1" "job->session POST accepted (${out1%$'\n'*})" || return 1

  p2="$(jq -cn --arg id "$msg_s2j" --arg ns "$STRESS_NS" --arg ag "$ag" --arg jid "$job_id" \
    '{messageId:$id,from:{kind:"session",name:($ag+"-s1")},to:{namespace:$ns,agent:$ag,kind:"job",name:$jid},text:"hello-from-session-marker"}')"
  out2="$(curl -sS -w '\n%{http_code}' -X POST "${STRESS_BASE_URL}/api/v1/a2a/v1/messages" \
    -H "Authorization: Bearer ${token}" -H 'Content-Type: application/json' --data-binary "$p2")"
  st2="${out2##*$'\n'}"
  assert_eq "200" "$st2" "session->job POST accepted (${out2%$'\n'*})" || return 1

  # Task lookup uses the run id (session name or jobId), NOT messageId
  local t_sess t_job
  t_sess="$(kctl -n "$STRESS_NS" exec "$pod" -- curl -sfS -H "Authorization: Bearer ${api_tok}" "http://127.0.0.1:8002/tasks/${ag}-s1" | jq -r '.id // .task.id // empty')"
  t_job="$(kctl -n "$STRESS_NS" exec "$pod" -- curl -sfS -H "Authorization: Bearer ${api_tok}" "http://127.0.0.1:8002/tasks/${job_id}" | jq -r '.id // .task.id // empty')"
  assert_eq "${ag}-s1" "$t_sess" "GET /tasks/<session-name> resolves session" || return 1
  assert_eq "$job_id" "$t_job" "GET /tasks/<job-id> resolves job" || return 1

  # The same messageIds again: nothing is delivered twice.
  curl -sS -o /dev/null -X POST "${STRESS_BASE_URL}/api/v1/a2a/v1/messages" \
    -H "Authorization: Bearer ${token}" -H 'Content-Type: application/json' --data-binary "$p1" || true
  curl -sS -o /dev/null -X POST "${STRESS_BASE_URL}/api/v1/a2a/v1/messages" \
    -H "Authorization: Bearer ${token}" -H 'Content-Type: application/json' --data-binary "$p2" || true

  # The audit has a row for each step of a message: relayed by the server,
  # queued by the agent, injected into the run. The agent reports every 30 s.
  local audit
  _hosts_audit_count() { # messageId outcome -> rows of the agent
    jq -r --arg id "$1" --arg o "$2" '[.rows[]? | select(.messageId==$id and .outcome==$o and .channel!="server")] | length' <<<"$audit"
  }
  _hosts_both_injected() {
    audit="$(curl -sfS -H "Authorization: Bearer ${token}" "${STRESS_BASE_URL}/api/v1/a2a/v1/audit?namespace=${STRESS_NS}&limit=200")" || return 1
    [[ "$(_hosts_audit_count "$msg_j2s" injected)" -ge 1 && "$(_hosts_audit_count "$msg_s2j" injected)" -ge 1 ]]
  }
  poll_until 150 5 "both messages are injected into their runs" _hosts_both_injected || return 1
  local id
  for id in "$msg_j2s" "$msg_s2j"; do
    assert_eq "1" "$(_hosts_audit_count "$id" queued)" "${id} is queued once although it was sent twice" || return 1
    assert_eq "1" "$(_hosts_audit_count "$id" injected)" "${id} is injected once although it was sent twice" || return 1
    assert_jq "$audit" ".rows | any(.messageId == \"${id}\" and .channel == \"server\" and .fromRun.agent == \"${ag}\" and .toRun.agent == \"${ag}\")" \
      "the server records the relay of ${id} with both runs" || return 1
  done
  return 0
}

# Case (d): real sandbox isolation on one agent using kubeadp-agent sandbox-exec
# with the job's own policy (<state_root>/logs/<job_id>.policy.json, runner.rs:479)
# and the session's own policy (/tmp/session-policy-<session_id>.json, session.rs:1791).
# Confirms forbidden files exist first, checks every forbidden read is denied, and
# counter-checks that each run can read a file in its own worktree/workdir.
case_hosts_05_isolation_job_vs_session() {
  ensure_team "hosts-team" || return 1
  ensure_project "hosts-proj" || return 1
  local ag="hosts-iso-both"
  cleanup_init
  trap cleanup_run RETURN
  _hosts_cleanup "$ag"
  cleanup_k8s role "$ag" "$STRESS_NS"
  cleanup_k8s role "kubeadp-grant-${ag}" "$STRESS_NS"
  cleanup_k8s rolebinding "kubeadp-grant-bind-${ag}" "$STRESS_NS"
  # Only a run with rights has an access token.
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: { name: ${ag} }
rules: [{ apiGroups: [""], resources: [configmaps], verbs: [get] }]
EOF
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    _roles_admin || return 1
    rest_call roles-admin POST "/api/v1/namespaces/${STRESS_NS}/roles/${ag}/available" '{"available":true}'
    assert_http_status "200" "release ${ag}" || return 1
  fi
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata: { name: ${ag} }
spec:
  teamRef: { name: hosts-team }
  projects: [{ name: hosts-proj }]
  workspaceDir: /workspace
  config: $(mock_config)
---
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata: { name: ${ag}-s1 }
spec:
  agentRef: { name: ${ag} }
  project: hosts-proj
  model: mock/mock-model
  access: { roles: [{ kind: Role, name: "${ag}", namespace: "${STRESS_NS}" }] }
---
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata: { name: ${ag}-j1 }
spec:
  agentRef: { name: ${ag} }
  project: hosts-proj
  model: mock/mock-model
  description: 'RUN: sleep 120'
  access: { roles: [{ kind: Role, name: "${ag}", namespace: "${STRESS_NS}" }] }
EOF
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  wait_agent_ready "$ag" 120 || return 1
  _hosts_check_26() {
    jid=$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "${ag}-j1" -o jsonpath='{.status.jobId}')
    wst=$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "${ag}-j1" -o jsonpath='{.status.worker.status}')
    [[ -n "$jid" && "$wst" == 'running' ]]
  }
  poll_until 90 2 "${ag}-j1 running with jobId" _hosts_check_26 || return 1

  local job_id sess_id sess_dir pod
  job_id="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "${ag}-j1" -o jsonpath='{.status.jobId}')"
  sess_id="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "${ag}-s1" -o jsonpath='{.status.sessionId}')"
  sess_dir="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "${ag}-s1" -o jsonpath='{.status.workDir}')"
  pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${ag}" -o jsonpath='{.items[0].metadata.name}')"

  _hosts_tokens_written() {
    kctl -n "$STRESS_NS" exec "$pod" -c kubeadp-agent -- \
      test -s "/run/kubeadp-agent/jobs/${job_id}/token" -a -s "/run/kubeadp-agent/sessions/${ag}-s1/token"
  }
  poll_until 60 2 "both runs have an access token" _hosts_tokens_written || return 1

  local answer
  answer="$(kctl -n "$STRESS_NS" exec "$pod" -c kubeadp-agent -- sh -c '
    JID="$1"; SID="$2"; SNAME="$3"
    SR="${AGENT_RUN_STATE_ROOT:-/data/sessions}"; AR="${KUBEADP_ACCESS_ROOT:-/run/kubeadp-agent}"
    JPOL="$SR/logs/${JID}.policy.json"; SPOL="/tmp/session-policy-${SID}.json"
    JLOG="$SR/logs/${JID}.log"; JDATA="$SR/job-data/${JID}"; SDATA="$SR/session-data/${SNAME}"
    JTOK="$AR/jobs/${JID}/token"; STOK="$AR/sessions/${SNAME}/token"
    JWORK="$(ls -d /workspace/*/jobs/"${JID}" | head -n1)"; SWORK="$4"
    for d in "$JDATA" "$SDATA" "$JWORK" "$SWORK"; do
      [ -d "$d" ] && echo iso-probe > "$d/.iso-probe" || echo "MISSING:$d"
    done

    # as <policy> <file>: reads the file inside the sandbox of the run.
    as() { /usr/local/bin/kubeadp-agent sandbox-exec --policy "$1" -- cat "$2" 2>/dev/null; }
    refused() {
      [ -s "$3" ] || { echo "MISSING:$3"; return; }
      [ -z "$(as "$2" "$3")" ] || echo "LEAK:$1 reads $3"
    }
    allowed() { [ "$(as "$2" "$3")" = iso-probe ] || echo "BLOCKED:$1 reads $3"; }

    allowed job "$JPOL" "$JWORK/.iso-probe"
    allowed session "$SPOL" "$SWORK/.iso-probe"
    for f in "$STOK" "$SPOL" "$SDATA/.iso-probe"; do refused job "$JPOL" "$f"; done
    for f in "$JTOK" "$JPOL" "$JLOG" "$JDATA/.iso-probe" "$JWORK/.iso-probe"; do refused session "$SPOL" "$f"; done
    echo CHECKED
  ' -- "$job_id" "$sess_id" "${ag}-s1" "$sess_dir" 2>&1 || true)"
  assert_eq "CHECKED" "$answer" "a job and a session of one agent cannot read the data of each other" || return 1
  return 0
}

# Case (e): adding sessions to a jobs-only agent, blocking removal of jobs
# while a job runs, AND blocking removal of sessions while a session exists.
case_hosts_06_add_remove_hosts_with_running_job() {
  ensure_team "hosts-team" || return 1
  ensure_project "hosts-proj" || return 1
  local ag="hosts-mutate-job"
  cleanup_init
  trap cleanup_run RETURN
  _hosts_cleanup "$ag"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata: { name: ${ag} }
spec:
  teamRef: { name: hosts-team }
  projects: [{ name: hosts-proj }]
  hosts: [jobs]
  workspaceDir: /workspace
  config: $(mock_config)
EOF
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  wait_agent_ready "$ag" 120 || return 1

  # Add sessions -> both active
  kctl -n "$STRESS_NS" patch agents.kubeadp.io "$ag" --type=merge -p '{"spec":{"hosts":["jobs","sessions"]}}' >/dev/null || return 1
  _hosts_check_10() { [[ "$(kctl -n "$STRESS_NS" get agents.kubeadp.io "${ag}" -o jsonpath='{.status.hosts[*]}')" == 'jobs sessions' ]]; }
  poll_until 90 2 "${ag} adds sessions" _hosts_check_10 || return 1

  # Start a long job and attempt to remove jobs -> blocked naming the job
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata: { name: ${ag}-busy }
spec:
  agentRef: { name: ${ag} }
  project: hosts-proj
  model: mock/mock-model
  description: 'RUN: sleep 60'
EOF
  kctl -n "$STRESS_NS" patch agents.kubeadp.io "$ag" --type=merge -p '{"spec":{"hosts":["sessions"]}}' >/dev/null || return 1
  _hosts_check_11() { kctl -n "$STRESS_NS" get agents.kubeadp.io "${ag}" -o jsonpath='{.status.conditions[?(@.type=="HostsChangeBlocked")].message}' | grep -q "${ag}-busy"; }
  poll_until 60 2 "HostsChangeBlocked names busy job" _hosts_check_11 || return 1

  # Delete busy job -> removal succeeds
  kctl -n "$STRESS_NS" delete jobs.kubeadp.io "${ag}-busy" --wait=false >/dev/null 2>&1 || true
  _hosts_check_12() { [[ "$(kctl -n "$STRESS_NS" get agents.kubeadp.io "${ag}" -o jsonpath='{.status.hosts[*]}')" == 'sessions' ]]; }
  poll_until 60 2 "${ag} drops jobs after job removed" _hosts_check_12 || return 1

  # Create a session and attempt to remove sessions -> blocked naming the session
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata: { name: ${ag}-s-block }
spec:
  agentRef: { name: ${ag} }
  project: hosts-proj
  model: mock/mock-model
EOF
  kctl -n "$STRESS_NS" patch agents.kubeadp.io "$ag" --type=merge -p '{"spec":{"hosts":["jobs"]}}' >/dev/null || return 1
  _hosts_check_13() { kctl -n "$STRESS_NS" get agents.kubeadp.io "${ag}" -o jsonpath='{.status.conditions[?(@.type=="HostsChangeBlocked")].message}' | grep -q "${ag}-s-block"; }
  poll_until 60 2 "HostsChangeBlocked names blocking session" _hosts_check_13 || return 1

  # Delete blocking session -> removal succeeds
  kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io "${ag}-s-block" --wait=false >/dev/null 2>&1 || true
  _hosts_check_14() { [[ "$(kctl -n "$STRESS_NS" get agents.kubeadp.io "${ag}" -o jsonpath='{.status.hosts[*]}')" == 'jobs' ]]; }
  poll_until 60 2 "${ag} drops sessions after session removed" _hosts_check_14 || return 1
  return 0
}

# Case (f): upgrade migration from a pre-existing Deployment carrying KUBEADP_ROLE.
case_hosts_07_upgrade_migration_from_kubeadp_role() {
  ensure_team "hosts-team" || return 1
  ensure_project "hosts-proj" || return 1
  local role want
  cleanup_init
  trap cleanup_run RETURN
  for role in worker orchestrator; do
    if [[ "$role" == "worker" ]]; then want="jobs"; else want="sessions"; fi
    local ag="hosts-mig-${role}"
    _hosts_cleanup "$ag"
    [[ "$STRESS_DRY_RUN" == "1" ]] || cleanup_k8s deployments "${ag}-server" "$STRESS_NS"
    kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: apps/v1
kind: Deployment
metadata:
  name: ${ag}-server
spec:
  replicas: 0
  selector:
    matchLabels: { kubeadp.io/agent: ${ag} }
  template:
    metadata:
      labels: { kubeadp.io/agent: ${ag} }
    spec:
      containers:
      - name: kubeadp-agent
        image: busybox:1.36
        env:
        - name: KUBEADP_ROLE
          value: ${role}
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata: { name: ${ag} }
spec:
  teamRef: { name: hosts-team }
  projects: [{ name: hosts-proj }]
  workspaceDir: /workspace
  suspend: true
EOF
    if [[ "$STRESS_DRY_RUN" == "1" ]]; then
      continue
    fi
    _hosts_check_15() { [[ "$(kctl -n "$STRESS_NS" get agents.kubeadp.io "${ag}" -o jsonpath='{.spec.hosts[*]}')" == "${want}" ]]; }
    poll_until 60 2 "${ag} migrated from KUBEADP_ROLE=${role} to spec.hosts=[${want}]" _hosts_check_15 || return 1
    assert_eq "$want" "$(kctl -n "$STRESS_NS" get agents.kubeadp.io "$ag" -o jsonpath='{.status.hosts[*]}')" "${ag} status.hosts" || return 1
  done
  return 0
}
