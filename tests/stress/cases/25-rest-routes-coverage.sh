#!/usr/bin/env bash
# Area X: REST route group coverage (allowed + denied callers for routes not otherwise covered).

# POST /api/v1/namespaces/{namespace}/a2a/tokens/renew (agents:get)
case_rest_cov_01_a2a_tokens_renew() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local path="/api/v1/namespaces/${STRESS_NS}/a2a/tokens/renew"

  rest_call none POST "$path" '{}'
  assert_http_status "401" "a2a tokens renew unauth returns 401" || return 1

  rest_call no-perm POST "$path" '{}'
  assert_http_status "403" "a2a tokens renew no-perm returns 403" || return 1

  rest_call admin POST "$path" '{}'
  assert_http_in "200 400 404" "a2a tokens renew admin authorized" || return 1
}

# GET /api/v1/schemas/{kind} (agents:list)
case_rest_cov_02_schemas() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local kind
  for kind in Agent Job Project Team A2APolicy; do
    local path="/api/v1/schemas/${kind}"
    rest_call none GET "$path"
    assert_http_status "401" "schemas/${kind} unauth returns 401" || return 1

    rest_call no-perm GET "$path"
    assert_http_status "403" "schemas/${kind} no-perm returns 403" || return 1

    rest_call admin GET "$path"
    assert_http_status "200" "schemas/${kind} admin returns 200" || return 1
  done

  rest_call admin GET "/api/v1/schemas/NonExistentKind"
  assert_http_status "404" "schemas/NonExistentKind returns 404" || return 1
}

# ServiceAccounts REST CRUD: GET/POST /serviceaccounts, GET/DELETE /serviceaccounts/{name}
case_rest_cov_03_serviceaccounts_crud() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local sa_name="stress-sa-cov-$$"
  local base="/api/v1/namespaces/${STRESS_NS}/serviceaccounts"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_register "rest_call admin DELETE '${base}/${sa_name}' >/dev/null 2>&1 || true"

  rest_call none GET "$base"
  assert_http_status "401" "list serviceaccounts unauth returns 401" || return 1

  rest_call no-perm GET "$base"
  assert_http_status "403" "list serviceaccounts no-perm returns 403" || return 1

  rest_call admin GET "$base"
  assert_http_status "200" "list serviceaccounts admin returns 200" || return 1

  rest_call no-perm POST "$base" "{\"name\":\"${sa_name}\"}"
  assert_http_status "403" "create serviceaccount no-perm returns 403" || return 1

  rest_call viewer POST "$base" "{\"name\":\"${sa_name}\"}"
  assert_http_status "403" "create serviceaccount viewer returns 403" || return 1

  rest_call admin POST "$base" "{\"name\":\"${sa_name}\"}"
  assert_http_in "200 201" "create serviceaccount admin succeeds" || return 1

  rest_call no-perm GET "${base}/${sa_name}"
  assert_http_status "403" "get serviceaccount no-perm returns 403" || return 1

  rest_call admin GET "${base}/${sa_name}"
  assert_http_status "200" "get serviceaccount admin returns 200" || return 1

  rest_call viewer DELETE "${base}/${sa_name}"
  assert_http_status "403" "delete serviceaccount viewer returns 403" || return 1

  rest_call admin DELETE "${base}/${sa_name}"
  assert_http_in "200 204" "delete serviceaccount admin succeeds" || return 1
}

# GET /api/v1/namespaces/{namespace}/projects/{name}/repos/{repo}/branches (projects:get)
case_rest_cov_04_project_repo_branches() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local path="/api/v1/namespaces/${STRESS_NS}/projects/default/repos/workspace/branches"

  rest_call none GET "$path"
  assert_http_status "401" "project repo branches unauth returns 401" || return 1

  rest_call no-perm GET "$path"
  assert_http_status "403" "project repo branches no-perm returns 403" || return 1

  rest_call admin GET "$path"
  assert_http_in "200 404 502" "project repo branches admin authorized" || return 1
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
