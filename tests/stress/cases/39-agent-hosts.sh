#!/usr/bin/env bash
# Stress suite: Agent spec.hosts (jobs, sessions, both, blocking removal,
# rejection messages, template default and override).

case_hosts_01_both_blocks_and_refusals() {
  ensure_project "hosts-proj" || return 1
  local team="hosts-team"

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
  name: hosts-tpl
spec:
  engine: opencode
  hosts: [sessions]
  workspaceDir: /workspace
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: hosts-both
spec:
  teamRef: { name: ${team} }
  projects: [{ name: hosts-proj }]
  hosts: [jobs, sessions]
  workspaceDir: /workspace
  config: $(mock_config)
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: hosts-jobs-only
spec:
  teamRef: { name: ${team} }
  projects: [{ name: hosts-proj }]
  hosts: [jobs]
  workspaceDir: /workspace
  config: $(mock_config)
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: hosts-sessions-only
spec:
  teamRef: { name: ${team} }
  projects: [{ name: hosts-proj }]
  hosts: [sessions]
  workspaceDir: /workspace
  config: $(mock_config)
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: hosts-inherit
spec:
  teamRef: { name: ${team} }
  templateRef: { name: hosts-tpl }
  projects: [{ name: hosts-proj }]
  suspend: true
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: hosts-override
spec:
  teamRef: { name: ${team} }
  templateRef: { name: hosts-tpl }
  projects: [{ name: hosts-proj }]
  hosts: [jobs]
  suspend: true
EOF

  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi

  # Template default and Agent override
  poll_until 60 2 "hosts-inherit takes template hosts" \
    bash -c "[[ \"\$(kctl -n '$STRESS_NS' get agents.kubeadp.io hosts-inherit -o jsonpath='{.status.hosts[0]}')\" == 'sessions' ]]" || return 1
  poll_until 60 2 "hosts-override keeps own hosts" \
    bash -c "[[ \"\$(kctl -n '$STRESS_NS' get agents.kubeadp.io hosts-override -o jsonpath='{.status.hosts[0]}')\" == 'jobs' ]]" || return 1

  # Jobs-only refuses a session; sessions-only refuses a job
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata: { name: hosts-refused-sess }
spec:
  agentRef: { name: hosts-jobs-only }
  project: hosts-proj
---
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata: { name: hosts-refused-job }
spec:
  agentRef: { name: hosts-sessions-only }
  project: hosts-proj
  description: should be refused
EOF
  poll_until 60 2 "jobs-only refuses session" \
    bash -c "kctl -n '$STRESS_NS' get agentsessions.kubeadp.io hosts-refused-sess -o jsonpath='{.status.conditions[*].message}' | grep -q 'does not host sessions'" || return 1
  poll_until 60 2 "sessions-only refuses job" \
    bash -c "kctl -n '$STRESS_NS' get jobs.kubeadp.io hosts-refused-job -o jsonpath='{.status.conditions[*].message}' | grep -q 'does not host jobs'" || return 1

  # Both hosts a job and a session simultaneously; removal blocked by each
  wait_agent_ready "hosts-both" 120 || return 1
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata: { name: hosts-live-sess }
spec:
  agentRef: { name: hosts-both }
  project: hosts-proj
---
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata: { name: hosts-live-job }
spec:
  agentRef: { name: hosts-both }
  project: hosts-proj
  description: run alongside session
EOF

  # Attempt to remove sessions while session exists -> blocked
  kctl -n "$STRESS_NS" patch agents.kubeadp.io hosts-both --type=merge -p '{"spec":{"hosts":["jobs"]}}' >/dev/null || return 1
  poll_until 60 2 "HostsChangeBlocked names session" \
    bash -c "kctl -n '$STRESS_NS' get agents.kubeadp.io hosts-both -o jsonpath='{.status.conditions[?(@.type==\"HostsChangeBlocked\")].message}' | grep -q 'hosts-live-sess'" || return 1

  # Delete session -> removal now succeeds
  kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io hosts-live-sess --wait=false >/dev/null 2>&1 || true
  poll_until 60 2 "hosts-both drops sessions after session removed" \
    bash -c "[[ \"\$(kctl -n '$STRESS_NS' get agents.kubeadp.io hosts-both -o jsonpath='{.status.hosts[*]}')\" == 'jobs' ]]" || return 1

  return 0
}
