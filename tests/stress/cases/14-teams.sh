#!/usr/bin/env bash
# Area N: Teams CR (create Team, Agent requires teamRef, full-mesh A2A, delete blocked while members exist)

# Create Team CR in stress namespace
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
  local name disp
  name="$(kctl -n "$STRESS_NS" get teams.kubeadp.io stress-team-cr -o jsonpath='{.metadata.name}' 2>/dev/null || echo "")"
  assert_eq "stress-team-cr" "$name" "Team CR created" || return 1
  disp="$(kctl -n "$STRESS_NS" get teams.kubeadp.io stress-team-cr -o jsonpath='{.spec.displayName}' 2>/dev/null || echo "")"
  assert_eq "Stress Team" "$disp" "Team displayName preserved" || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    _team_membersready_set() {
      [[ -n "$(kctl -n "$STRESS_NS" get teams.kubeadp.io stress-team-cr \
        -o 'jsonpath={.status.conditions[?(@.type=="MembersReady")].status}' 2>/dev/null || true)" ]]
    }
    poll_until 60 2 "Team MembersReady condition set" _team_membersready_set || return 1
    # A team with no referencing Agents is not ready.
    assert_condition_live teams.kubeadp.io stress-team-cr "$STRESS_NS" MembersReady False "NoAgents" || return 1
  fi
}

# Agent without spec.teamRef is rejected by CRD validation
case_teams_02_agent_requires_teamref() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io stress-no-teamref "$STRESS_NS"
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
    fail_case "Agent without spec.teamRef rejected" "applied (exit 0)" "kubectl apply without teamRef"
    return 1
  fi
  assert_contains "$err_out" "spec.teamRef: Required value" "rejection mentions spec.teamRef: Required value" || return 1
}

# Team delete blocked while members exist
case_teams_03_delete_blocked_with_members() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io stress-team-member "$STRESS_NS"
  ensure_project "stress-team-member"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-team-member
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: stress-team-member
  teamRef:
    name: stress-team-cr
  workspaceDir: /workspace
  suspend: true
EOF
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/teams/stress-team-cr"
  assert_http_in "409 422" "Team delete blocked while members exist" || return 1
}
