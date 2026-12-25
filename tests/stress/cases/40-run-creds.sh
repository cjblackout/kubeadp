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
  description: "First attempt with project credentials"
EOF
  wait_job_phase "stress-rc-retry" "Completed" 180 || return 1
  kctl -n "$STRESS_NS" annotate jobs.kubeadp.io stress-rc-retry kubeadp.io/retry=rc1 --overwrite >/dev/null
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

# Per-run credential directory is removed after the Job finishes.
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
  description: "Check cleanup after completion"
EOF
  wait_job_phase "stress-rc-clean" "Completed" 180 || return 1
  local jid pod
  jid="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-rc-clean -o jsonpath='{.status.jobId}' 2>/dev/null || true)"
  pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-rc-agent" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  if [[ -n "$jid" && -n "$pod" ]]; then
    if kctl -n "$STRESS_NS" exec "$pod" -- sh -c "test -d '/run/kubeadp-agent/jobs/${jid}/creds'" 2>/dev/null; then
      fail_case "creds dir after end" "present" "removed"
      return 1
    fi
  fi
}
