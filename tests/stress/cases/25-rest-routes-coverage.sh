#!/usr/bin/env bash
# Area X: REST route group coverage (allowed + denied callers for routes not otherwise covered).

# GET /api/v1/schemas/{kind} (cluster-scoped agents:list)
case_rest_cov_01_schemas() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local sa_name="stress-sa-schemas-$$"
  local cr_name="stress-cr-schemas-$$"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s clusterrolebinding "$cr_name" ""
  cleanup_k8s clusterrole "$cr_name" ""
  cleanup_k8s serviceaccount "$sa_name" "$STRESS_NS"

  kctl -n "$STRESS_NS" create serviceaccount "$sa_name" >/dev/null
  kctl apply -f - >/dev/null <<EOF
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: ${cr_name}
rules:
  - apiGroups: ["kubeadp.io"]
    resources: ["agents"]
    verbs: ["list"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: ${cr_name}
subjects:
  - kind: ServiceAccount
    name: ${sa_name}
    namespace: ${STRESS_NS}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: ${cr_name}
EOF
  ROLE_TOKENS[schemas_reader]="$(kctl -n "$STRESS_NS" create token "$sa_name" --duration=10m)"
  cleanup_register "unset 'ROLE_TOKENS[schemas_reader]'"

  local kind
  for kind in Agent Job Project Team A2APolicy; do
    local path="/api/v1/schemas/${kind}"
    rest_call none GET "$path"
    assert_http_status "401" "schemas/${kind} unauth returns 401" || return 1

    rest_call no-perm GET "$path"
    assert_http_status "403" "schemas/${kind} no-perm returns 403" || return 1

    rest_call schemas_reader GET "$path"
    assert_http_status "200" "schemas/${kind} authorized caller returns 200" || return 1
  done

  rest_call schemas_reader GET "/api/v1/schemas/NonExistentKind"
  assert_http_status "404" "schemas/NonExistentKind returns 404" || return 1
}

# Access endpoints: GET /access/roles, GET /access/discovery, and removed /serviceaccounts
case_rest_cov_03_access_endpoints() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local roles_path="/api/v1/namespaces/${STRESS_NS}/access/roles"
  local disc_path="/api/v1/namespaces/${STRESS_NS}/access/discovery"

  rest_call none GET "$roles_path"
  assert_http_status "401" "access roles unauth returns 401" || return 1

  rest_call no-perm GET "$roles_path"
  assert_http_status "403" "access roles no-perm returns 403" || return 1

  rest_call admin GET "$roles_path"
  assert_http_status "200" "access roles admin returns 200" || return 1

  rest_call none GET "$disc_path"
  assert_http_status "401" "access discovery unauth returns 401" || return 1

  rest_call no-perm GET "$disc_path"
  assert_http_status "403" "access discovery no-perm returns 403" || return 1

  rest_call admin GET "$disc_path"
  assert_http_status "200" "access discovery admin returns 200" || return 1

  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/serviceaccounts"
  assert_http_in "403 404" "removed serviceaccounts endpoint is unavailable" || return 1
}

# GET /api/v1/namespaces/{namespace}/projects/{name}/repos/{repo}/branches (projects:get)
# Uses a Project of the suite that has a repository and a ready worker: expects
# exactly 200 with branches for the project's repository and exactly 404 for an
# unknown repository.
case_rest_cov_04_project_repo_branches() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN

  local proj="stress-br-proj" repo="stress-br-repo" agent="stress-br-agent" pod

  ensure_team "stress-agents"
  # A dedicated Project (with one repository) and a dedicated ready worker
  # attached to it, so the endpoint's project/repo/ready-agent checks all pass.
  {
    cat <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: ${proj}
  namespace: ${STRESS_NS}
spec:
  displayName: ${proj}
  repos:
  - name: ${repo}
    git:
      repository: https://github.com/octocat/Hello-World.git
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${agent}
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: ${proj}
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  engine: opencode
  config: $(mock_config)
  maxConcurrentJobs: 2
EOF
  } | kctl -n "$STRESS_NS" apply -f - >/dev/null
  cleanup_k8s agents.kubeadp.io "$agent" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "$proj" "$STRESS_NS"
  wait_agent_ready "$agent" 120 || return 1

  pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${agent}" -o jsonpath='{.items[0].metadata.name}')"
  [[ -n "$pod" ]] || {
    fail_case "no pod found for agent ${agent}"
    return 1
  }
  # A branch of its own in the checkout proves that the list is the one of the worker.
  kctl -n "$STRESS_NS" exec "$pod" -c kubeadp-agent -- git -C "/workspace/${proj}/contexts/${repo}" branch feature-x >/dev/null || return 1

  local path="/api/v1/namespaces/${STRESS_NS}/projects/${proj}/repos/${repo}/branches"

  rest_call none GET "$path"
  assert_http_status "401" "project repo branches unauth returns 401" || return 1

  rest_call no-perm GET "$path"
  assert_http_status "403" "project repo branches no-perm returns 403" || return 1

  rest_call admin GET "$path"
  assert_http_status "200" "project repo branches admin authorized returns 200" || return 1
  assert_jq "$REST_BODY" '.branches | type == "array" and length >= 1' "project repo branches lists the repository branches" || return 1
  assert_jq "$REST_BODY" '.branches | index("feature-x") != null' "project repo branches includes the seeded branch" || return 1

  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/projects/${proj}/repos/nope/branches"
  assert_http_status "404" "project repo branches unknown repository returns 404" || return 1

  # The agent and its repository sync end on the signal, long before the grace
  # period of 60 seconds; the console shows the agent as deleting meanwhile.
  local t0=$SECONDS
  kctl -n "$STRESS_NS" delete agents.kubeadp.io "$agent" --cascade=foreground --wait=false >/dev/null || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/${agent}"
  if [[ "$REST_STATUS" == "200" ]]; then
    assert_jq "$REST_BODY" '.serverStatus | .deleting == true and .ready == false' "a deleted agent is shown as deleting" || return 1
  fi
  kctl -n "$STRESS_NS" wait --for=delete "pod/${pod}" --timeout=90s >/dev/null || return 1
  if ((SECONDS - t0 > 35)); then
    fail_case "the pod of an agent with a repository took $((SECONDS - t0)) s to end"
    return 1
  fi
}

# Worker maintenance and repair endpoints (worker/gc, worker/init, worker/jobs/repair)
case_rest_cov_05_worker_maintenance_and_repair() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local ep
  for ep in worker/gc worker/init worker/jobs/repair; do
    local path="/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/${ep}"
    rest_call none POST "$path" '{}'
    assert_http_status "401" "${ep} unauth returns 401" || return 1

    rest_call no-perm POST "$path" '{}'
    assert_http_status "403" "${ep} no-perm returns 403" || return 1

    rest_call viewer POST "$path" '{}'
    assert_http_status "403" "${ep} viewer returns 403" || return 1

    rest_call admin POST "$path" '{}'
    assert_http_in "200 400 404 501 502 503" "${ep} admin authorized" || return 1
  done
}

# CronJob history and A2APolicy authz (denied callers on list/get/create/update/delete)
case_rest_cov_06_cronjob_history_and_a2apolicy_authz() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local hist="/api/v1/namespaces/${STRESS_NS}/cronjobs/stress-cron/history"
  rest_call none GET "$hist"
  assert_http_status "401" "cronjob history unauth returns 401" || return 1
  rest_call no-perm GET "$hist"
  assert_http_status "403" "cronjob history no-perm returns 403" || return 1
  rest_call admin GET "$hist"
  assert_http_in "200 404" "cronjob history admin authorized" || return 1

  local ap_base="/api/v1/namespaces/${STRESS_NS}/a2apolicies"
  rest_call none GET "${ap_base}/"
  assert_http_status "401" "a2apolicies list unauth returns 401" || return 1
  rest_call no-perm GET "${ap_base}/"
  assert_http_status "403" "a2apolicies list no-perm returns 403" || return 1
  rest_call no-perm GET "${ap_base}/nonexistent"
  assert_http_status "403" "a2apolicies get no-perm returns 403" || return 1
  rest_call viewer POST "$ap_base" '{"name":"denied-pol","spec":{"rules":[{"name":"r1","effect":"Allow","actions":["send"]}]}}'
  assert_http_status "403" "a2apolicies create viewer returns 403" || return 1
  rest_call viewer PUT "${ap_base}/nonexistent" '{"spec":{"rules":[]}}'
  assert_http_status "403" "a2apolicies update viewer returns 403" || return 1
  rest_call viewer DELETE "${ap_base}/nonexistent"
  assert_http_status "403" "a2apolicies delete viewer returns 403" || return 1
}
