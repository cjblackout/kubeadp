#!/usr/bin/env bash
# Stress suite: Agent spec.hosts (jobs, sessions, both, blocking removal,
# rejection messages, template default and override).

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
  poll_until 60 2 "hosts-inherit takes template hosts" \
    bash -c "[[ \"\$(kctl -n '$STRESS_NS' get agents.kubeadp.io stress-host-inherit -o jsonpath='{.status.hosts[0]}')\" == 'sessions' ]]" || return 1
  poll_until 60 2 "hosts-override keeps own hosts" \
    bash -c "[[ \"\$(kctl -n '$STRESS_NS' get agents.kubeadp.io stress-host-override -o jsonpath='{.status.hosts[0]}')\" == 'jobs' ]]" || return 1

  # Jobs-only refuses a session; sessions-only refuses a job
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata: { name: stress-host-refused-sess }
spec:
  agentRef: { name: stress-host-jobs-only }
  project: stress-host-proj
---
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata: { name: stress-host-refused-job }
spec:
  agentRef: { name: stress-host-sessions-only }
  project: stress-host-proj
  description: should be refused
EOF
  poll_until 60 2 "jobs-only refuses session" \
    bash -c "kctl -n '$STRESS_NS' get agentsessions.kubeadp.io stress-host-refused-sess -o jsonpath='{.status.conditions[*].message}' | grep -q 'does not host sessions'" || return 1
  poll_until 60 2 "sessions-only refuses job" \
    bash -c "kctl -n '$STRESS_NS' get jobs.kubeadp.io stress-host-refused-job -o jsonpath='{.status.conditions[*].message}' | grep -q 'does not host jobs'" || return 1

  # Both hosts a job and a session simultaneously; removal blocked by each
  wait_agent_ready "stress-host-both" 120 || return 1
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata: { name: stress-host-live-sess }
spec:
  agentRef: { name: stress-host-both }
  project: stress-host-proj
---
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata: { name: stress-host-live-job }
spec:
  agentRef: { name: stress-host-both }
  project: stress-host-proj
  description: run alongside session
EOF

  # Attempt to remove sessions while session exists -> blocked
  kctl -n "$STRESS_NS" patch agents.kubeadp.io stress-host-both --type=merge -p '{"spec":{"hosts":["jobs"]}}' >/dev/null || return 1
  poll_until 60 2 "HostsChangeBlocked names session" \
    bash -c "kctl -n '$STRESS_NS' get agents.kubeadp.io stress-host-both -o jsonpath='{.status.conditions[?(@.type==\"HostsChangeBlocked\")].message}' | grep -q 'stress-host-live-sess'" || return 1

  # Delete session -> removal now succeeds
  kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io stress-host-live-sess --wait=false >/dev/null 2>&1 || true
  poll_until 60 2 "hosts-both drops sessions after session removed" \
    bash -c "[[ \"\$(kctl -n '$STRESS_NS' get agents.kubeadp.io stress-host-both -o jsonpath='{.status.hosts[*]}')\" == 'jobs' ]]" || return 1

  return 0
}
