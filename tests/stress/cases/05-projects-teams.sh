#!/usr/bin/env bash
# Area E: Projects, Teams, Registries, Templates (teams of workers only)

# Project CR CRUD: create, read, update and delete
case_projects_01_project_crud() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s projects.kubeadp.io stress-proj-cr "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-proj-cr
  namespace: ${STRESS_NS}
spec:
  displayName: Stress CR Project
EOF
  local name disp
  name="$(kctl -n "$STRESS_NS" get projects.kubeadp.io stress-proj-cr -o name 2>/dev/null || true)"
  assert_ne "" "$name" "the created Project exists" || return 1
  disp="$(kctl -n "$STRESS_NS" get projects.kubeadp.io stress-proj-cr -o jsonpath='{.spec.displayName}')"
  assert_eq "Stress CR Project" "$disp" "the Project carries its display name" || return 1
  kctl -n "$STRESS_NS" patch projects.kubeadp.io stress-proj-cr --type merge \
    -p '{"spec":{"displayName":"Stress CR Project v2"}}' >/dev/null
  disp="$(kctl -n "$STRESS_NS" get projects.kubeadp.io stress-proj-cr -o jsonpath='{.spec.displayName}')"
  assert_eq "Stress CR Project v2" "$disp" "the update is visible" || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    kctl -n "$STRESS_NS" delete projects.kubeadp.io stress-proj-cr --wait=true >/dev/null
    _proj_gone() {
      ! kctl -n "$STRESS_NS" get projects.kubeadp.io stress-proj-cr >/dev/null 2>&1
    }
    poll_until 30 2 "the deleted Project is gone" _proj_gone || return 1
  fi
}

# Project REST API CRUD (/namespaces/{ns}/projects)
case_projects_05_project_rest_api() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s projects.kubeadp.io stress-proj-api "$STRESS_NS"
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/projects" \
    '{"name":"stress-proj-api","spec":{"displayName":"Stress API Project","default":false}}'
  assert_http_in "200 201" "POST project" || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/projects/stress-proj-api"
  assert_http_status "200" "GET project" || return 1
}

_check_group_secret() {
  kctl -n "$STRESS_NS" get secret kubeadp-group-stress-team >/dev/null 2>&1 \
    || kctl -n "$STRESS_NS" get secret stress-orch-kubeadp >/dev/null 2>&1 \
    || kctl -n "$STRESS_NS" get secret stress-worker-kubeadp >/dev/null 2>&1
}

# Verify Team secret (group or per-Agent) and team listing
case_projects_02_team_peergroup_secret() {
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    ensure_team "stress-team"
    poll_until 30 2 "team or agent secret" _check_group_secret || return 1
  fi
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/teams"
  assert_http_status "200" "GET teams" || return 1
}

# Verify that the Registry catalog and the Agent templates are listed
case_projects_03_registry_and_templates() {
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/registries"
  assert_http_status "200" "GET registries" || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agenttemplates"
  assert_http_status "200" "GET agenttemplates" || return 1
}

# A team without an orchestrator is complete; a suspended member is reported as suspended, not as a fault
case_projects_04_teams_no_orchestrator() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s teams.kubeadp.io stress-no-orch-team "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io stress-team-worker-only "$STRESS_NS"
  ensure_team "stress-no-orch-team"
  ensure_project "stress-team-worker-only"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-team-worker-only
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: stress-team-worker-only
  workspaceDir: /workspace
  suspend: true
  teamRef:
    name: stress-no-orch-team
EOF
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/teams"
  assert_http_status "200" "GET teams" || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    assert_contains "$REST_BODY" "All team members are suspended" "Team of one suspended worker says so" || return 1
    assert_not_contains "$REST_BODY" "NoOrchestrator" "A missing orchestrator is not a fault" || return 1
  fi
}

# Registry create via REST with the exact UI JSON body (top-level name + images/skills/plugins)
case_projects_05_registry_create_ui_json() {
  cleanup_init
  trap cleanup_run RETURN
  local reg_name="stress-ui-reg"
  cleanup_k8s registries.kubeadp.io "$reg_name" "$STRESS_NS"
  local payload='{"name":"stress-ui-reg","images":[{"name":"go-dev","image":"ghcr.io/example/go-dev:1.25"}],"skills":[],"plugins":[]}'
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/registries/" "$payload"
  assert_http_status "201" "POST registry with UI JSON body" || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    assert_contains "$REST_BODY" "\"name\":\"${reg_name}\"" "Created registry response contains name" || return 1
    assert_contains "$REST_BODY" "\"go-dev\"" "Created registry response contains image entry" || return 1
  fi
}
