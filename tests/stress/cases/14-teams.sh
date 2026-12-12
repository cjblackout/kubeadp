#!/usr/bin/env bash
# Area N: Teams CR (KA-87: create Team, Agent requires teamRef, full-mesh A2A, delete blocked while members exist)

# KA-87: Create Team CR in stress namespace
case_teams_01_create_team_cr() {
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Team
metadata:
  name: stress-team-cr
  namespace: ${STRESS_NS}
spec:
  displayName: Stress Team
EOF
}

# Agent without spec.teamRef is rejected by CRD validation
case_teams_02_agent_requires_teamref() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local err_out rc=0
  err_out="$(kctl -n "$STRESS_NS" apply -f - 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-no-teamref
  namespace: ${STRESS_NS}
spec:
  workspaceDir: /workspace
  suspend: true
EOF
)" || rc=$?
  if [[ "$rc" -eq 0 ]]; then
    kctl -n "$STRESS_NS" delete agents.kubeadp.io stress-no-teamref --ignore-not-found >/dev/null 2>&1 || true
    fail_case "Agent without spec.teamRef rejected" "applied (exit 0)" "kubectl apply without teamRef"
    return 1
  fi
  assert_contains "$err_out" "spec.teamRef: Required value" "rejection mentions spec.teamRef: Required value" || return 1
}

# KA-87: Team delete blocked while members exist
case_teams_03_delete_blocked_with_members() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-team-member
  namespace: ${STRESS_NS}
spec:
  teamRef:
    name: stress-team-cr
  workspaceDir: /workspace
  suspend: true
EOF
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/teams/stress-team-cr"
  local rc=0
  assert_http_in "409 422" "Team delete blocked while members exist" || rc=1
  kctl -n "$STRESS_NS" delete agents.kubeadp.io stress-team-member --ignore-not-found >/dev/null 2>&1 || true
  return "$rc"
}
