#!/usr/bin/env bash
# Area: stress cases for the hotfix-1 changes: the shallow boundary file of a
# depth-synced repository, the labelled Roles API, PVC expansion of an Agent,
# late cleanup of deleted jobs / diff of a running job / session restart,
# sign-in files reaching run homes, a project following its repository,
# preflight kinds, and long global instructions for Antigravity.
#
# This file uses backticks instead of the dollar-paren form for command
# substitution: the file is carried to the gate as a CI patch parameter, and
# the pipeline interprets the dollar-paren form in that parameter as a
# variable reference.

# The sandbox exposes the repository's shallow file to the job, so a job in
# a project repository synced with depth 1 sees exactly the depth-1 commits,
# the boundary line of the synced history is in the file, and git history
# walks stop at the boundary.
case_depth_01_job_reads_shallow_boundary() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local ag="stress-depth" proj="stress-depth"
  local probe='RUN: GD=`git rev-parse --git-common-dir`; if [ -f "$GD/shallow" ]; then echo SH:yes; if grep -q `git log -1 --format=%H` "$GD/shallow"; then echo M:yes; else echo M:no; fi; else echo SH:no; fi; echo N:`git rev-list --count HEAD`'

  cleanup_init
  trap cleanup_run RETURN
  drop_other_agents "$ag"
  ensure_team stress-agents
  cleanup_k8s projects.kubeadp.io "$proj" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$ag" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-depth-job "$STRESS_NS"

  local manifest
  manifest="apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: ${proj}
  namespace: ${STRESS_NS}
spec:
  displayName: ${proj}
  repos:
  - name: hello
    git:
      repository: https://github.com/octocat/Hello-World.git
      ref: master
      depth: 1
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${ag}
  namespace: ${STRESS_NS}
spec:
  hosts: [jobs]
  projects:
  - name: ${proj}
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  config: `mock_config`
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$manifest" >/dev/null; then
    return 1
  fi

  wait_agent_ready "$ag" 180 || return 1

  local job
  job="apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-depth-job
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${ag}
  project: ${proj}
  model: mock/mock-model
  description: '${probe}'
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$job" >/dev/null; then
    return 1
  fi

  wait_job_phase stress-depth-job Completed 180 || return 1

  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-depth-job/job-log?plane=all"
    assert_http_status 200 "GET job logs" || return 1
    assert_contains "$REST_BODY" "SH:yes" "the job sandbox shows the shallow boundary file read-only" || return 1
    assert_contains "$REST_BODY" "M:yes" "the boundary line of the synced history is in the shallow file" || return 1
    assert_contains "$REST_BODY" "N:1" "the job sees exactly the depth-1 history" || return 1
  fi
  return 0
}

# The cluster-wide GET /api/v1/roles lists only Roles and ClusterRoles
# labelled kubeadp.io/role=true: the API create sets the label, an API edit
# keeps it, an unlabelled role is a 404 on the read routes, and a caller
# without the kubeadp.io list right is refused.
case_roles_03_labelled_roles_api() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local role="stress-hotfix-role" unlabelled="stress-hotfix-unlabelled"

  cleanup_init
  trap cleanup_run RETURN
  _roles_admin || return 1
  cleanup_k8s role "$role" "$STRESS_NS"
  cleanup_k8s role "$unlabelled" "$STRESS_NS"

  # A Role created through the API gets the label.
  rest_call roles-admin POST "/api/v1/namespaces/${STRESS_NS}/roles" \
    "{\"name\":\"${role}\",\"rules\":[{\"apiGroups\":[\"\"],\"resources\":[\"configmaps\"],\"verbs\":[\"get\"]}]}"
  assert_http_status "201" "POST role ${role}" || return 1
  local label
  label=`kctl -n "$STRESS_NS" get role "$role" -o jsonpath='{.metadata.labels.kubeadp\.io/role}' 2>/dev/null`
  assert_eq "true" "$label" "the API create sets kubeadp.io/role=true" || return 1

  # An unlabelled role created out-of-band stays invisible to the API.
  local unobj
  unobj="apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: ${unlabelled}
  namespace: ${STRESS_NS}
rules:
- apiGroups: [\"\"]
  resources: [\"configmaps\"]
  verbs: [\"get\"]
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$unobj" >/dev/null; then
    return 1
  fi

  # The cluster-wide list shows the labelled role with kind and namespace and
  # not the unlabelled one.
  rest_call admin GET "/api/v1/roles"
  assert_http_status "200" "GET /api/v1/roles" || return 1
  assert_jq "$REST_BODY" "[.items[] | select(.name == \"${role}\")] | length == 1" "the labelled role is listed exactly once" || return 1
  assert_jq "$REST_BODY" "[.items[] | select(.name == \"${role}\" and .kind == \"Role\" and .namespace == \"${STRESS_NS}\")] | length == 1" "the listed role carries kind and namespace" || return 1
  assert_jq "$REST_BODY" "[.items[] | select(.name == \"${unlabelled}\")] | length == 0" "the unlabelled role is not listed" || return 1

  # The unlabelled role is a 404 on the read routes.
  rest_call roles-admin GET "/api/v1/namespaces/${STRESS_NS}/roles/${unlabelled}"
  assert_http_status "404" "GET unlabelled role is refused" || return 1

  # An API edit mutates the fetched object in place: the label survives and
  # the new rule set is stored.
  local rv res
  rest_call roles-admin GET "/api/v1/namespaces/${STRESS_NS}/roles/${role}"
  assert_http_status "200" "GET role ${role}" || return 1
  rv=`jq -r .resourceVersion <<<"$REST_BODY"`
  rest_call roles-admin PUT "/api/v1/namespaces/${STRESS_NS}/roles/${role}" \
    "{\"name\":\"${role}\",\"rules\":[{\"apiGroups\":[\"\"],\"resources\":[\"configmaps\",\"secrets\"],\"verbs\":[\"get\"]}],\"resourceVersion\":\"${rv}\"}"
  assert_http_status "200" "edit rules of ${role}" || return 1
  label=`kctl -n "$STRESS_NS" get role "$role" -o jsonpath='{.metadata.labels.kubeadp\.io/role}' 2>/dev/null`
  assert_eq "true" "$label" "the API edit keeps kubeadp.io/role=true" || return 1
  res=`kctl -n "$STRESS_NS" get role "$role" -o jsonpath='{.rules[0].resources}' 2>/dev/null`
  assert_contains "$res" "secrets" "the edited rule set is stored" || return 1

  # Delete; the role disappears from the list.
  rest_call roles-admin DELETE "/api/v1/namespaces/${STRESS_NS}/roles/${role}"
  assert_http_in "204 200" "delete role ${role}" || return 1
  rest_call admin GET "/api/v1/roles"
  assert_http_status "200" "GET /api/v1/roles after delete" || return 1
  assert_jq "$REST_BODY" "[.items[] | select(.name == \"${role}\")] | length == 0" "the deleted role is not listed" || return 1

  # A caller without the kubeadp.io list right is refused.
  rest_call no-perm GET "/api/v1/roles"
  assert_http_in "403 401" "no-rights caller refused" || return 1
  return 0
}

# An Agent asking for a larger PVC on a StorageClass without
# allowVolumeExpansion gets the StorageExpansion condition with reason
# ExpansionNotAllowed and for a smaller one ShrinkNotSupported: the claim is
# left untouched in both cases, the Agent stays Ready, and the condition
# clears again when the wanted size equals the claim size.
case_storage_01_pvc_expansion_not_supported() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local ag="stress-storage"

  cleanup_init
  trap cleanup_run RETURN
  drop_other_agents "$ag"
  ensure_team stress-agents
  cleanup_k8s agents.kubeadp.io "$ag" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "$ag" "$STRESS_NS"

  local manifest
  manifest="apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: ${ag}
  namespace: ${STRESS_NS}
spec:
  displayName: ${ag}
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${ag}
  namespace: ${STRESS_NS}
spec:
  hosts: [jobs, sessions]
  projects:
  - name: ${ag}
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  config: `mock_config`
  persistence:
    sessions:
      storageClassName: local-path
      size: 1Gi
    workspace:
      storageClassName: local-path
      size: 1Gi
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$manifest" >/dev/null; then
    return 1
  fi
  wait_agent_ready "$ag" 150 || return 1

  local pvc
  for pvc in "${ag}-server-sessions" "${ag}-server-workspace"; do
    _storage01_bound_1gi() {
      local phase size
      phase=`kctl -n "$STRESS_NS" get pvc "$pvc" -o jsonpath='{.status.phase}' 2>/dev/null`
      size=`kctl -n "$STRESS_NS" get pvc "$pvc" -o jsonpath='{.spec.resources.requests.storage}' 2>/dev/null`
      [[ "$phase" == "Bound" && "$size" == "1Gi" ]]
    }
    if ! poll_until 60 2 "pvc $pvc Bound at 1Gi" _storage01_bound_1gi; then
      fail_case "pvc $pvc Bound at 1Gi" `kctl -n "$STRESS_NS" get pvc "$pvc" -o jsonpath='{.status.phase}/{.spec.resources.requests.storage}' 2>/dev/null` "$ag"
      return 1
    fi
  done

  _storage01_reason() {
    kctl -n "$STRESS_NS" get agents.kubeadp.io "$ag" -o jsonpath='{.status.conditions[?(@.type=="StorageExpansion")].reason}' 2>/dev/null
  }
  _storage01_expansion_refused() { [[ "`_storage01_reason`" == "ExpansionNotAllowed" ]]; }
  _storage01_shrink_refused() { [[ "`_storage01_reason`" == "ShrinkNotSupported" ]]; }
  _storage01_condition_cleared() { [[ -z "`_storage01_reason`" ]]; }

  # A larger session claim on a non-expandable class is refused on the
  # condition; the claim itself is left untouched.
  kctl -n "$STRESS_NS" patch agents.kubeadp.io "$ag" --type=merge -p '{"spec":{"persistence":{"sessions":{"size":"2Gi"}}}}' >/dev/null || return 1
  if ! poll_until 120 2 "StorageExpansion reason ExpansionNotAllowed" _storage01_expansion_refused; then
    fail_case "StorageExpansion reason ExpansionNotAllowed" "reason=`_storage01_reason`" "$ag"; return 1
  fi
  assert_eq "1Gi" `kctl -n "$STRESS_NS" get pvc "${ag}-server-sessions" -o jsonpath='{.spec.resources.requests.storage}' 2>/dev/null` \
    "the refused claim keeps its size" || return 1
  assert_eq "True" `kctl -n "$STRESS_NS" get agents.kubeadp.io "$ag" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null` \
    "the Agent stays Ready while the expansion is refused" || return 1

  # A smaller claim is refused with ShrinkNotSupported as well.
  kctl -n "$STRESS_NS" patch agents.kubeadp.io "$ag" --type=merge -p '{"spec":{"persistence":{"sessions":{"size":"512Mi"}}}}' >/dev/null || return 1
  if ! poll_until 120 2 "StorageExpansion reason ShrinkNotSupported" _storage01_shrink_refused; then
    fail_case "StorageExpansion reason ShrinkNotSupported" "reason=`_storage01_reason`" "$ag"; return 1
  fi

  # Reverting to the claim size clears the condition.
  kctl -n "$STRESS_NS" patch agents.kubeadp.io "$ag" --type=merge -p '{"spec":{"persistence":{"sessions":{"size":"1Gi"}}}}' >/dev/null || return 1
  if ! poll_until 120 2 "StorageExpansion condition cleared" _storage01_condition_cleared; then
    fail_case "StorageExpansion condition cleared" "reason=`_storage01_reason`" "$ag"; return 1
  fi
  return 0
}

# With an expandable StorageClass (STRESS_EXPANDABLE_STORAGE_CLASS), a larger
# requested PVC size is expanded end to end: the claim request and capacity
# reach the wanted size, the Agent pod completes the filesystem resize, and
# the StorageExpansion condition disappears.
case_storage_02_pvc_expansion_real() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local sc="${STRESS_EXPANDABLE_STORAGE_CLASS:-}"
  if [[ -z "$sc" ]]; then
    [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
    CASE_FAIL_REASON="SKIPPED-BECAUSE(STRESS_EXPANDABLE_STORAGE_CLASS names no StorageClass that can expand)"
    return 42
  fi

  local ag="stress-storage-real"
  cleanup_init
  trap cleanup_run RETURN
  drop_other_agents "$ag"
  ensure_team stress-agents
  cleanup_k8s agents.kubeadp.io "$ag" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "$ag" "$STRESS_NS"

  local manifest
  manifest="apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: ${ag}
  namespace: ${STRESS_NS}
spec:
  displayName: ${ag}
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${ag}
  namespace: ${STRESS_NS}
spec:
  hosts: [jobs, sessions]
  projects:
  - name: ${ag}
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  config: `mock_config`
  persistence:
    sessions:
      storageClassName: ${sc}
      size: 1Gi
    workspace:
      storageClassName: ${sc}
      size: 1Gi
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$manifest" >/dev/null; then
    return 1
  fi
  wait_agent_ready "$ag" 150 || return 1

  local pvc="${ag}-server-sessions"
  kctl -n "$STRESS_NS" patch agents.kubeadp.io "$ag" --type=merge -p '{"spec":{"persistence":{"sessions":{"size":"2Gi"}}}}' >/dev/null || return 1

  _storage02_expanded() {
    local req cap cond
    req=`kctl -n "$STRESS_NS" get pvc "$pvc" -o jsonpath='{.spec.resources.requests.storage}' 2>/dev/null`
    cap=`kctl -n "$STRESS_NS" get pvc "$pvc" -o jsonpath='{.status.capacity.storage}' 2>/dev/null`
    cond=`kctl -n "$STRESS_NS" get agents.kubeadp.io "$ag" -o jsonpath='{.status.conditions[?(@.type=="StorageExpansion")].reason}' 2>/dev/null`
    [[ "$req" == "2Gi" && "$cap" == "2Gi" && -z "$cond" ]]
  }
  if ! poll_until 120 3 "the claim expands to 2Gi and the StorageExpansion condition clears" _storage02_expanded; then
    fail_case "PVC expansion on ${sc} completes end to end" \
      "request=`kctl -n "$STRESS_NS" get pvc "$pvc" -o jsonpath='{.spec.resources.requests.storage}' 2>/dev/null` capacity=`kctl -n "$STRESS_NS" get pvc "$pvc" -o jsonpath='{.status.capacity.storage}' 2>/dev/null` condition=`kctl -n "$STRESS_NS" get agents.kubeadp.io "$ag" -o jsonpath='{.status.conditions[?(@.type=="StorageExpansion")].reason}' 2>/dev/null`" \
      "the expandable class ${sc} did not complete the expansion (driver, pod restart, or filesystem resize)"
    return 1
  fi
  return 0
}

# A Job deleted while its Agent is unreachable (suspended) gets its worker
# job remembered on the Agent in kubeadp.io/pending-job-cleanups; when the
# Agent answers again the remembered cleanup runs, the worker job is gone
# and the annotation is cleared.
case_jobs_50_pending_job_cleanups() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local ag="stress-late" job="stress-late-clean"

  cleanup_init
  trap cleanup_run RETURN
  drop_other_agents "$ag"
  ensure_team stress-agents
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$ag" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "$ag" "$STRESS_NS"

  local manifest
  manifest="apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: ${ag}
  namespace: ${STRESS_NS}
spec:
  displayName: ${ag}
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${ag}
  namespace: ${STRESS_NS}
spec:
  hosts: [jobs]
  projects:
  - name: ${ag}
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  config: `mock_config`
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$manifest" >/dev/null; then
    return 1
  fi
  wait_agent_ready "$ag" 150 || return 1

  local jobobj
  jobobj="apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${ag}
  project: ${ag}
  model: mock/mock-model
  description: SLOW300
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$jobobj" >/dev/null; then
    return 1
  fi
  wait_job_phase "$job" Running 120 || return 1

  local uid jobid
  uid=`kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.metadata.uid}'`
  _j30_jobid_set() { [[ -n `kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.jobId}' 2>/dev/null` ]]; }
  if ! poll_until 60 2 "the worker job id is recorded" _j30_jobid_set; then
    fail_case "status.jobId recorded" "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.phase}' 2>/dev/null)" "$job"
    return 1
  fi
  jobid=`kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.jobId}'`

  # Suspend the Agent (its server scales to 0) and delete the Job while the
  # worker API is down: the cleanup must be postponed on the Agent.
  kctl -n "$STRESS_NS" patch agents.kubeadp.io "$ag" --type=merge -p '{"spec":{"suspend":true}}' >/dev/null || return 1
  # A worker that still shuts down would clean the job at once.
  _j30_down() {
    [[ `kctl -n "$STRESS_NS" get deploy "${ag}-server" -o jsonpath='{.spec.replicas}' 2>/dev/null` == "0" ]] || return 1
    [[ -z `kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=$ag" -o name 2>/dev/null` ]]
  }
  poll_until 120 2 "the pod of the suspended Agent is gone" _j30_down || return 1
  kctl -n "$STRESS_NS" delete jobs.kubeadp.io "$job" --wait=false >/dev/null || return 1

  _j30_ann() {
    kctl -n "$STRESS_NS" get agents.kubeadp.io "$ag" -o jsonpath='{.metadata.annotations.kubeadp\.io/pending-job-cleanups}' 2>/dev/null
  }
  _j30_pending() {
    local ann
    ann=`_j30_ann`
    [[ -n "$ann" ]] || return 1
    [[ `jq -r --arg id "$jobid" '[.[] | select(. == $id)] | length' <<<"$ann" 2>/dev/null` == "1" ]]
  }
  if ! poll_until 90 2 "the worker job is remembered on the suspended Agent" _j30_pending; then
    fail_case "kubeadp.io/pending-job-cleanups holds the worker job" "annotation=`_j30_ann` jobid=$jobid" "$job"
    return 1
  fi

  # Bring the Agent back: the remembered cleanup runs and the annotation
  # clears, and the worker job is gone from the worker's job list.
  kctl -n "$STRESS_NS" patch agents.kubeadp.io "$ag" --type=merge -p '{"spec":{"suspend":false}}' >/dev/null || return 1
  wait_agent_ready "$ag" 150 || return 1

  _j30_drained() {
    local ann
    ann=`_j30_ann`
    if [[ -n "$ann" ]] && [[ `jq -r --arg id "$jobid" '[.[] | select(. == $id)] | length' <<<"$ann" 2>/dev/null` == "1" ]]; then
      return 1
    fi
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/${ag}/worker/jobs"
    [[ `jq -r --arg id "$jobid" '[.[] | select(.job_id == $id)] | length' <<<"$REST_BODY" 2>/dev/null` == "0" ]]
  }
  if ! poll_until 120 3 "the remembered worker job is cleaned when the Agent answers again" _j30_drained; then
    fail_case "pending job cleanup drained" "annotation=`_j30_ann`" "$job"
    return 1
  fi
  return 0
}

# The diff of a Job that is still running is served while it runs: after the
# job modified a file, its diff endpoint answers 200 with the change while
# the Job is in phase Running (the diff uses its own index, no lock on the
# running one).
case_jobs_51_running_job_diff() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local ag="stress-worker" job="stress-run-diff"

  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"

  ensure_worker_agent "$ag" || return $?

  local jobobj
  jobobj="apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${ag}
  project: stress-worker
  model: mock/mock-model
  description: 'SLOW60 RUN: echo changed > changed.txt'
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$jobobj" >/dev/null; then
    return 1
  fi
  wait_job_phase "$job" Running 120 || return 1

  # The job writes the file after the mock's first slow answer; wait for it.
  _j31_file_there() {
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/${job}/cat?path=changed.txt"
    [[ "$REST_STATUS" == "200" ]]
  }
  if ! poll_until 90 2 "the running job created changed.txt" _j31_file_there; then
    fail_case "the running job created changed.txt" "cat status=$REST_STATUS" "$job"
    return 1
  fi

  # The diff must be served while the Job is still Running.
  local phase
  phase=`kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.phase}' 2>/dev/null`
  assert_eq "Running" "$phase" "the Job is still running when its diff is read" || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/${job}/diff"
  assert_http_status "200" "diff of the running job is served" || return 1
  assert_contains "$REST_BODY" "changed.txt" "the diff shows the modification of the running job" || return 1
  return 0
}

# A session restart answers 202 at once with phase Restarting; the session
# reports Restarting and comes back Running with the same engine session id
# (the conversation is kept, the restart runs in the background).
case_sessions_14_restart_in_background() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local sess="stress-sess-restart"

  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"

  ensure_orchestrator "stress-orch" "stress-team" || return 1
  require_agent_ready "stress-orch" || return $?

  local sessobj
  sessobj="apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  project: stress-orch
  model: mock/mock-model
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$sessobj" >/dev/null; then
    return 1
  fi
  wait_session_running "$sess" 120 || return 1

  local sid
  sid=`kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" -o jsonpath='{.status.sessionId}' 2>/dev/null`
  assert_ne "" "$sid" "the session has an engine session id before the restart" || return 1
  local started
  started=`kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" -o jsonpath='{.status.startTime}' 2>/dev/null`

  # The restart answers at once (202) and already reports Restarting.
  local t0 t1
  t0=`date +%s`
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions/${sess}/restart"
  t1=`date +%s`
  assert_http_status "202" "restart answers 202" || return 1
  assert_jq "$REST_BODY" '.phase == "Restarting"' "the restart response reports phase Restarting" || return 1
  if (( t1 - t0 >= 15 )); then
    fail_case "restart answers at once" "took $(( t1 - t0 )) s" "the restart must not wait for the engine to come back"
    return 1
  fi

  # The session comes back Running with a new start time and the same engine
  # session id. A fast engine restarts within a second, so the state in between
  # is not looked for.
  _s14_state() {
    kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" -o jsonpath='{.status.phase} {.status.startTime}' 2>/dev/null
  }
  _s14_restarted() {
    local state; state=`_s14_state`
    [[ "$state" == "Running "?* && "$state" != "Running ${started}" ]]
  }
  if ! poll_until 120 2 "the session is Running again after the restart" _s14_restarted; then
    fail_case "session Running with a new start time" "state=`_s14_state` before=${started}" "$sess"
    return 1
  fi
  local sid2
  sid2=`kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" -o jsonpath='{.status.sessionId}' 2>/dev/null`
  assert_eq "$sid" "$sid2" "the engine session id survives the restart" || return 1
  return 0
}

# The log of a session without memory lists the turn a message starts, with its
# duration, and never the text of the message or of the answer.
case_sessions_15_turns_in_the_log() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local sess="stress-sess-turns" text="TURNTEXT4711"

  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"
  ensure_orchestrator "stress-orch" "stress-team" || return 1
  require_agent_ready "stress-orch" || return $?

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF || return 1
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
  wait_session_running "$sess" 120 || return 1
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions/${sess}/message" "{\"text\":\"${text}\"}"
  assert_http_status "202" "the message is accepted" || return 1

  _s15_turn_done() {
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agentsessions/${sess}/log"
    jq -es 'any(.[]; .event == "turn_started") and any(.[]; .event == "turn_finished" and .duration_ms != null)' <<<"$REST_BODY" >/dev/null 2>&1
  }
  if ! poll_until 90 2 "the turn is in the session log" _s15_turn_done; then
    fail_case "turn_started and turn_finished with duration_ms" "log=${REST_BODY:0:600}" "$sess"
    return 1
  fi
  if grep -q "$text" <<<"$REST_BODY"; then
    fail_case "no text of the conversation in the log" "log=${REST_BODY:0:600}" "$sess"
    return 1
  fi
  return 0
}

# The agent's sign-in file (.claude/.credentials.json) reaches the run homes:
# a run started after the agent signed in gets the file through the home
# prepare, the sign-in watcher updates the run home of an already running run
# when the agent's sign-in changes, a file that does not parse as a sign-in
# is never propagated, and a session run home gets the current sign-in too.
# Only the file mechanics are covered: a real login (OAuth, token refresh
# against the provider) is not possible with the mock engine.
case_signin_01_agent_sign_in_reaches_run_homes() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local ag="stress-signin" job="stress-signin-job" sess="stress-sess-signin"
  local v1='{"claudeAiOauth":{"accessToken":"tok-1","refreshToken":"ref-1","expiresAt":1893456000000}}'
  local v2='{"claudeAiOauth":{"accessToken":"tok-2","refreshToken":"ref-2","expiresAt":1893456000000}}'
  local v3='{"claudeAiOauth":{"accessToken":"tok-3","refreshToken":"ref-3","expiresAt":1893456000000}}'
  local garbage='this is not a sign in'

  cleanup_init
  trap cleanup_run RETURN
  drop_other_agents "$ag"
  ensure_team stress-agents
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$ag" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "$ag" "$STRESS_NS"

  local manifest
  manifest="apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: ${ag}
  namespace: ${STRESS_NS}
spec:
  displayName: ${ag}
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${ag}
  namespace: ${STRESS_NS}
spec:
  persistence:
    sessions:
      size: 256Mi
    workspace:
      size: 1Gi
  hosts: [jobs, sessions]
  projects:
  - name: ${ag}
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  config: `mock_config`
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$manifest" >/dev/null; then
    return 1
  fi
  wait_agent_ready "$ag" 120 || return 1

  local agent_home state_root
  agent_home=`kctl -n "$STRESS_NS" exec "deploy/${ag}-server" -c kubeadp-agent -- sh -c 'echo $HOME' 2>/dev/null`
  state_root=`kctl -n "$STRESS_NS" exec "deploy/${ag}-server" -c kubeadp-agent -- sh -c 'echo $AGENT_RUN_STATE_ROOT' 2>/dev/null`
  assert_ne "" "$agent_home" "the agent home is known" || return 1
  assert_ne "" "$state_root" "the agent state root is known" || return 1

  _sign_write() {
    local b64
    b64=`printf '%s' "$1" | base64 -w0`
    kctl -n "$STRESS_NS" exec "deploy/${ag}-server" -c kubeadp-agent -- sh -c \
      "mkdir -p ${agent_home}/.claude && printf %s $b64 | base64 -d > ${agent_home}/.claude/.credentials.json"
  }
  _sign_read() {
    kctl -n "$STRESS_NS" exec "deploy/${ag}-server" -c kubeadp-agent -- sh -c "cat $1" 2>/dev/null
  }

  # Sign the agent in before any run starts.
  _sign_write "$v1" || return 1

  local jobobj
  jobobj="apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${ag}
  project: ${ag}
  model: mock/mock-model
  description: SLOW180
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$jobobj" >/dev/null; then
    return 1
  fi
  wait_job_phase "$job" Running 120 || return 1
  local jobid job_home
  _s01_jobid_set() { [[ -n `kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.jobId}' 2>/dev/null` ]]; }
  if ! poll_until 60 2 "the worker job id is recorded" _s01_jobid_set; then
    fail_case "status.jobId recorded" "" "$job"
    return 1
  fi
  jobid=`kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.jobId}'`
  job_home="${state_root}/job-data/${jobid}/home"

  # The prepared run home carries the sign-in.
  _s01_home_v1() { [[ "`_sign_read "${job_home}/.claude/.credentials.json"`" == "$v1" ]]; }
  if ! poll_until 45 2 "the job run home carries the sign-in" _s01_home_v1; then
    fail_case "job run home carries the sign-in" "content=`_sign_read "${job_home}/.claude/.credentials.json"`" "$job"
    return 1
  fi

  # The watcher updates the run home of the already running run.
  _sign_write "$v2" || return 1
  _s01_home_v2() { [[ "`_sign_read "${job_home}/.claude/.credentials.json"`" == "$v2" ]]; }
  if ! poll_until 30 2 "the watcher brings the new sign-in to the running run" _s01_home_v2; then
    fail_case "watcher update of the running run home" "content=`_sign_read "${job_home}/.claude/.credentials.json"`" "$job"
    return 1
  fi

  # A file that does not parse as a sign-in is never propagated.
  _sign_write "$garbage" || return 1
  local t0
  t0=`date +%s`
  _s01_two_cycles_passed() { (( `date +%s` - t0 >= 20 )); }
  if ! poll_until 25 1 "two watcher cycles pass" _s01_two_cycles_passed; then
    return 1
  fi
  assert_eq "$v2" "`_sign_read "${job_home}/.claude/.credentials.json"`" "the unparseable sign-in is not propagated" || return 1

  # A session run home gets the current (restored) sign-in.
  _sign_write "$v3" || return 1
  kctl -n "$STRESS_NS" delete jobs.kubeadp.io "$job" --wait=false >/dev/null || return 1
  local sessobj
  sessobj="apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${ag}
  project: ${ag}
  model: mock/mock-model
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$sessobj" >/dev/null; then
    return 1
  fi
  wait_session_running "$sess" 90 || return 1
  local sess_home="${state_root}/session-data/${sess}/home"
  _s01_sess_v3() { [[ "`_sign_read "${sess_home}/.claude/.credentials.json"`" == "$v3" ]]; }
  if ! poll_until 45 2 "the session run home carries the current sign-in" _s01_sess_v3; then
    fail_case "session run home carries the sign-in" "content=`_sign_read "${sess_home}/.claude/.credentials.json"`" "$sess"
    return 1
  fi

  assert_eq "$v3" "`_sign_read "${agent_home}/.claude/.credentials.json"`" "the agent's own sign-in is untouched" || return 1
  return 0
}

# A project follows a repository added to or removed from it: without
# repositories the project has the generated empty repository (one commit
# "kubeadp: initial commit for project <name>", no files); when it gets a
# repository of its own name, the generated folder is replaced by the
# fetched repository only when untouched (a job then runs in it and no
# place-taken marker is left); a touched folder is kept, the marker appears
# and a job in it is refused; removing the repository gives the generated
# empty repository back.
case_follows_01_project_follows_its_repository() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local ag="stress-follows" pA="stress-follows" pB="stress-follows-b"
  local genA="kubeadp: initial commit for project ${pA}"
  local genB="kubeadp: initial commit for project ${pB}"
  local pathA="/workspace/${pA}/contexts/${pA}"
  local pathB="/workspace/${pB}/contexts/${pB}"
  local repoUrl="https://github.com/octocat/Hello-World.git"

  cleanup_init
  trap cleanup_run RETURN
  drop_other_agents "$ag"
  ensure_team stress-agents
  cleanup_k8s agents.kubeadp.io "$ag" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "$pA" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "$pB" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-follows-refused "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-follows-job "$STRESS_NS"

  local manifest
  manifest="apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: ${pA}
  namespace: ${STRESS_NS}
spec:
  displayName: ${pA}
---
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: ${pB}
  namespace: ${STRESS_NS}
spec:
  displayName: ${pB}
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${ag}
  namespace: ${STRESS_NS}
spec:
  persistence:
    sessions:
      size: 256Mi
    workspace:
      size: 1Gi
  hosts: [jobs]
  projects:
  - name: ${pA}
  - name: ${pB}
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  config: `mock_config`
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$manifest" >/dev/null; then
    return 1
  fi
  wait_agent_ready "$ag" 120 || return 1

  _gitlog() { kctl -n "$STRESS_NS" exec "deploy/${ag}-server" -c kubeadp-agent -- sh -c "git -C $1 log -1 --format=%s" 2>/dev/null; }
  _gitcount() { kctl -n "$STRESS_NS" exec "deploy/${ag}-server" -c kubeadp-agent -- sh -c "git -C $1 rev-list --count HEAD" 2>/dev/null; }
  _file_there() { kctl -n "$STRESS_NS" exec "deploy/${ag}-server" -c kubeadp-agent -- sh -c "test -f $1 && echo yes || echo no" 2>/dev/null; }
  _marker_there() { kctl -n "$STRESS_NS" exec "deploy/${ag}-server" -c kubeadp-agent -- sh -c "test -f /workspace/.roots/.place-taken-$1.$1 && echo yes || echo no" 2>/dev/null; }

  # 1. Both projects have the generated empty repository.
  assert_eq "$genA" "`_gitlog ${pathA}`" "project ${pA} has the generated empty repository" || return 1
  assert_eq "1" "`_gitcount ${pathA}`" "the generated repository of ${pA} has exactly one commit" || return 1
  assert_eq "$genB" "`_gitlog ${pathB}`" "project ${pB} has the generated empty repository" || return 1

  # 2. A touched generated folder is kept when the repository arrives: the
  #    place-taken marker appears and a job in it is refused.
  kctl -n "$STRESS_NS" exec "deploy/${ag}-server" -c kubeadp-agent -- sh -c \
    "cd ${pathA} && echo touched > touched.txt && git add touched.txt && git -c user.name=kubeadp -c user.email=kubeadp@localhost commit -qm touched" || return 1
  kctl -n "$STRESS_NS" patch projects.kubeadp.io "${pA}" --type=merge \
    -p "{\"spec\":{\"repos\":[{\"name\":\"${pA}\",\"git\":{\"repository\":\"${repoUrl}\",\"ref\":\"master\",\"sync\":{\"interval\":\"30s\"}}}]}}" >/dev/null || return 1

  _f01_marker_yes() { [[ "`_marker_there ${pA}`" == "yes" ]]; }
  if ! poll_until 90 3 "the place-taken marker of the touched folder" _f01_marker_yes; then
    fail_case "place-taken marker for the touched folder" "marker=`_marker_there ${pA}` subject=`_gitlog ${pathA}`" "$pA"
    return 1
  fi
  assert_eq "2" "`_gitcount ${pathA}`" "the touched folder is kept with its commit" || return 1
  assert_eq "no" "`_file_there ${pathA}/README`" "the fetched repository is not published into the touched folder" || return 1

  local refusedjob
  refusedjob="apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-follows-refused
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${ag}
  project: ${pA}
  model: mock/mock-model
  description: 'RUN: echo x > x.txt'
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$refusedjob" >/dev/null; then
    return 1
  fi
  _f01_refused_failed() {
    [[ `kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-follows-refused -o jsonpath='{.status.phase}' 2>/dev/null` == "Failed" ]]
  }
  if ! poll_until 90 2 "the job in the touched repository is refused" _f01_refused_failed; then
    fail_case "job in the touched repository refused" "phase=`kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-follows-refused -o jsonpath='{.status.phase}' 2>/dev/null`" "stress-follows-refused"
    return 1
  fi

  # 3. The untouched project gets the fetched repository in place of the
  #    generated folder; a job runs in it and no marker is left.
  kctl -n "$STRESS_NS" patch projects.kubeadp.io "${pB}" --type=merge \
    -p "{\"spec\":{\"repos\":[{\"name\":\"${pB}\",\"git\":{\"repository\":\"${repoUrl}\",\"ref\":\"master\",\"sync\":{\"interval\":\"30s\"}}}]}}" >/dev/null || return 1
  _f01_b_replaced() {
    [[ "`_file_there ${pathB}/README`" == "yes" ]] && [[ "`_gitlog ${pathB}`" != "$genB" ]]
  }
  if ! poll_until 90 3 "the fetched repository replaces the generated folder of ${pB}" _f01_b_replaced; then
    fail_case "replacement of the generated folder" "subject=`_gitlog ${pathB}` readme=`_file_there ${pathB}/README`" "$pB"
    return 1
  fi
  assert_eq "no" "`_marker_there ${pB}`" "the clean replacement leaves no place-taken marker" || return 1

  local jobobj
  jobobj="apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-follows-job
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${ag}
  project: ${pB}
  model: mock/mock-model
  description: 'RUN: echo ok > ok.txt'
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$jobobj" >/dev/null; then
    return 1
  fi
  wait_job_phase stress-follows-job Completed 120 || return 1

  # 4. Removing the repository gives the generated empty repository back.
  kctl -n "$STRESS_NS" patch projects.kubeadp.io "${pB}" --type=merge -p '{"spec":{"repos":null}}' >/dev/null || return 1
  _f01_b_again() {
    [[ "`_gitlog ${pathB}`" == "$genB" ]] && [[ "`_gitcount ${pathB}`" == "1" ]]
  }
  if ! poll_until 90 3 "removing the repository gives the generated empty repository back" _f01_b_again; then
    fail_case "generated empty repository back after removal" "subject=`_gitlog ${pathB}` count=`_gitcount ${pathB}`" "$pB"
    return 1
  fi
  return 0
}

# The preflight check of the 2026.12.2 upgrade passes on the live cluster:
# one object of every checked kind (Agent, AgentTemplate, KubeadpConfig,
# AgentSession, CronJob, Job, Project) exists with the fields the current
# API server accepts, and the preflight command of the operator image lists
# all of them, reports no blocking finding and exits 0 ("preflight checks
# passed"). Fields the current API server refuses to create (removed in
# 2026.12.2) cannot be part of the case; they are named in the case report.
case_preflight_01_upgrade_check_passes() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local ag="stress-preflight" cfg_created=0

  cleanup_init
  trap cleanup_run RETURN
  drop_other_agents "$ag"
  ensure_team stress-agents
  cleanup_k8s jobs.batch stress-preflight-run "$STRESS_NS"
  cleanup_k8s cronjobs.kubeadp.io stress-cron-preflight "$STRESS_NS"
  cleanup_k8s agentsessions.kubeadp.io stress-sess-preflight "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-preflight-job "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$ag" "$STRESS_NS"
  cleanup_k8s agenttemplates.kubeadp.io stress-preflight-tpl "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "$ag" "$STRESS_NS"
  cleanup_k8s serviceaccount stress-preflight "$STRESS_NS"
  cleanup_k8s clusterrolebinding stress-preflight ""
  cleanup_k8s clusterrole stress-preflight ""

  # The preflight account: the same rights as the helm hook job.
  local rbac
  rbac="apiVersion: v1
kind: ServiceAccount
metadata:
  name: stress-preflight
  namespace: ${STRESS_NS}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: stress-preflight
rules:
- apiGroups: [\"apiextensions.k8s.io\"]
  resources: [\"customresourcedefinitions\"]
  verbs: [\"get\", \"list\"]
- apiGroups: [\"kubeadp.io\"]
  resources: [\"agents\", \"agentsessions\", \"agenttemplates\", \"cronjobs\", \"jobs\", \"kubeadpconfigs\", \"projects\", \"teams\"]
  verbs: [\"get\", \"list\"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: stress-preflight
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: stress-preflight
subjects:
- kind: ServiceAccount
  name: stress-preflight
  namespace: ${STRESS_NS}
"
  if ! kctl apply -f - <<<"$rbac" >/dev/null; then
    return 1
  fi

  local manifest
  manifest="apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: ${ag}
  namespace: ${STRESS_NS}
spec:
  displayName: ${ag}
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${ag}
  namespace: ${STRESS_NS}
spec:
  persistence:
    sessions:
      size: 256Mi
    workspace:
      size: 1Gi
  hosts: [jobs, sessions]
  projects:
  - name: ${ag}
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  config: `mock_config`
---
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata:
  name: stress-preflight-tpl
  namespace: ${STRESS_NS}
spec:
  workspaceDir: /workspace
---
apiVersion: kubeadp.io/v1alpha1
kind: CronJob
metadata:
  name: stress-cron-preflight
  namespace: ${STRESS_NS}
spec:
  schedule: \"0 0 1 1 *\"
  suspend: true
  jobTemplate:
    spec:
      agentRef:
        name: ${ag}
      project: ${ag}
      model: mock/mock-model
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$manifest" >/dev/null; then
    return 1
  fi
  wait_agent_ready "$ag" 120 || return 1

  # The singleton KubeadpConfig must be named cluster; create it only when
  # the suite has not.
  if ! kctl get kubeadpconfigs.kubeadp.io cluster >/dev/null 2>&1; then
    local cfg
    cfg="apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: cluster
spec: {}
"
    if kctl apply -f - <<<"$cfg" >/dev/null 2>&1; then
      cfg_created=1
      cleanup_k8s kubeadpconfigs.kubeadp.io cluster ""
    else
      log_info "KubeadpConfig cluster with an empty spec was refused; the preflight check of this kind stays with the objects of the earlier cases"
    fi
  fi

  local sessobj
  sessobj="apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: stress-sess-preflight
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${ag}
  project: ${ag}
  model: mock/mock-model
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$sessobj" >/dev/null; then
    return 1
  fi

  local jobobj
  jobobj="apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-preflight-job
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${ag}
  project: ${ag}
  model: mock/mock-model
  description: 'RUN: echo ok > ok.txt'
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$jobobj" >/dev/null; then
    return 1
  fi
  wait_job_phase stress-preflight-job Completed 120 || return 1

  # Run the preflight check with the operator image, like the helm hook.
  discover_operator || return 1
  local img
  img=`kctl -n "$STRESS_OPERATOR_NS" get deploy "$STRESS_CONTROLLER_DEPLOY" -o jsonpath='{.spec.template.spec.containers[0].image}' 2>/dev/null`
  assert_ne "" "$img" "the operator image is discoverable" || return 1
  local preflight
  preflight="apiVersion: batch/v1
kind: Job
metadata:
  name: stress-preflight-run
  namespace: ${STRESS_NS}
spec:
  backoffLimit: 1
  activeDeadlineSeconds: 120
  template:
    spec:
      serviceAccountName: stress-preflight
      restartPolicy: Never
      containers:
      - name: preflight
        image: ${img}
        args: [\"preflight\"]
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$preflight" >/dev/null; then
    return 1
  fi

  _pf01_succeeded() {
    [[ `kctl -n "$STRESS_NS" get jobs.batch stress-preflight-run -o jsonpath='{.status.succeeded}' 2>/dev/null` == "1" ]]
  }
  if ! poll_until 120 3 "the preflight job succeeds" _pf01_succeeded; then
    local log
    log=`kctl -n "$STRESS_NS" logs jobs.batch/stress-preflight-run --tail=40 2>/dev/null | grep -v '"level":"info"' | cut -c1-600`
    fail_case "preflight exits 0 on the current objects" "${log:0:1500}" "kubeadp preflight"
    return 1
  fi
  local log
  log=`kctl -n "$STRESS_NS" logs jobs.batch/stress-preflight-run --tail=80 2>/dev/null`
  assert_contains "$log" "preflight checks passed" "the preflight run reports a pass" || return 1
  return 0
}

# Long global instructions reach Antigravity completely: a global
# instructions file above the engine's 24000-byte per-file limit is split
# in order into rule files under the run home's .gemini/config/rules, a
# complete copy sits at .gemini/kubeadp-global-full.md, the AGENTS.md block
# stays under the limit and carries the split note, the Agent reports
# InstructionsLoaded=ExceedLimit with the engine limit in
# status.worker.instructions; a file below the limit loads without a split
# (InstructionsLoaded=Loaded, no part files, content in AGENTS.md).
case_instructions_01_long_global_instructions_reach_antigravity() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local ag="stress-instr" job="stress-instr-job"
  local cm="stress-instr-global"
  local big_line="0123456789012345678901234567890123456789012345678901234567890123456789 line"
  local big_bytes=$(( 400 * (${#big_line} + 1) ))
  local small_file_content='small rule one
small rule two
'
  local n small_bytes=${#small_file_content}

  cleanup_init
  trap cleanup_run RETURN
  drop_other_agents "$ag"
  ensure_team stress-agents
  cleanup_k8s agents.kubeadp.io "$ag" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "$ag" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  cleanup_k8s configmap "$cm" "$STRESS_NS"

  # The instructions reach the Agent the way a user gives them: a ConfigMap.
  _i01_instructions() {
    local text; text=`sed '2,$s/^/    /'`
    kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: ConfigMap
metadata:
  name: ${cm}
  namespace: ${STRESS_NS}
data:
  global.md: |
    ${text}
EOF
  }
  for (( n = 0; n < 400; n++ )); do echo "$big_line"; done | _i01_instructions || return 1

  local manifest
  manifest="apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: ${ag}
  namespace: ${STRESS_NS}
spec:
  displayName: ${ag}
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: ${ag}-standin
  namespace: ${STRESS_NS}
data:
  agy: |
    #!/bin/sh
    # A run gets its prompt on stdin; every other call is a question of the agent.
    case \"\$*\" in *--input-format*) sleep 60 ;; esac
    echo ok
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${ag}
  namespace: ${STRESS_NS}
spec:
  podSpec:
    extraVolumes:
    - name: standin
      configMap:
        name: ${ag}-standin
        defaultMode: 0755
    extraVolumeMounts:
    - name: standin
      mountPath: /usr/local/libexec/agy
      subPath: agy
      readOnly: true
  persistence:
    sessions:
      size: 256Mi
    workspace:
      size: 1Gi
  hosts: [jobs]
  engine: antigravity
  instructions:
    global:
      name: ${cm}
      key: global.md
  projects:
  - name: ${ag}
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  config: `mock_config`
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$manifest" >/dev/null; then
    return 1
  fi
  wait_agent_ready "$ag" 120 || return 1

  _i01_cond_reason() { kctl -n "$STRESS_NS" get agents.kubeadp.io "$ag" -o jsonpath='{.status.conditions[?(@.type=="InstructionsLoaded")].reason}' 2>/dev/null; }
  _i01_cond_message() { kctl -n "$STRESS_NS" get agents.kubeadp.io "$ag" -o jsonpath='{.status.conditions[?(@.type=="InstructionsLoaded")].message}' 2>/dev/null; }

  # 1. The oversized global file: the Agent reports ExceedLimit with the
  #    engine limit and the exact size.
  _i01_exceed() { [[ "`_i01_cond_reason`" == "ExceedLimit" ]]; }
  if ! poll_until 120 3 "the InstructionsLoaded condition reports ExceedLimit" _i01_exceed; then
    fail_case "InstructionsLoaded reason ExceedLimit" "reason=`_i01_cond_reason` message=`_i01_cond_message`" "$ag"
    return 1
  fi
  assert_contains "`_i01_cond_message`" "exceeds engine limit of 24000" "the condition names the engine limit" || return 1
  local instr
  instr=`kctl -n "$STRESS_NS" get agents.kubeadp.io "$ag" -o jsonpath='{.status.worker.instructions}' 2>/dev/null`
  assert_jq "$instr" '.state == "loaded" and .limitBytes == 24000 and .sizeBytes == '"${big_bytes}" "status.worker.instructions reports the size and the engine limit" || return 1

  # 2. A run splits the global instructions under its antigravity home
  #    without losing a byte: the parts reassemble the complete copy, every
  #    file stays under the limit, and AGENTS.md carries the split note.
  local jobobj
  jobobj="apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${ag}
  project: ${ag}
  model: mock/mock-model
  description: SLOW60
"
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$jobobj" >/dev/null; then
    return 1
  fi
  local state_root
  state_root=`kctl -n "$STRESS_NS" exec "deploy/${ag}-server" -c kubeadp-agent -- sh -c 'echo $AGENT_RUN_STATE_ROOT' 2>/dev/null`
  assert_ne "" "$state_root" "the agent state root is known" || return 1
  local jobid agy
  _i01_jobid_set() { [[ -n `kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.jobId}' 2>/dev/null` ]]; }
  if ! poll_until 60 2 "the worker job id is recorded" _i01_jobid_set; then
    fail_case "status.jobId recorded" "" "$job"
    return 1
  fi
  jobid=`kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.jobId}'`
  # The home of the run: the instructions are there before the engine starts.
  _i01_agy_home() {
    kctl -n "$STRESS_NS" exec "deploy/${ag}-server" -c kubeadp-agent -- sh -c \
      "ls -d ${state_root}/job-data/${jobid}/home/.gemini 2>/dev/null" 2>/dev/null | sed 's|/.gemini$||'
  }
  _i01_home_ready() { [[ -n "`_i01_agy_home`" ]]; }
  if ! poll_until 60 2 "the run antigravity home exists" _i01_home_ready; then
    fail_case "run antigravity home" "no home of ${jobid}" "$job"
    return 1
  fi
  agy=`_i01_agy_home`

  local full="${agy}/.gemini/kubeadp-global-full.md"
  local agents_md="${agy}/.gemini/config/AGENTS.md"
  _i01_full_size() { kctl -n "$STRESS_NS" exec "deploy/${ag}-server" -c kubeadp-agent -- sh -c "stat -c %s ${full} 2>/dev/null || echo missing" 2>/dev/null; }
  _i01_full_there() { local s; s=`_i01_full_size`; [[ -n "$s" && "$s" != "missing" ]]; }
  if ! poll_until 30 2 "the complete global instructions are written" _i01_full_there; then
    fail_case "complete global copy at kubeadp-global-full.md" "size=`_i01_full_size`" "$job"
    return 1
  fi
  local full_size
  full_size=`_i01_full_size`
  if [[ "$full_size" -le 24000 ]]; then
    fail_case "the complete copy exceeds the engine limit" "size=${full_size}" "$job"
    return 1
  fi
  local parts
  parts=`kctl -n "$STRESS_NS" exec "deploy/${ag}-server" -c kubeadp-agent -- sh -c \
    'total=0; n=0; for f in '"${agy}"'/.gemini/config/rules/kubeadp-global-part-*.md; do [ -e "$f" ] || continue; s=$(stat -c %s "$f"); if [ "$s" -gt 24000 ]; then echo OVER:$s; fi; total=$((total+s-27)); n=$((n+1)); done; echo PARTS:$n SUM:$total' 2>/dev/null`
  assert_contains "$parts" "PARTS:2" "the oversized file is split into two parts" || return 1
  assert_contains "$parts" "SUM:${full_size}" "the parts reassemble the complete instructions without a lost byte" || return 1
  if grep -q "OVER:" <<<"$parts"; then
    fail_case "every part stays under the 24000-byte limit" "$parts" "$job"
    return 1
  fi
  local agents_size
  agents_size=`kctl -n "$STRESS_NS" exec "deploy/${ag}-server" -c kubeadp-agent -- sh -c "stat -c %s ${agents_md}" 2>/dev/null`
  [[ "$agents_size" -le 24000 ]] || { fail_case "AGENTS.md stays under the limit" "size=${agents_size}" "$job"; return 1; }
  kctl -n "$STRESS_NS" exec "deploy/${ag}-server" -c kubeadp-agent -- sh -c "grep -q \"exceed Antigravity's 24000-byte per-file limit\" ${agents_md}" 2>/dev/null \
    || { fail_case "AGENTS.md carries the split note" `kctl -n "$STRESS_NS" exec "deploy/${ag}-server" -c kubeadp-agent -- sh -c "cat ${agents_md}" 2>/dev/null | head -c 300` "$job"; return 1; }

  # 3. A file below the limit loads without a split: the condition is
  #    Loaded again and the run home has the content in AGENTS.md and no
  #    part files or complete copy.
  printf '%s' "$small_file_content" | _i01_instructions || return 1
  kctl -n "$STRESS_NS" delete jobs.kubeadp.io "$job" --wait=false >/dev/null || return 1
  _i01_job_gone() { ! kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" >/dev/null 2>&1; }
  if ! poll_until 60 2 "the first job is deleted" _i01_job_gone; then
    fail_case "first job deleted" "" "$job"
    return 1
  fi
  _i01_loaded() { [[ "`_i01_cond_reason`" == "Loaded" ]]; }
  if ! poll_until 120 3 "the InstructionsLoaded condition reports Loaded" _i01_loaded; then
    fail_case "InstructionsLoaded reason Loaded" "reason=`_i01_cond_reason`" "$ag"
    return 1
  fi
  instr=`kctl -n "$STRESS_NS" get agents.kubeadp.io "$ag" -o jsonpath='{.status.worker.instructions}' 2>/dev/null`
  assert_jq "$instr" ".state == \"loaded\" and .sizeBytes == ${small_bytes} and .limitBytes == 24000" "status.worker.instructions reports the small file" || return 1

  if ! kctl -n "$STRESS_NS" apply -f - <<<"$jobobj" >/dev/null; then
    return 1
  fi
  _i01_jobid_set2() { [[ -n `kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.jobId}' 2>/dev/null` ]]; }
  poll_until 60 2 "the worker job id is recorded (second run)" _i01_jobid_set2 || return 1
  jobid=`kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.jobId}'`
  _i01_home_ready2() { [[ -n "`_i01_agy_home`" ]]; }
  if ! poll_until 60 2 "the second run antigravity home exists" _i01_home_ready2; then
    fail_case "second run antigravity home" "" "$job"
    return 1
  fi
  agy=`_i01_agy_home`
  kctl -n "$STRESS_NS" exec "deploy/${ag}-server" -c kubeadp-agent -- sh -c \
    "test ! -e ${agy}/.gemini/kubeadp-global-full.md && test -z \"\$(ls ${agy}/.gemini/config/rules/kubeadp-global-part-*.md 2>/dev/null)\" && grep -q 'small rule one' ${agy}/.gemini/config/AGENTS.md" 2>/dev/null \
    || { fail_case "below-limit load has no split and the content in AGENTS.md" `kctl -n "$STRESS_NS" exec "deploy/${ag}-server" -c kubeadp-agent -- sh -c "ls -la ${agy}/.gemini/config ${agy}/.gemini 2>&1 | head -n 12" 2>/dev/null` "$job"; return 1; }
  return 0
}
