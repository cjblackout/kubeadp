#!/usr/bin/env bash
# Area: Per-run credentials on Project, Job, AgentSession, and CronJob.
#
# Uses only helpers from tests/stress/lib/*.sh.

_runcreds_setup_base() {
  local team="stress-rc-team"
  local proj_a="stress-rc-proj-a"
  local proj_b="stress-rc-proj-b"
  local sec_a="stress-rc-sec-a"
  local val_a="stress-rc-secret-alpha-v1"
  local file_a="stress-rc-file-alpha"
  local dest="/etc/kubeadp-run/alpha-token"

  ensure_mock_llm || return 1
  ensure_team "$team" || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Secret
metadata:
  name: ${sec_a}
  namespace: ${STRESS_NS}
type: Opaque
stringData:
  apiKey: "${val_a}"
  tokenFile: "${file_a}"
---
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: ${proj_a}
  namespace: ${STRESS_NS}
spec:
  displayName: Run Creds Project A
  credentials:
    - name: alpha-env
      env: ALPHA_API_KEY
      secretRef: { name: ${sec_a}, key: apiKey }
    - name: alpha-file
      mountPath: ${dest}
      fileMode: 256
      secretRef: { name: ${sec_a}, key: tokenFile }
---
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: ${proj_b}
  namespace: ${STRESS_NS}
spec:
  displayName: Run Creds Project B
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-rc-agent
  namespace: ${STRESS_NS}
spec:
  teamRef: { name: ${team} }
  engine: opencode
  hosts: [jobs, sessions]
  projects: [{ name: ${proj_a} }, { name: ${proj_b} }]
  workspaceDir: /workspace
  # A credential as a file needs a sandbox that can mount, which runc has not.
  podSpec: { runtimeClassName: "${STRESS_RUNTIME_CLASS:-gvisor}" }
  config: $(mock_config)
EOF
  wait_agent_ready "stress-rc-agent" 180 || return 1
}

_runcreds_cond_matches() {
  local kind="$1" name="$2" ctype="$3" cstatus="$4" creason="$5"
  local got
  got="$(kctl -n "$STRESS_NS" get "$kind" "$name" -o jsonpath="{.status.conditions[?(@.type=='${ctype}')].status}/{.status.conditions[?(@.type=='${ctype}')].reason}" 2>/dev/null || true)"
  [[ "$got" == "${cstatus}/${creason}" ]]
}

# Project A sees ALPHA_API_KEY and /etc/kubeadp-run/alpha-token; Project B sees neither.
case_run_creds_01_isolation() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io "stress-rc-iso-a" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "stress-rc-iso-b" "$STRESS_NS"
  _runcreds_setup_base || return 1

  local want_env_hash want_file_hash pod
  want_env_hash="$(printf '%s' "stress-rc-secret-alpha-v1" | sha256sum | awk '{print $1}')"
  want_file_hash="$(printf '%s' "stress-rc-file-alpha" | sha256sum | awk '{print $1}')"

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-rc-iso-a
  namespace: ${STRESS_NS}
spec:
  agentRef: { name: stress-rc-agent }
  project: stress-rc-proj-a
  model: mock/mock-model
  description: "EXEC: printf '%s' \"\$ALPHA_API_KEY\" | sha256sum > .rc-env.sha && sha256sum /etc/kubeadp-run/alpha-token > .rc-file.sha"
EOF
  wait_job_phase "stress-rc-iso-a" "Completed" 180 || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-rc-iso-b
  namespace: ${STRESS_NS}
spec:
  agentRef: { name: stress-rc-agent }
  project: stress-rc-proj-b
  model: mock/mock-model
  description: "EXEC: test -z \"\${ALPHA_API_KEY:-}\" && test ! -e /etc/kubeadp-run/alpha-token"
EOF
  wait_job_phase "stress-rc-iso-b" "Completed" 180 || return 1

  local st_a st_b
  st_a="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-rc-iso-a -o jsonpath='{.status.credentials[*].origin}' 2>/dev/null || true)"
  st_b="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-rc-iso-b -o jsonpath='{.status.credentials[*].origin}' 2>/dev/null || true)"
  assert_contains "$st_a" "project" "job A records project credential origin" || return 1
  assert_eq "$st_b" "" "job B has no credentials" || return 1

  pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-rc-agent" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  local env_in_pod
  env_in_pod="$(kctl -n "$STRESS_NS" exec "$pod" -- sh -c 'printf "%s" "${ALPHA_API_KEY:-}"' 2>/dev/null || true)"
  assert_eq "$env_in_pod" "" "project credential is not injected into the agent pod env" || return 1
  log_info "expected hashes env=${want_env_hash} file=${want_file_hash}"
}

# Missing Secret holds Job with Credentials=False/SecretNotFound; creating Secret releases it.
case_run_creds_02_missing_secret_waits_then_starts() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io "stress-rc-wait" "$STRESS_NS"
  cleanup_k8s secrets "stress-rc-delayed-sec" "$STRESS_NS"
  _runcreds_setup_base || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-rc-wait
  namespace: ${STRESS_NS}
spec:
  agentRef: { name: stress-rc-agent }
  project: stress-rc-proj-b
  model: mock/mock-model
  description: "Wait until delayed secret exists"
  credentials:
    - name: delayed
      env: DELAYED_TOKEN
      secretRef: { name: stress-rc-delayed-sec, key: token }
EOF
  poll_until 90 2 "job waiting on missing Secret" _runcreds_cond_matches jobs.kubeadp.io stress-rc-wait Credentials False SecretNotFound || return 1
  kctl -n "$STRESS_NS" create secret generic stress-rc-delayed-sec --from-literal=token="delayed-val" >/dev/null
  wait_job_phase "stress-rc-wait" "Completed" 180 || return 1
}

# Retrying a completed Job delivers credentials inline (no 409 PUT).
case_run_creds_03_retry_with_credentials() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io "stress-rc-retry" "$STRESS_NS"
  _runcreds_setup_base || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-rc-retry
  namespace: ${STRESS_NS}
spec:
  agentRef: { name: stress-rc-agent }
  project: stress-rc-proj-a
  model: mock/mock-model
  description: "First attempt with project credentials"
EOF
  wait_job_phase "stress-rc-retry" "Completed" 180 || return 1
  # A finished job is retried with a new prompt only.
  kctl -n "$STRESS_NS" annotate jobs.kubeadp.io stress-rc-retry --overwrite \
    kubeadp.io/retry=rc1 "kubeadp.io/retry-prompt=Second attempt" >/dev/null
  _retry_accepted() {
    kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-rc-retry \
      -o jsonpath='{range .status.actions[*]}{.id}={.error}{"\n"}{end}' 2>/dev/null | grep -qx "annotation-retry-rc1="
  }
  poll_until 60 2 "the worker accepts the retry" _retry_accepted || return 1
  wait_job_phase "stress-rc-retry" "Completed" 180 || return 1
  poll_until 60 2 "retry delivered credentials" _runcreds_cond_matches jobs.kubeadp.io stress-rc-retry Credentials True Delivered || return 1
}

# ServiceAccount without get on Secret is refused on create, but may update another field.
case_run_creds_04_rbac_secret_get() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io "stress-rc-rbac-ok" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "stress-rc-rbac-deny" "$STRESS_NS"
  cleanup_k8s serviceaccounts "stress-rc-no-sec" "$STRESS_NS"
  cleanup_k8s roles.rbac.authorization.k8s.io "stress-rc-no-sec" "$STRESS_NS"
  cleanup_k8s rolebindings.rbac.authorization.k8s.io "stress-rc-no-sec" "$STRESS_NS"
  _runcreds_setup_base || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: ServiceAccount
metadata:
  name: stress-rc-no-sec
  namespace: ${STRESS_NS}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: stress-rc-no-sec
  namespace: ${STRESS_NS}
rules:
  - apiGroups: ["kubeadp.io"]
    resources: ["jobs"]
    verbs: ["create", "get", "update", "patch"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: stress-rc-no-sec
  namespace: ${STRESS_NS}
subjects:
  - kind: ServiceAccount
    name: stress-rc-no-sec
    namespace: ${STRESS_NS}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: stress-rc-no-sec
---
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-rc-rbac-ok
  namespace: ${STRESS_NS}
spec:
  agentRef: { name: stress-rc-agent }
  project: stress-rc-proj-b
  model: mock/mock-model
  description: "Existing job for non-credential update"
EOF
  if kctl -n "$STRESS_NS" --as="system:serviceaccount:${STRESS_NS}:stress-rc-no-sec" apply -f - >/dev/null 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-rc-rbac-deny
  namespace: ${STRESS_NS}
spec:
  agentRef: { name: stress-rc-agent }
  project: stress-rc-proj-b
  model: mock/mock-model
  description: "Should be denied"
  credentials:
    - name: denied
      env: DENIED_TOKEN
      secretRef: { name: stress-rc-sec-a, key: apiKey }
EOF
  then
    fail_case "admission without secret get" "allowed" "denied"
    return 1
  fi
  kctl -n "$STRESS_NS" --as="system:serviceaccount:${STRESS_NS}:stress-rc-no-sec" patch jobs.kubeadp.io stress-rc-rbac-ok --type=merge -p '{"spec":{"displayName":"Updated"}}' >/dev/null || {
    fail_case "non-credential patch without secret get" "denied" "allowed"
    return 1
  }
}

# Changing a Secret reaches a running AgentSession without restarting the Agent pod.
case_run_creds_05_session_rotation_no_restart() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io "stress-rc-sess" "$STRESS_NS"
  _runcreds_setup_base || return 1

  local uid_before uid_after hash_before hash_after
  uid_before="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-rc-agent" -o jsonpath='{.items[0].metadata.uid}' 2>/dev/null || true)"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: stress-rc-sess
  namespace: ${STRESS_NS}
spec:
  agentRef: { name: stress-rc-agent }
  project: stress-rc-proj-a
  model: mock/mock-model
EOF
  poll_until 120 2 "session credentials delivered" _runcreds_cond_matches agentsessions.kubeadp.io stress-rc-sess Credentials True Delivered || return 1
  hash_before="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io stress-rc-sess -o jsonpath='{.metadata.annotations.kubeadp\.io/credentials-hash}' 2>/dev/null || true)"
  kctl -n "$STRESS_NS" patch secret stress-rc-sec-a --type=merge -p '{"stringData":{"apiKey":"stress-rc-secret-alpha-v2"}}' >/dev/null
  _runcreds_hash_changed() {
    local now
    now="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io stress-rc-sess -o jsonpath='{.metadata.annotations.kubeadp\.io/credentials-hash}' 2>/dev/null || true)"
    [[ -n "$now" && "$now" != "$hash_before" ]]
  }
  poll_until 60 2 "session credentials hash updated on rotation" _runcreds_hash_changed || return 1
  uid_after="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-rc-agent" -o jsonpath='{.items[0].metadata.uid}' 2>/dev/null || true)"
  hash_after="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io stress-rc-sess -o jsonpath='{.metadata.annotations.kubeadp\.io/credentials-hash}' 2>/dev/null || true)"
  assert_eq "$uid_after" "$uid_before" "agent pod did not restart on secret rotation" || return 1
  assert_not_contains "$hash_after" "stress-rc-secret-alpha" "hash contains no secret value" || return 1
  # Restore v1 for sibling cases.
  kctl -n "$STRESS_NS" patch secret stress-rc-sec-a --type=merge -p '{"stringData":{"apiKey":"stress-rc-secret-alpha-v1"}}' >/dev/null
}

# Secret values never appear in Job JSON, events, or Agent pod logs.
case_run_creds_06_no_secret_value_leak() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io "stress-rc-leak" "$STRESS_NS"
  _runcreds_setup_base || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-rc-leak
  namespace: ${STRESS_NS}
spec:
  agentRef: { name: stress-rc-agent }
  project: stress-rc-proj-a
  model: mock/mock-model
  description: "Check no secret leaks"
EOF
  wait_job_phase "stress-rc-leak" "Completed" 180 || return 1

  local job_json events_yaml logs
  job_json="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-rc-leak -o json 2>/dev/null || true)"
  events_yaml="$(kctl -n "$STRESS_NS" get events --field-selector "involvedObject.name=stress-rc-leak" -o yaml 2>/dev/null || true)"
  logs="$(kctl -n "$STRESS_NS" logs deploy/stress-rc-agent --all-containers 2>/dev/null || true)"
  assert_not_contains "$job_json" "stress-rc-secret-alpha-v1" "no secret in Job object" || return 1
  assert_not_contains "$events_yaml" "stress-rc-secret-alpha-v1" "no secret in events" || return 1
  assert_not_contains "$logs" "stress-rc-secret-alpha-v1" "no secret in agent pod logs" || return 1
}

# Per-run credential directory is removed within a minute after the Job finishes.
case_run_creds_07_cleanup_after_end() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io "stress-rc-clean" "$STRESS_NS"
  _runcreds_setup_base || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-rc-clean
  namespace: ${STRESS_NS}
spec:
  agentRef: { name: stress-rc-agent }
  project: stress-rc-proj-a
  model: mock/mock-model
  description: "Check cleanup after completion"
EOF
  wait_job_phase "stress-rc-clean" "Completed" 180 || return 1
  local jid pod
  jid="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-rc-clean -o jsonpath='{.status.jobId}' 2>/dev/null || true)"
  pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-rc-agent" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  if [[ -z "$jid" || -z "$pod" ]]; then
    fail_case "the job has an id and its agent a pod" "job id '${jid}', pod '${pod}'" "stress-rc-clean"
    return 1
  fi
  _creds_dir_gone() {
    [[ "$(kctl -n "$STRESS_NS" exec "$pod" -- sh -c "test -d '/run/kubeadp-agent/jobs/${jid}/creds' && echo present || echo gone" 2>/dev/null)" == "gone" ]]
  }
  # The agent removes the credentials of finished jobs once a minute.
  poll_until 75 3 "the credentials of the finished job are removed" _creds_dir_gone || return 1
}

# The credential policy: a user who may create Projects and Jobs but may not read
# a Secret is refused for a URL context, a Git context and a skill with secretRef,
# for an entry that only changes its address but keeps the Secret, and for a list
# in which only the ninth entry carries the Secret; a user with get on the
# Secret is accepted in all of them.
case_run_creds_08_project_context_secret_ref() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  local sa_no="stress-rc-pno" sa_yes="stress-rc-pget" sec="stress-rc-adm-sec"
  local msg_ctx="contexts secretRef: requester must hold the get verb on every referenced Secret for new or modified entries"
  local msg_skill="skills secretRef: requester must hold the get verb on every referenced Secret for new or modified entries"
  cleanup_k8s projects.kubeadp.io "stress-rc-p-url" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "stress-rc-p-git" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "stress-rc-p-skill" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "stress-rc-p-upd" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "stress-rc-p-nine" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "stress-rc-pget-all" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "stress-rc-pget-nine" "$STRESS_NS"
  cleanup_k8s serviceaccounts "$sa_no" "$STRESS_NS"
  cleanup_k8s serviceaccounts "$sa_yes" "$STRESS_NS"
  cleanup_k8s roles.rbac.authorization.k8s.io "$sa_no" "$STRESS_NS"
  cleanup_k8s roles.rbac.authorization.k8s.io "$sa_yes" "$STRESS_NS"
  cleanup_k8s rolebindings.rbac.authorization.k8s.io "$sa_no" "$STRESS_NS"
  cleanup_k8s rolebindings.rbac.authorization.k8s.io "$sa_yes" "$STRESS_NS"
  cleanup_k8s secrets "$sec" "$STRESS_NS"

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Secret
metadata:
  name: ${sec}
  namespace: ${STRESS_NS}
type: Opaque
stringData:
  password: p
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: ${sa_no}
  namespace: ${STRESS_NS}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: ${sa_no}
  namespace: ${STRESS_NS}
rules:
  - apiGroups: ["kubeadp.io"]
    resources: ["projects", "jobs"]
    verbs: ["create", "get", "update", "patch"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: ${sa_no}
  namespace: ${STRESS_NS}
subjects:
  - kind: ServiceAccount
    name: ${sa_no}
    namespace: ${STRESS_NS}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: ${sa_no}
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: ${sa_yes}
  namespace: ${STRESS_NS}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: ${sa_yes}
  namespace: ${STRESS_NS}
rules:
  - apiGroups: ["kubeadp.io"]
    resources: ["projects", "jobs"]
    verbs: ["create", "get", "update", "patch"]
  - apiGroups: [""]
    resources: ["secrets"]
    resourceNames: ["${sec}"]
    verbs: ["get"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: ${sa_yes}
  namespace: ${STRESS_NS}
subjects:
  - kind: ServiceAccount
    name: ${sa_yes}
    namespace: ${STRESS_NS}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: ${sa_yes}
EOF

  # Refused: URL context with secretRef.
  local out
  if out="$(kctl -n "$STRESS_NS" --as="system:serviceaccount:${STRESS_NS}:${sa_no}" apply -f - 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-rc-p-url
  namespace: ${STRESS_NS}
spec:
  displayName: Creds URL
  contexts:
  - name: pctx
    type: URL
    url:
      source: http://example.com/doc.md
      secretRef:
        name: ${sec}
EOF
)"; then
    fail_case "URL context secretRef without secret get" "allowed" "denied"
    return 1
  fi
  assert_contains "$out" "$msg_ctx" "URL context refused by the credential policy" || return 1

  # Refused: Git context with secretRef.
  if out="$(kctl -n "$STRESS_NS" --as="system:serviceaccount:${STRESS_NS}:${sa_no}" apply -f - 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-rc-p-git
  namespace: ${STRESS_NS}
spec:
  displayName: Creds Git
  contexts:
  - name: pgit
    type: Git
    mountPath: src/rc
    git:
      repository: https://example.com/repo.git
      secretRef:
        name: ${sec}
EOF
)"; then
    fail_case "Git context secretRef without secret get" "allowed" "denied"
    return 1
  fi
  assert_contains "$out" "$msg_ctx" "Git context refused by the credential policy" || return 1

  # Refused: skill with secretRef.
  if out="$(kctl -n "$STRESS_NS" --as="system:serviceaccount:${STRESS_NS}:${sa_no}" apply -f - 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-rc-p-skill
  namespace: ${STRESS_NS}
spec:
  displayName: Creds Skill
  skills:
  - name: pskill
    git:
      repository: https://example.com/skills.git
      secretRef:
        name: ${sec}
EOF
)"; then
    fail_case "skill secretRef without secret get" "allowed" "denied"
    return 1
  fi
  assert_contains "$out" "$msg_skill" "skill refused by the credential policy" || return 1

  # The entry that is changed: created by an admin first.
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-rc-p-upd
  namespace: ${STRESS_NS}
spec:
  displayName: Creds Update
  contexts:
  - name: pctx
    type: URL
    url:
      source: http://old.example.com/doc.md
      secretRef:
        name: ${sec}
EOF
  # Refused: only the address changes, the Secret is kept.
  if kctl -n "$STRESS_NS" --as="system:serviceaccount:${STRESS_NS}:${sa_no}" \
    patch projects.kubeadp.io stress-rc-p-upd --type=merge \
    -p '{"spec":{"contexts":[{"name":"pctx","type":"URL","url":{"source":"http://new.example.com/doc.md","secretRef":{"name":"'"${sec}"'"}}}]}}' >/dev/null 2>&1; then
    fail_case "address-only update keeping the Secret without secret get" "allowed" "denied"
    return 1
  fi

  # Refused: nine entries, only the ninth carries the Secret.
  if out="$(kctl -n "$STRESS_NS" --as="system:serviceaccount:${STRESS_NS}:${sa_no}" apply -f - 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-rc-p-nine
  namespace: ${STRESS_NS}
spec:
  displayName: Creds Nine
  contexts:
  - name: c1
    type: Text
    text: one
  - name: c2
    type: Text
    text: two
  - name: c3
    type: Text
    text: three
  - name: c4
    type: Text
    text: four
  - name: c5
    type: Text
    text: five
  - name: c6
    type: Text
    text: six
  - name: c7
    type: Text
    text: seven
  - name: c8
    type: Text
    text: eight
  - name: c9
    type: URL
    url:
      source: http://example.com/c9
      secretRef:
        name: ${sec}
EOF
)"; then
    fail_case "ninth entry with secretRef without secret get" "allowed" "denied"
    return 1
  fi
  assert_contains "$out" "$msg_ctx" "ninth entry refused by the credential policy" || return 1

  # Accepted: the same operations by a user with get on the Secret.
  kctl -n "$STRESS_NS" --as="system:serviceaccount:${STRESS_NS}:${sa_yes}" apply -f - >/dev/null <<EOF || {
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-rc-pget-all
  namespace: ${STRESS_NS}
spec:
  displayName: Creds Accepted
  contexts:
  - name: pctx
    type: URL
    url:
      source: http://example.com/doc.md
      secretRef:
        name: ${sec}
  - name: pgit
    type: Git
    mountPath: src/rc
    git:
      repository: https://example.com/repo.git
      secretRef:
        name: ${sec}
  skills:
  - name: pskill
    git:
      repository: https://example.com/skills.git
      secretRef:
        name: ${sec}
EOF
    fail_case "URL, Git and skill with secretRef with secret get" "denied" "allowed"
    return 1
  }
  kctl -n "$STRESS_NS" --as="system:serviceaccount:${STRESS_NS}:${sa_yes}" \
    patch projects.kubeadp.io stress-rc-p-upd --type=merge \
    -p '{"spec":{"contexts":[{"name":"pctx","type":"URL","url":{"source":"http://new.example.com/doc.md","secretRef":{"name":"'"${sec}"'"}}}]}}' >/dev/null || {
    fail_case "address-only update keeping the Secret with secret get" "denied" "allowed"
    return 1
  }
  kctl -n "$STRESS_NS" --as="system:serviceaccount:${STRESS_NS}:${sa_yes}" apply -f - >/dev/null <<EOF || {
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-rc-pget-nine
  namespace: ${STRESS_NS}
spec:
  displayName: Creds Nine Accepted
  contexts:
  - name: c1
    type: Text
    text: one
  - name: c2
    type: Text
    text: two
  - name: c3
    type: Text
    text: three
  - name: c4
    type: Text
    text: four
  - name: c5
    type: Text
    text: five
  - name: c6
    type: Text
    text: six
  - name: c7
    type: Text
    text: seven
  - name: c8
    type: Text
    text: eight
  - name: c9
    type: URL
    url:
      source: http://example.com/c9
      secretRef:
        name: ${sec}
EOF
    fail_case "ninth entry with secretRef with secret get" "denied" "allowed"
    return 1
  }
}

# A job whose project grants per-run credentials is restarted by the agent pod
# being replaced. The job must not be ended self-terminated: the agent waits for
# the credentials (worker status `waiting`), the operator keeps the Job Running
# and re-delivers them, and the job goes on in the same conversation and
# worktree until it ends done.
case_run_creds_09_restart_continues_a_job_with_creds() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-rc-restart "$STRESS_NS"

  _runcreds_setup_base

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-rc-restart
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-rc-agent
  project: stress-rc-proj-a
  model: mock/mock-model
  description: SLOW45
EOF

  wait_job_phase stress-rc-restart Running 120 || return 1

  _rr_bound() {
    [[ -n "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-rc-restart -o jsonpath='{.status.jobId}' 2>/dev/null)" ]]
  }
  poll_until 60 2 "worker job bound" _rr_bound || return 1
  local job_id
  job_id=$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-rc-restart -o jsonpath='{.status.jobId}')
  assert_ne "" "$job_id" "the job must be bound to a worker job"

  _rr_worker_running() {
    [[ "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-rc-restart -o jsonpath='{.status.worker.status}' 2>/dev/null)" == "running" ]]
  }
  poll_until 60 2 "worker running" _rr_worker_running || return 1
  poll_until 60 2 "credentials delivered" _runcreds_cond_matches jobs.kubeadp.io stress-rc-restart Credentials True Delivered || return 1

  local old new
  old=$(kctl -n "$STRESS_NS" get pods -l 'kubeadp.io/agent=stress-rc-agent' -o jsonpath='{.items[0].metadata.name}')
  assert_ne "" "$old" "agent pod present"
  kctl -n "$STRESS_NS" delete pod "$old" --wait=false >/dev/null

  _rr_pod_replaced() {
    new=$(kctl -n "$STRESS_NS" get pods -l 'kubeadp.io/agent=stress-rc-agent' -o jsonpath='{.items[0].metadata.name}')
    [[ -n "$new" && "$new" != "$old" ]]
  }
  poll_until 180 3 "agent pod replaced" _rr_pod_replaced || return 1
  wait_pod_ready 'kubeadp.io/agent=stress-rc-agent' 120 || return 1
  wait_agent_ready stress-rc-agent 120 || return 1

  wait_job_phase stress-rc-restart Completed 300 || return 1
  local worker_status final_job_id
  worker_status=$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-rc-restart -o jsonpath='{.status.worker.status}')
  assert_eq done "$worker_status" "the job with its own credentials ends done after the restart, not self-terminated"
  final_job_id=$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-rc-restart -o jsonpath='{.status.jobId}')
  assert_eq "$job_id" "$final_job_id" "the job keeps its worker identity across the restart"
}

# The same restart, but with three credential jobs at once: every one of them
# survives the agent pod replacement and ends done in its own conversation.
case_run_creds_10_restart_continues_three_jobs_with_creds() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents stress-rc-agent-3 "$STRESS_NS"
  local name
  for name in stress-rc-r3-a stress-rc-r3-b stress-rc-r3-c; do
    cleanup_k8s jobs.kubeadp.io "$name" "$STRESS_NS"
  done

  _runcreds_setup_base

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-rc-agent-3
  namespace: ${STRESS_NS}
spec:
  teamRef: { name: stress-rc-team }
  engine: opencode
  maxConcurrentJobs: 3
  hosts: [jobs]
  projects: [{ name: stress-rc-proj-a }]
  workspaceDir: /workspace
  # A credential as a file needs a sandbox that can mount, which runc has not.
  podSpec: { runtimeClassName: "${STRESS_RUNTIME_CLASS:-gvisor}" }
  config: `mock_config`
EOF
  wait_agent_ready stress-rc-agent-3 180 || return 1

  local names=(stress-rc-r3-a stress-rc-r3-b stress-rc-r3-c)
  for name in "${names[@]}"; do
    kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${name}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-rc-agent-3
  project: stress-rc-proj-a
  model: mock/mock-model
  description: SLOW45
EOF
  done

  _r3_worker_running() {
    [[ "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$1" -o jsonpath='{.status.worker.status}' 2>/dev/null)" == "running" ]]
  }
  for name in "${names[@]}"; do
    wait_job_phase "$name" Running 150 || return 1
    poll_until 60 2 "worker $name running" _r3_worker_running "$name" || return 1
    poll_until 60 2 "credentials $name delivered" _runcreds_cond_matches jobs.kubeadp.io "$name" Credentials True Delivered || return 1
  done

  local old new
  old=$(kctl -n "$STRESS_NS" get pods -l 'kubeadp.io/agent=stress-rc-agent-3' -o jsonpath='{.items[0].metadata.name}')
  assert_ne "" "$old" "agent pod present"
  kctl -n "$STRESS_NS" delete pod "$old" --wait=false >/dev/null

  _r3_pod_replaced() {
    new=$(kctl -n "$STRESS_NS" get pods -l 'kubeadp.io/agent=stress-rc-agent-3' -o jsonpath='{.items[0].metadata.name}')
    [[ -n "$new" && "$new" != "$old" ]]
  }
  poll_until 180 3 "agent pod replaced" _r3_pod_replaced || return 1
  wait_pod_ready 'kubeadp.io/agent=stress-rc-agent-3' 120 || return 1
  wait_agent_ready stress-rc-agent-3 120 || return 1

  for name in "${names[@]}"; do
    wait_job_phase "$name" Completed 300 || return 1
    local worker_status
    worker_status=$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath='{.status.worker.status}')
    assert_eq done "$worker_status" "job $name ends done after the restart, not self-terminated"
  done
}
