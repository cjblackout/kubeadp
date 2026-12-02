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

# KA-87: Agent requires teamRef
case_teams_02_agent_requires_teamref() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  if kubectl -n "$STRESS_NS" apply -f - >/dev/null 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-no-teamref
  namespace: ${STRESS_NS}
spec:
  workspaceDir: /workspace
  suspend: true
EOF
  then
    kubectl -n "$STRESS_NS" delete agents.kubeadp.io stress-no-teamref --ignore-not-found >/dev/null 2>&1 || true
    fail_case "rejected Agent without teamRef" "accepted" "apply Agent without teamRef"
    return 1
  fi
}

# KA-87: Team delete blocked while members exist
case_teams_03_delete_blocked_with_members() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/teams/stress-team-cr"
  assert_http_in "409 422" "Team delete blocked while members exist"
}
