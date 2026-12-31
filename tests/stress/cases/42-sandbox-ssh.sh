#!/usr/bin/env bash
# Area: Sandbox ssh client configuration. A sandboxed run maps its own user 1:1,
# so the root-owned files of /etc/ssh appear owned by an unknown user and
# OpenSSH refuses them ("Bad owner or permissions"). The sandbox therefore
# shows the run a read-only copy owned by the run itself: ssh -G must accept
# the mounted configuration, the copy must be owned by the run with the
# expected modes, must not be writable, must not contain key or sshd files,
# and a changed mount must appear at the next start.
#
# This file uses backticks instead of the dollar-paren form for command
# substitution: the file is carried to the gate as a CI patch parameter, and
# the pipeline interprets the dollar-paren form in that parameter as a
# variable reference.

# Every case has its own Agent and ConfigMap (same name) and stands alone.
SSH_WORKER="stress-ssh"
SSH_WORKER_NEW="stress-ssh-new"
SSH_ORCH="stress-ssh-oc"

# One-line probe for a run: the run's uid (U), ssh -G acceptance (SSH-yes /
# SSH-no) with the effective AddressFamily from the mounted snippet, the owner
# and mode of the visible configuration (CFG, CFGD), a write attempt into it
# (WCFGD) and the visible snippets (LS). The probe carries no double quotes and
# no backslash: for the session case it also travels inside a JSON message. No
# result appears in the text of the probe itself, which the log shows too.
_ssh_probe() {
  cat <<'EOF'
U=`id -u`; echo U:$U; echo SSH-`ssh -G probe-host >/dev/null 2>&1 && echo yes || echo no`; echo AF:`ssh -G probe-host 2>/dev/null | grep -x 'addressfamily inet.*' | head -n1`:; echo CFG:`stat -c '%u-%a' /etc/ssh/ssh_config 2>/dev/null || echo ERR`; echo CFGD:`stat -c '%u-%a' /etc/ssh/ssh_config.d 2>/dev/null || echo ERR`; echo WCFGD:`( : > /etc/ssh/ssh_config.d/probe-w ) 2>/dev/null && echo yes || echo deny`; echo LS:`ls /etc/ssh/ssh_config.d 2>/dev/null | paste -sd,`:
EOF
}

# Assert the markers of the probe output in a text body. $1 = body, $2 = label.
# A sandbox that maps only the user of the run shows a copy owned by the run.
# One that keeps the users of the pod shows the original, owned by root, which
# ssh accepts as it is.
_ssh_assert_probe() {
  local body="$1" label="$2" u
  assert_contains "$body" "SSH-yes" "${label}: ssh accepts the system configuration" || return 1
  assert_contains "$body" "WCFGD:deny" "${label}: the run cannot write into the configuration" || return 1
  assert_contains "$body" "LS:hydra.conf" "${label}: the mounted snippet is visible" || return 1
  if grep -q "CFG:0-644" <<<"$body"; then
    log_info "${label}: this sandbox keeps the users of the pod; the original configuration is visible"
    return 0
  fi
  u=`grep -oE 'U:[0-9]+' <<<"$body" | head -n1 | cut -d: -f2`
  assert_ne "" "$u" "${label}: the run reports its uid" || return 1
  assert_eq "CFG:${u}-644" "`grep -oE 'CFG:[0-9]+-[0-9]+' <<<"$body" | head -n1`" "${label}: the ssh_config copy is owned by the run with mode 644" || return 1
  assert_eq "CFGD:${u}-755" "`grep -oE 'CFGD:[0-9]+-[0-9]+' <<<"$body" | head -n1`" "${label}: the ssh_config.d copy is owned by the run with mode 755" || return 1
  assert_contains "$body" "LS:hydra.conf:" "${label}: no key or sshd file reaches the run" || return 1
}

# $1 = ConfigMap, $2 = AddressFamily of the snippet.
_ssh_apply_mount() {
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: ConfigMap
metadata:
  name: $1
  namespace: ${STRESS_NS}
data:
  hydra.conf: |
    AddressFamily $2
  id_ed25519_key: |
    decoy private key, must never be copied
  ssh_host_ed25519_key.pub: |
    decoy host key, must never be copied
  sshd_config: |
    decoy daemon configuration, must never be copied
EOF
}

_ssh_agent_manifest() {
  local name="$1" hosts="$2" project="$3"
  cat <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${name}
  namespace: ${STRESS_NS}
spec:
  hosts: [${hosts}]
  projects:
  - name: ${project}
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  config: `mock_config`
  podSpec:
    resources:
      requests:
        cpu: ${STRESS_POD_CPU_REQUEST}
        memory: ${STRESS_POD_MEMORY_REQUEST}
      limits:
        cpu: ${STRESS_POD_CPU_LIMIT}
        memory: ${STRESS_POD_MEMORY_LIMIT}
    extraVolumes:
    - name: ssh-conf
      configMap:
        name: ${name}
        defaultMode: 0755
    extraVolumeMounts:
    - name: ssh-conf
      mountPath: /etc/ssh/ssh_config.d
      readOnly: true
EOF
}

# Runs the probe as job $1 on Agent $2 of Project $3 and leaves the log in REST_BODY.
_ssh_probe_job() {
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: $1
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: $2
  project: $3
  model: mock/mock-model
  description: |
    RUN: `_ssh_probe`
EOF
  wait_job_phase "$1" "Completed" 300 || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/$1/job-log"
  assert_http_status "200" "GET $1 job-log"
}

# A job on a worker agent with the mounted ssh configuration: ssh -G accepts
# the mounted snippet, the copy is owned by the run with mode 644/755, is
# read-only for the run, and no key or sshd file of the mount is exposed.
case_sandbox_ssh_01_job_sees_user_owned_copy() {
  ensure_team "stress-agents"
  ensure_project "stress-ssh"
  cleanup_init
  trap cleanup_run RETURN
  local job="stress-job-ssh"
  cleanup_k8s configmap "$SSH_WORKER" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$SSH_WORKER" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  _ssh_apply_mount "$SSH_WORKER" inet6
  _ssh_agent_manifest "$SSH_WORKER" jobs "stress-ssh" | kctl -n "$STRESS_NS" apply -f - >/dev/null
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  wait_agent_ready "$SSH_WORKER" 180 || return 1
  _ssh_probe_job "$job" "$SSH_WORKER" "stress-ssh" || return 1
  assert_contains "$REST_BODY" "AF:addressfamily inet6:" "the mounted directive is effective for ssh -G" || return 1
  _ssh_assert_probe "$REST_BODY" "$job" || return 1
}

# A changed mount content appears at the next start: the first job sees
# AddressFamily inet6; after the ConfigMap update the next job on the same pod
# sees the new directive and not the old one.
case_sandbox_ssh_02_new_mount_content_appears_at_next_start() {
  ensure_team "stress-agents"
  ensure_project "stress-ssh-new"
  cleanup_init
  trap cleanup_run RETURN
  local job1="stress-job-ssh-old" job2="stress-job-ssh-new"
  cleanup_k8s configmap "$SSH_WORKER_NEW" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$SSH_WORKER_NEW" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "$job1" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "$job2" "$STRESS_NS"
  _ssh_apply_mount "$SSH_WORKER_NEW" inet6
  _ssh_agent_manifest "$SSH_WORKER_NEW" jobs "stress-ssh-new" | kctl -n "$STRESS_NS" apply -f - >/dev/null
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  wait_agent_ready "$SSH_WORKER_NEW" 180 || return 1
  _ssh_probe_job "$job1" "$SSH_WORKER_NEW" "stress-ssh-new" || return 1
  assert_contains "$REST_BODY" "AF:addressfamily inet6:" "the first start copies the old mount content" || return 1

  _ssh_apply_mount "$SSH_WORKER_NEW" inet
  _pod_has_new_content() {
    kctl -n "$STRESS_NS" exec "deploy/${SSH_WORKER_NEW}-server" -c kubeadp-agent -- \
      grep -qx 'AddressFamily inet' /etc/ssh/ssh_config.d/hydra.conf >/dev/null 2>&1
  }
  poll_until 180 5 "the mounted snippet carries the new content" _pod_has_new_content || return 1
  _ssh_probe_job "$job2" "$SSH_WORKER_NEW" "stress-ssh-new" || return 1
  assert_contains "$REST_BODY" "AF:addressfamily inet:" "the next start copies the new mount content" || return 1
  if grep -q "AF:addressfamily inet6:" <<<"$REST_BODY"; then
    fail_case "the next start drops the old content" "the old value is still present" "$job2"
    return 1
  fi
  _ssh_assert_probe "$REST_BODY" "$job2" || return 1
}

# The same in a session: an orchestrator agent with the mounted
# configuration, a session runs the probe into a file of the session folder,
# and the file carries the expected markers.
case_sandbox_ssh_03_session_sees_user_owned_copy() {
  ensure_team "stress-agents"
  ensure_project "stress-ssh-oc"
  cleanup_init
  trap cleanup_run RETURN
  local sess="stress-sess-ssh"
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$SSH_ORCH" "$STRESS_NS"
  cleanup_k8s configmap "$SSH_ORCH" "$STRESS_NS"
  _ssh_apply_mount "$SSH_ORCH" inet6
  local manifest
  manifest=`_ssh_agent_manifest "$SSH_ORCH" sessions "stress-ssh-oc"`
  manifest="${manifest}
    extraEnv:
    - name: OPENAI_API_KEY
      value: \"mock-key\"
    - name: OPENAI_BASE_URL
      value: \"http://mock-llm.${STRESS_NS}.svc.cluster.local:8000/v1\""
  printf '%s\n' "$manifest" | kctl -n "$STRESS_NS" apply -f - >/dev/null
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${SSH_ORCH}
  project: stress-ssh-oc
  model: mock/mock-model
EOF
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  wait_agent_ready "$SSH_ORCH" 180 || return 1
  if ! wait_session_running "$sess" 120; then
    fail_case "session ${sess} reached Running" "(timed out)" "session did not start"
    return 1
  fi
  # The probe runs in the session folder and writes its markers to a file
  # there (the message text may carry no double quotes, so the probe body of
  # _ssh_probe is wrapped, not re-quoted).
  local body probe
  body=`_ssh_probe`
  probe="{ ${body}; echo PROBEOF; } > ssh-probe.txt 2>&1"
  # 503 means that the engine still starts: a client sends the message again.
  _ssh_send_probe() {
    rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions/${sess}/message" "{\"text\":\"RUN: ${probe}\"}"
    [[ "$REST_STATUS" != "503" ]]
  }
  poll_until 120 5 "the engine of the session takes messages" _ssh_send_probe || return 1
  assert_http_in "200 202" "session message accepted" || return 1
  _session_probe_done() {
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agentsessions/${sess}/cat?path=ssh-probe.txt"
    [[ "$REST_STATUS" == "200" ]] && grep -q "PROBEOF" <<<"$REST_BODY"
  }
  if ! poll_until 180 5 "the session probe finished" _session_probe_done; then
    fail_case "session probe finished" "(timed out)" "$sess"
    return 1
  fi
  assert_contains "$REST_BODY" "AF:addressfamily inet6:" "session: the mounted directive is effective for ssh -G" || return 1
  _ssh_assert_probe "$REST_BODY" "$sess" || return 1
}
