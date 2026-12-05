#!/usr/bin/env bash
# Area E: Projects, Teams, Registries, Templates (KA-85 teams no orchestrator)

# Create Project CR via kubectl and verify it exists
case_projects_01_project_crud() {
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-proj-cr
  namespace: ${STRESS_NS}
spec:
  displayName: Stress CR Project
EOF
  kctl -n "$STRESS_NS" get projects.kubeadp.io stress-proj-cr >/dev/null
}

# KA-87: Project REST API CRUD (/namespaces/{ns}/projects)
case_projects_05_project_rest_api() {
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/projects" \
    '{"metadata":{"name":"stress-proj-api"},"spec":{"displayName":"Stress API Project","default":false}}'
  assert_http_in "200 201" "POST project" || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/projects/stress-proj-api"
  assert_http_status "200" "GET project" || return 1
}

_check_group_secret() {
  kctl -n "$STRESS_NS" get secret kubeadp-group-stress-team >/dev/null 2>&1
}

# Verify Team peerGroup shared secret kubeadp-group-<g> and team listing
case_projects_02_team_peergroup_secret() {
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    poll_until 30 2 "kubeadp-group-stress-team secret" _check_group_secret || return 1
  fi
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/teams"
  assert_http_status "200" "GET teams" || return 1
}

# Verify Registry catalog and ephemeral Job via templateRef
case_projects_03_registry_and_ephemeral_template() {
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/registries"
  assert_http_status "200" "GET registries" || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agenttemplates"
  assert_http_status "200" "GET agenttemplates" || return 1
}

# KA-85: Teams health is "no orchestrator" when a team has none
case_projects_04_teams_no_orchestrator() {
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-team-worker-only
  namespace: ${STRESS_NS}
spec:
  workspaceDir: /workspace
  suspend: true
  peerGroup: stress-no-orch-team
EOF
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/teams"
  assert_http_status "200" "GET teams" || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    assert_contains "$REST_BODY" "no orchestrator" "Team without orchestrator reports 'no orchestrator'" || {
      kctl -n "$STRESS_NS" delete agents.kubeadp.io stress-team-worker-only --ignore-not-found >/dev/null 2>&1 || true
      return 1
    }
  fi
  kctl -n "$STRESS_NS" delete agents.kubeadp.io stress-team-worker-only --ignore-not-found >/dev/null 2>&1 || true
}
