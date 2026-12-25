#!/usr/bin/env bash
# Generated REST authz matrix from internal/server/authz.go
# Regenerate with: python3 tests/stress/gen-cases.py
#
# Authz runs before the handler lookup (Auth -> 401, SAR -> 403, handler -> 404),
# so for every route: no token must give exactly 401, a user without rights
# exactly 403, and admin GET calls must not give 401 or 403.

_AUTHZ_POD="stress-worker-pod"
# _authz_resolve <pattern>: substitute all placeholders with live/fixture values.
_authz_resolve() {
  local p="$1"
  _AUTHZ_POD=$(kctl -n "$STRESS_NS" get pods -l kubeadp.io/agent=stress-worker -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)
  [[ -n "$_AUTHZ_POD" ]] || _AUTHZ_POD="stress-worker-pod"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  p="${p//\{pod\}/$_AUTHZ_POD}"
  p="${p//\{group\}/default}"
  p="${p//\{agent\}/stress-worker}"
  p="${p//\{repo\}/repo-a}"
  p="${p//\{kind\}/Agent}"
  p="${p//\{provider\}/mock}"
  p="${p//\{context\}/stress-ctx}"
  echo "$p"
}
# _authz_route_check <method> <pattern>: the authz matrix for one route.
# Each call is asserted: no token -> 401, no-perm -> 403, admin GET -> not 401/403.
_authz_route_check() {
  local method="$1" pattern="$2"
  local p; p=$(_authz_resolve "$pattern")
  if [[ "$pattern" == "/api/v1/a2a/v1/directory" || "$pattern" == "/api/v1/a2a/v1/audit" ]]; then
    p="$p?namespace=$STRESS_NS"
  fi
  rest_call none "$method" "$p"${_AUTHZ_BODY:+ "$_AUTHZ_BODY"}
  assert_http_status 401 "no token $method $pattern" || return 1
  rest_call no-perm "$method" "$p"${_AUTHZ_BODY:+ "$_AUTHZ_BODY"}
  assert_http_status 403 "no-perm $method $pattern" || return 1
  if [[ "$method" == "GET" ]]; then
    rest_call admin "$method" "$p"
    if [[ "$REST_STATUS" == "401" || "$REST_STATUS" == "403" ]]; then
      fail_case "admin GET not 401/403: $pattern" "$REST_STATUS" "rest_call admin GET"
      return 1
    fi
  fi
}

# REST GET /api/v1/namespaces: no token=401, no-perm=403, admin GET not 401/403
case_rest_011_get_api_v1_namespaces() {
  local _AUTHZ_BODY=""
  _authz_route_check GET /api/v1/namespaces || return 1
}

# REST GET /api/v1/jobs: no token=401, no-perm=403, admin GET not 401/403
case_rest_012_get_api_v1_jobs() {
  local _AUTHZ_BODY=""
  _authz_route_check GET /api/v1/jobs || return 1
}

# REST GET /api/v1/namespaces/{namespace}/jobs/: no token=401, no-perm=403, admin GET not 401/403
case_rest_013_get_api_v1_namespaces_namespace_jobs() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/jobs/' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/jobs/: no token=401, no-perm=403, admin GET not 401/403
case_rest_014_post_api_v1_namespaces_namespace_jobs() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/jobs/' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/jobs/name-preview: no token=401, no-perm=403, admin GET not 401/403
case_rest_015_post_api_v1_namespaces_namespace_jobs_name_previ() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/jobs/name-preview' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_016_get_api_v1_namespaces_namespace_jobs_name() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/jobs/{name}' || return 1
}

# REST PATCH /api/v1/namespaces/{namespace}/jobs/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_017_patch_api_v1_namespaces_namespace_jobs_name() {
  local _AUTHZ_BODY=""
  _authz_route_check PATCH '/api/v1/namespaces/{namespace}/jobs/{name}' || return 1
}

# REST PUT /api/v1/namespaces/{namespace}/jobs/{name}/access: no token=401, no-perm=403, admin GET not 401/403
case_rest_018_put_api_v1_namespaces_namespace_jobs_name_access() {
  local _AUTHZ_BODY=""
  _authz_route_check PUT '/api/v1/namespaces/{namespace}/jobs/{name}/access' || return 1
}

# REST DELETE /api/v1/namespaces/{namespace}/jobs/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_019_delete_api_v1_namespaces_namespace_jobs_name() {
  local _AUTHZ_BODY=""
  _authz_route_check DELETE '/api/v1/namespaces/{namespace}/jobs/{name}' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/stop: no token=401, no-perm=403, admin GET not 401/403
case_rest_020_post_api_v1_namespaces_namespace_jobs_name_stop() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/jobs/{name}/stop' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/logs: no token=401, no-perm=403, admin GET not 401/403
case_rest_021_get_api_v1_namespaces_namespace_jobs_name_logs() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/jobs/{name}/logs' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/session: no token=401, no-perm=403, admin GET not 401/403
case_rest_022_get_api_v1_namespaces_namespace_jobs_name_sessio() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/jobs/{name}/session' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/session/messages: no token=401, no-perm=403, admin GET not 401/403
case_rest_023_get_api_v1_namespaces_namespace_jobs_name_sessio() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/jobs/{name}/session/messages' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/retry: no token=401, no-perm=403, admin GET not 401/403
case_rest_024_post_api_v1_namespaces_namespace_jobs_name_retry() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/jobs/{name}/retry' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/kill: no token=401, no-perm=403, admin GET not 401/403
case_rest_025_post_api_v1_namespaces_namespace_jobs_name_kill() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/jobs/{name}/kill' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/commit: no token=401, no-perm=403, admin GET not 401/403
case_rest_026_post_api_v1_namespaces_namespace_jobs_name_commi() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/jobs/{name}/commit' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/discard: no token=401, no-perm=403, admin GET not 401/403
case_rest_027_post_api_v1_namespaces_namespace_jobs_name_disca() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/jobs/{name}/discard' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/clean: no token=401, no-perm=403, admin GET not 401/403
case_rest_028_post_api_v1_namespaces_namespace_jobs_name_clean() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/jobs/{name}/clean' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/review: no token=401, no-perm=403, admin GET not 401/403
case_rest_029_post_api_v1_namespaces_namespace_jobs_name_revie() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/jobs/{name}/review' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/message: no token=401, no-perm=403, admin GET not 401/403
case_rest_030_post_api_v1_namespaces_namespace_jobs_name_messa() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/jobs/{name}/message' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/interrupt: no token=401, no-perm=403, admin GET not 401/403
case_rest_031_post_api_v1_namespaces_namespace_jobs_name_inter() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/jobs/{name}/interrupt' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/pause: no token=401, no-perm=403, admin GET not 401/403
case_rest_032_post_api_v1_namespaces_namespace_jobs_name_pause() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/jobs/{name}/pause' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/resume: no token=401, no-perm=403, admin GET not 401/403
case_rest_033_post_api_v1_namespaces_namespace_jobs_name_resum() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/jobs/{name}/resume' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/unrevert: no token=401, no-perm=403, admin GET not 401/403
case_rest_034_post_api_v1_namespaces_namespace_jobs_name_unrev() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/jobs/{name}/unrevert' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/compact: no token=401, no-perm=403, admin GET not 401/403
case_rest_035_post_api_v1_namespaces_namespace_jobs_name_compa() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/jobs/{name}/compact' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/fork: no token=401, no-perm=403, admin GET not 401/403
case_rest_036_post_api_v1_namespaces_namespace_jobs_name_fork() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/jobs/{name}/fork' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/revert: no token=401, no-perm=403, admin GET not 401/403
case_rest_037_post_api_v1_namespaces_namespace_jobs_name_rever() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/jobs/{name}/revert' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/quota-override: no token=401, no-perm=403, admin GET not 401/403
case_rest_038_post_api_v1_namespaces_namespace_jobs_name_quota() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/jobs/{name}/quota-override' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/export: no token=401, no-perm=403, admin GET not 401/403
case_rest_039_get_api_v1_namespaces_namespace_jobs_name_export() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/jobs/{name}/export' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/diff: no token=401, no-perm=403, admin GET not 401/403
case_rest_040_get_api_v1_namespaces_namespace_jobs_name_diff() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/jobs/{name}/diff' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/files: no token=401, no-perm=403, admin GET not 401/403
case_rest_041_get_api_v1_namespaces_namespace_jobs_name_files() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/jobs/{name}/files' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/cat: no token=401, no-perm=403, admin GET not 401/403
case_rest_042_get_api_v1_namespaces_namespace_jobs_name_cat() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/jobs/{name}/cat' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/job-log: no token=401, no-perm=403, admin GET not 401/403
case_rest_043_get_api_v1_namespaces_namespace_jobs_name_job_lo() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/jobs/{name}/job-log' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/report: no token=401, no-perm=403, admin GET not 401/403
case_rest_044_get_api_v1_namespaces_namespace_jobs_name_report() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/jobs/{name}/report' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/events: no token=401, no-perm=403, admin GET not 401/403
case_rest_045_get_api_v1_namespaces_namespace_jobs_name_events() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/jobs/{name}/events' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/todo: no token=401, no-perm=403, admin GET not 401/403
case_rest_046_get_api_v1_namespaces_namespace_jobs_name_todo() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/jobs/{name}/todo' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/permissions: no token=401, no-perm=403, admin GET not 401/403
case_rest_047_get_api_v1_namespaces_namespace_jobs_name_permis() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/jobs/{name}/permissions' || return 1
}

# REST GET /api/v1/cronjobs: no token=401, no-perm=403, admin GET not 401/403
case_rest_048_get_api_v1_cronjobs() {
  local _AUTHZ_BODY=""
  _authz_route_check GET /api/v1/cronjobs || return 1
}

# REST GET /api/v1/namespaces/{namespace}/cronjobs/: no token=401, no-perm=403, admin GET not 401/403
case_rest_049_get_api_v1_namespaces_namespace_cronjobs() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/cronjobs/' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/cronjobs/: no token=401, no-perm=403, admin GET not 401/403
case_rest_050_post_api_v1_namespaces_namespace_cronjobs() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/cronjobs/' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/cronjobs/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_051_get_api_v1_namespaces_namespace_cronjobs_name() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/cronjobs/{name}' || return 1
}

# REST PUT /api/v1/namespaces/{namespace}/cronjobs/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_052_put_api_v1_namespaces_namespace_cronjobs_name() {
  local _AUTHZ_BODY=""
  _authz_route_check PUT '/api/v1/namespaces/{namespace}/cronjobs/{name}' || return 1
}

# REST PATCH /api/v1/namespaces/{namespace}/cronjobs/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_053_patch_api_v1_namespaces_namespace_cronjobs_name() {
  local _AUTHZ_BODY=""
  _authz_route_check PATCH '/api/v1/namespaces/{namespace}/cronjobs/{name}' || return 1
}

# REST DELETE /api/v1/namespaces/{namespace}/cronjobs/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_054_delete_api_v1_namespaces_namespace_cronjobs_name() {
  local _AUTHZ_BODY=""
  _authz_route_check DELETE '/api/v1/namespaces/{namespace}/cronjobs/{name}' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/cronjobs/{name}/suspend: no token=401, no-perm=403, admin GET not 401/403
case_rest_055_post_api_v1_namespaces_namespace_cronjobs_name_s() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/cronjobs/{name}/suspend' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/cronjobs/{name}/resume: no token=401, no-perm=403, admin GET not 401/403
case_rest_056_post_api_v1_namespaces_namespace_cronjobs_name_r() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/cronjobs/{name}/resume' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/cronjobs/{name}/trigger: no token=401, no-perm=403, admin GET not 401/403
case_rest_057_post_api_v1_namespaces_namespace_cronjobs_name_t() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/cronjobs/{name}/trigger' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/cronjobs/{name}/history: no token=401, no-perm=403, admin GET not 401/403
case_rest_058_get_api_v1_namespaces_namespace_cronjobs_name_hi() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/cronjobs/{name}/history' || return 1
}

# REST GET /api/v1/agenttemplates: no token=401, no-perm=403, admin GET not 401/403
case_rest_059_get_api_v1_agenttemplates() {
  local _AUTHZ_BODY=""
  _authz_route_check GET /api/v1/agenttemplates || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agenttemplates/: no token=401, no-perm=403, admin GET not 401/403
case_rest_060_get_api_v1_namespaces_namespace_agenttemplates() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agenttemplates/' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agenttemplates/: no token=401, no-perm=403, admin GET not 401/403
case_rest_061_post_api_v1_namespaces_namespace_agenttemplates() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agenttemplates/' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agenttemplates/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_062_get_api_v1_namespaces_namespace_agenttemplates_n() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agenttemplates/{name}' || return 1
}

# REST PUT /api/v1/namespaces/{namespace}/agenttemplates/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_063_put_api_v1_namespaces_namespace_agenttemplates_n() {
  local _AUTHZ_BODY=""
  _authz_route_check PUT '/api/v1/namespaces/{namespace}/agenttemplates/{name}' || return 1
}

# REST PATCH /api/v1/namespaces/{namespace}/agenttemplates/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_064_patch_api_v1_namespaces_namespace_agenttemplates() {
  local _AUTHZ_BODY=""
  _authz_route_check PATCH '/api/v1/namespaces/{namespace}/agenttemplates/{name}' || return 1
}

# REST DELETE /api/v1/namespaces/{namespace}/agenttemplates/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_065_delete_api_v1_namespaces_namespace_agenttemplate() {
  local _AUTHZ_BODY=""
  _authz_route_check DELETE '/api/v1/namespaces/{namespace}/agenttemplates/{name}' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agenttemplates/{name}/contexts/{context}: no token=401, no-perm=403, admin GET not 401/403
case_rest_066_get_api_v1_namespaces_namespace_agenttemplates_n() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agenttemplates/{name}/contexts/{context}' || return 1
}

# REST GET /api/v1/agentsessions: no token=401, no-perm=403, admin GET not 401/403
case_rest_067_get_api_v1_agentsessions() {
  local _AUTHZ_BODY=""
  _authz_route_check GET /api/v1/agentsessions || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agentsessions/: no token=401, no-perm=403, admin GET not 401/403
case_rest_068_get_api_v1_namespaces_namespace_agentsessions() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agentsessions/' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agentsessions/: no token=401, no-perm=403, admin GET not 401/403
case_rest_069_post_api_v1_namespaces_namespace_agentsessions() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agentsessions/' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agentsessions/name-preview: no token=401, no-perm=403, admin GET not 401/403
case_rest_070_post_api_v1_namespaces_namespace_agentsessions_n() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agentsessions/name-preview' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agentsessions/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_071_get_api_v1_namespaces_namespace_agentsessions_na() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agentsessions/{name}' || return 1
}

# REST PATCH /api/v1/namespaces/{namespace}/agentsessions/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_072_patch_api_v1_namespaces_namespace_agentsessions_() {
  local _AUTHZ_BODY=""
  _authz_route_check PATCH '/api/v1/namespaces/{namespace}/agentsessions/{name}' || return 1
}

# REST PUT /api/v1/namespaces/{namespace}/agentsessions/{name}/access: no token=401, no-perm=403, admin GET not 401/403
case_rest_073_put_api_v1_namespaces_namespace_agentsessions_na() {
  local _AUTHZ_BODY=""
  _authz_route_check PUT '/api/v1/namespaces/{namespace}/agentsessions/{name}/access' || return 1
}

# REST DELETE /api/v1/namespaces/{namespace}/agentsessions/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_074_delete_api_v1_namespaces_namespace_agentsessions() {
  local _AUTHZ_BODY=""
  _authz_route_check DELETE '/api/v1/namespaces/{namespace}/agentsessions/{name}' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agentsessions/{name}/start: no token=401, no-perm=403, admin GET not 401/403
case_rest_075_post_api_v1_namespaces_namespace_agentsessions_n() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agentsessions/{name}/start' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agentsessions/{name}/stop: no token=401, no-perm=403, admin GET not 401/403
case_rest_076_post_api_v1_namespaces_namespace_agentsessions_n() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agentsessions/{name}/stop' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agentsessions/{name}/restart: no token=401, no-perm=403, admin GET not 401/403
case_rest_077_post_api_v1_namespaces_namespace_agentsessions_n() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agentsessions/{name}/restart' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agentsessions/{name}/log: no token=401, no-perm=403, admin GET not 401/403
case_rest_078_get_api_v1_namespaces_namespace_agentsessions_na() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agentsessions/{name}/log' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agentsessions/{name}/message: no token=401, no-perm=403, admin GET not 401/403
case_rest_079_post_api_v1_namespaces_namespace_agentsessions_n() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agentsessions/{name}/message' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agentsessions/{name}/terminal: no token=401, no-perm=403, admin GET not 401/403
case_rest_080_get_api_v1_namespaces_namespace_agentsessions_na() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agentsessions/{name}/terminal' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/teams/: no token=401, no-perm=403, admin GET not 401/403
case_rest_081_get_api_v1_namespaces_namespace_teams() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/teams/' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/teams/{group}: no token=401, no-perm=403, admin GET not 401/403
case_rest_082_get_api_v1_namespaces_namespace_teams_group() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/teams/{group}' || return 1
}

# REST GET /api/v1/config: no token=401, no-perm=403, admin GET not 401/403
case_rest_083_get_api_v1_config() {
  local _AUTHZ_BODY=""
  _authz_route_check GET /api/v1/config || return 1
}

# REST PUT /api/v1/config: no token=401, no-perm=403, admin GET not 401/403
case_rest_084_put_api_v1_config() {
  local _AUTHZ_BODY=""
  _authz_route_check PUT /api/v1/config || return 1
}

# REST PATCH /api/v1/config: no token=401, no-perm=403, admin GET not 401/403
case_rest_085_patch_api_v1_config() {
  local _AUTHZ_BODY=""
  _authz_route_check PATCH /api/v1/config || return 1
}

# REST GET /api/v1/system/logs: no token=401, no-perm=403, admin GET not 401/403
case_rest_086_get_api_v1_system_logs() {
  local _AUTHZ_BODY=""
  _authz_route_check GET /api/v1/system/logs || return 1
}

# REST GET /api/v1/system/logs/{pod}: no token=401, no-perm=403, admin GET not 401/403
case_rest_087_get_api_v1_system_logs_pod() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/system/logs/{pod}' || return 1
}

# REST GET /api/v1/agents: no token=401, no-perm=403, admin GET not 401/403
case_rest_088_get_api_v1_agents() {
  local _AUTHZ_BODY=""
  _authz_route_check GET /api/v1/agents || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agents/: no token=401, no-perm=403, admin GET not 401/403
case_rest_089_get_api_v1_namespaces_namespace_agents() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agents/' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agents/: no token=401, no-perm=403, admin GET not 401/403
case_rest_090_post_api_v1_namespaces_namespace_agents() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agents/' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_091_get_api_v1_namespaces_namespace_agents_name() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agents/{name}' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/contexts/{context}: no token=401, no-perm=403, admin GET not 401/403
case_rest_092_get_api_v1_namespaces_namespace_agents_name_cont() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agents/{name}/contexts/{context}' || return 1
}

# REST PUT /api/v1/namespaces/{namespace}/agents/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_093_put_api_v1_namespaces_namespace_agents_name() {
  local _AUTHZ_BODY=""
  _authz_route_check PUT '/api/v1/namespaces/{namespace}/agents/{name}' || return 1
}

# REST PATCH /api/v1/namespaces/{namespace}/agents/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_094_patch_api_v1_namespaces_namespace_agents_name() {
  local _AUTHZ_BODY=""
  _authz_route_check PATCH '/api/v1/namespaces/{namespace}/agents/{name}' || return 1
}

# REST DELETE /api/v1/namespaces/{namespace}/agents/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_095_delete_api_v1_namespaces_namespace_agents_name() {
  local _AUTHZ_BODY=""
  _authz_route_check DELETE '/api/v1/namespaces/{namespace}/agents/{name}' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/suspend: no token=401, no-perm=403, admin GET not 401/403
case_rest_096_post_api_v1_namespaces_namespace_agents_name_sus() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agents/{name}/suspend' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/resume: no token=401, no-perm=403, admin GET not 401/403
case_rest_097_post_api_v1_namespaces_namespace_agents_name_res() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agents/{name}/resume' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/update-now: no token=401, no-perm=403, admin GET not 401/403
case_rest_098_post_api_v1_namespaces_namespace_agents_name_upd() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agents/{name}/update-now' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agentsessions/{name}/share: no token=401, no-perm=403, admin GET not 401/403
case_rest_099_get_api_v1_namespaces_namespace_agentsessions_na() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agentsessions/{name}/share' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agentsessions/{name}/share: no token=401, no-perm=403, admin GET not 401/403
case_rest_100_post_api_v1_namespaces_namespace_agentsessions_n() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agentsessions/{name}/share' || return 1
}

# REST DELETE /api/v1/namespaces/{namespace}/agentsessions/{name}/share: no token=401, no-perm=403, admin GET not 401/403
case_rest_101_delete_api_v1_namespaces_namespace_agentsessions() {
  local _AUTHZ_BODY=""
  _authz_route_check DELETE '/api/v1/namespaces/{namespace}/agentsessions/{name}/share' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/terminal: no token=401, no-perm=403, admin GET not 401/403
case_rest_102_get_api_v1_namespaces_namespace_agents_name_term() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agents/{name}/terminal' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/quota: no token=401, no-perm=403, admin GET not 401/403
case_rest_103_get_api_v1_namespaces_namespace_agents_name_quot() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agents/{name}/quota' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/quota/refresh: no token=401, no-perm=403, admin GET not 401/403
case_rest_104_post_api_v1_namespaces_namespace_agents_name_quo() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agents/{name}/quota/refresh' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/worker/info: no token=401, no-perm=403, admin GET not 401/403
case_rest_105_get_api_v1_namespaces_namespace_agents_name_work() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agents/{name}/worker/info' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/worker/capabilities: no token=401, no-perm=403, admin GET not 401/403
case_rest_106_get_api_v1_namespaces_namespace_agents_name_work() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agents/{name}/worker/capabilities' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/worker/models: no token=401, no-perm=403, admin GET not 401/403
case_rest_107_get_api_v1_namespaces_namespace_agents_name_work() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agents/{name}/worker/models' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/worker/quota: no token=401, no-perm=403, admin GET not 401/403
case_rest_108_get_api_v1_namespaces_namespace_agents_name_work() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agents/{name}/worker/quota' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/worker/projects: no token=401, no-perm=403, admin GET not 401/403
case_rest_109_get_api_v1_namespaces_namespace_agents_name_work() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agents/{name}/worker/projects' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/pods: no token=401, no-perm=403, admin GET not 401/403
case_rest_110_get_api_v1_namespaces_namespace_agents_name_pods() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agents/{name}/pods' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/pods/{pod}/logs: no token=401, no-perm=403, admin GET not 401/403
case_rest_111_get_api_v1_namespaces_namespace_agents_name_pods() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agents/{name}/pods/{pod}/logs' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs: no token=401, no-perm=403, admin GET not 401/403
case_rest_112_get_api_v1_namespaces_namespace_agents_name_work() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs: no token=401, no-perm=403, admin GET not 401/403
case_rest_113_post_api_v1_namespaces_namespace_agents_name_wor() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/status: no token=401, no-perm=403, admin GET not 401/403
case_rest_114_get_api_v1_namespaces_namespace_agents_name_work() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/status' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/methods: no token=401, no-perm=403, admin GET not 401/403
case_rest_115_get_api_v1_namespaces_namespace_agents_name_work() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/methods' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/status: no token=401, no-perm=403, admin GET not 401/403
case_rest_116_get_api_v1_namespaces_namespace_agents_name_work() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/status' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/start: no token=401, no-perm=403, admin GET not 401/403
case_rest_117_post_api_v1_namespaces_namespace_agents_name_wor() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/start' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/code: no token=401, no-perm=403, admin GET not 401/403
case_rest_118_post_api_v1_namespaces_namespace_agents_name_wor() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/code' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/cancel: no token=401, no-perm=403, admin GET not 401/403
case_rest_119_post_api_v1_namespaces_namespace_agents_name_wor() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/cancel' || return 1
}

# REST PUT /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials: no token=401, no-perm=403, admin GET not 401/403
case_rest_120_put_api_v1_namespaces_namespace_agents_name_work() {
  local _AUTHZ_BODY=""
  _authz_route_check PUT '/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials' || return 1
}

# REST DELETE /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials/{provider}: no token=401, no-perm=403, admin GET not 401/403
case_rest_121_delete_api_v1_namespaces_namespace_agents_name_w() {
  local _AUTHZ_BODY=""
  _authz_route_check DELETE '/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials/{provider}' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/enable: no token=401, no-perm=403, admin GET not 401/403
case_rest_122_post_api_v1_namespaces_namespace_agents_name_wor() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/enable' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/disable: no token=401, no-perm=403, admin GET not 401/403
case_rest_123_post_api_v1_namespaces_namespace_agents_name_wor() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/disable' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/worker/gc: no token=401, no-perm=403, admin GET not 401/403
case_rest_124_post_api_v1_namespaces_namespace_agents_name_wor() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agents/{name}/worker/gc' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/worker/init: no token=401, no-perm=403, admin GET not 401/403
case_rest_125_post_api_v1_namespaces_namespace_agents_name_wor() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agents/{name}/worker/init' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs/repair: no token=401, no-perm=403, admin GET not 401/403
case_rest_126_post_api_v1_namespaces_namespace_agents_name_wor() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs/repair' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/projects: no token=401, no-perm=403, admin GET not 401/403
case_rest_127_get_api_v1_namespaces_namespace_projects() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/projects' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/projects: no token=401, no-perm=403, admin GET not 401/403
case_rest_128_post_api_v1_namespaces_namespace_projects() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/projects' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/projects/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_129_get_api_v1_namespaces_namespace_projects_name() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/projects/{name}' || return 1
}

# REST PUT /api/v1/namespaces/{namespace}/projects/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_130_put_api_v1_namespaces_namespace_projects_name() {
  local _AUTHZ_BODY=""
  _authz_route_check PUT '/api/v1/namespaces/{namespace}/projects/{name}' || return 1
}

# REST PATCH /api/v1/namespaces/{namespace}/projects/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_131_patch_api_v1_namespaces_namespace_projects_name() {
  local _AUTHZ_BODY=""
  _authz_route_check PATCH '/api/v1/namespaces/{namespace}/projects/{name}' || return 1
}

# REST DELETE /api/v1/namespaces/{namespace}/projects/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_132_delete_api_v1_namespaces_namespace_projects_name() {
  local _AUTHZ_BODY=""
  _authz_route_check DELETE '/api/v1/namespaces/{namespace}/projects/{name}' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/projects/{name}/repos/{repo}/branches: no token=401, no-perm=403, admin GET not 401/403
case_rest_133_get_api_v1_namespaces_namespace_projects_name_re() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/projects/{name}/repos/{repo}/branches' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/projects/{name}/contexts/{context}: no token=401, no-perm=403, admin GET not 401/403
case_rest_134_get_api_v1_namespaces_namespace_projects_name_co() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/projects/{name}/contexts/{context}' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/teams: no token=401, no-perm=403, admin GET not 401/403
case_rest_135_post_api_v1_namespaces_namespace_teams() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/teams' || return 1
}

# REST PUT /api/v1/namespaces/{namespace}/teams/{group}: no token=401, no-perm=403, admin GET not 401/403
case_rest_136_put_api_v1_namespaces_namespace_teams_group() {
  local _AUTHZ_BODY=""
  _authz_route_check PUT '/api/v1/namespaces/{namespace}/teams/{group}' || return 1
}

# REST DELETE /api/v1/namespaces/{namespace}/teams/{group}: no token=401, no-perm=403, admin GET not 401/403
case_rest_137_delete_api_v1_namespaces_namespace_teams_group() {
  local _AUTHZ_BODY=""
  _authz_route_check DELETE '/api/v1/namespaces/{namespace}/teams/{group}' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/teams/{group}/members/{agent}/move: no token=401, no-perm=403, admin GET not 401/403
case_rest_138_post_api_v1_namespaces_namespace_teams_group_mem() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/teams/{group}/members/{agent}/move' || return 1
}

# REST GET /api/v1/schemas/{kind}: no token=401, no-perm=403, admin GET not 401/403
case_rest_139_get_api_v1_schemas_kind() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/schemas/{kind}' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/references/{kind}: no token=401, no-perm=403, admin GET not 401/403
case_rest_140_get_api_v1_namespaces_namespace_references_kind() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/references/{kind}' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/storageclasses: no token=401, no-perm=403, admin GET not 401/403
case_rest_141_get_api_v1_namespaces_namespace_storageclasses() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/storageclasses' || return 1
}

# REST GET /api/v1/a2a/v1/directory: no token=401, no-perm=403, admin GET not 401/403
case_rest_142_get_api_v1_a2a_v1_directory() {
  local _AUTHZ_BODY=""
  _authz_route_check GET /api/v1/a2a/v1/directory || return 1
}

# REST GET /api/v1/a2a/v1/audit: no token=401, no-perm=403, admin GET not 401/403
case_rest_143_get_api_v1_a2a_v1_audit() {
  local _AUTHZ_BODY=""
  _authz_route_check GET /api/v1/a2a/v1/audit || return 1
}

# REST GET /api/v1/namespaces/{namespace}/a2apolicies/: no token=401, no-perm=403, admin GET not 401/403
case_rest_144_get_api_v1_namespaces_namespace_a2apolicies() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/a2apolicies/' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/a2apolicies/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_145_get_api_v1_namespaces_namespace_a2apolicies_name() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/a2apolicies/{name}' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/a2apolicies: no token=401, no-perm=403, admin GET not 401/403
case_rest_146_post_api_v1_namespaces_namespace_a2apolicies() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/a2apolicies' || return 1
}

# REST PUT /api/v1/namespaces/{namespace}/a2apolicies/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_147_put_api_v1_namespaces_namespace_a2apolicies_name() {
  local _AUTHZ_BODY=""
  _authz_route_check PUT '/api/v1/namespaces/{namespace}/a2apolicies/{name}' || return 1
}

# REST DELETE /api/v1/namespaces/{namespace}/a2apolicies/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_148_delete_api_v1_namespaces_namespace_a2apolicies_n() {
  local _AUTHZ_BODY=""
  _authz_route_check DELETE '/api/v1/namespaces/{namespace}/a2apolicies/{name}' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/a2a/can-message: no token=401, no-perm=403, admin GET not 401/403
case_rest_149_get_api_v1_namespaces_namespace_a2a_can_message() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/a2a/can-message' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/access/roles: no token=401, no-perm=403, admin GET not 401/403
case_rest_150_get_api_v1_namespaces_namespace_access_roles() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/access/roles' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/access/discovery: no token=401, no-perm=403, admin GET not 401/403
case_rest_151_get_api_v1_namespaces_namespace_access_discovery() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/access/discovery' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/roles/: no token=401, no-perm=403, admin GET not 401/403
case_rest_152_get_api_v1_namespaces_namespace_roles() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/roles/' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/roles/: no token=401, no-perm=403, admin GET not 401/403
case_rest_153_post_api_v1_namespaces_namespace_roles() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/roles/' || return 1
}

# REST GET /api/v1/namespaces/{namespace}/roles/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_154_get_api_v1_namespaces_namespace_roles_name() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/namespaces/{namespace}/roles/{name}' || return 1
}

# REST PUT /api/v1/namespaces/{namespace}/roles/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_155_put_api_v1_namespaces_namespace_roles_name() {
  local _AUTHZ_BODY=""
  _authz_route_check PUT '/api/v1/namespaces/{namespace}/roles/{name}' || return 1
}

# REST DELETE /api/v1/namespaces/{namespace}/roles/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_156_delete_api_v1_namespaces_namespace_roles_name() {
  local _AUTHZ_BODY=""
  _authz_route_check DELETE '/api/v1/namespaces/{namespace}/roles/{name}' || return 1
}

# REST POST /api/v1/namespaces/{namespace}/roles/{name}/available: no token=401, no-perm=403, admin GET not 401/403
case_rest_157_post_api_v1_namespaces_namespace_roles_name_avai() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/namespaces/{namespace}/roles/{name}/available' || return 1
}

# REST GET /api/v1/clusterroles: no token=401, no-perm=403, admin GET not 401/403
case_rest_158_get_api_v1_clusterroles() {
  local _AUTHZ_BODY=""
  _authz_route_check GET /api/v1/clusterroles || return 1
}

# REST POST /api/v1/clusterroles: no token=401, no-perm=403, admin GET not 401/403
case_rest_159_post_api_v1_clusterroles() {
  local _AUTHZ_BODY=""
  _authz_route_check POST /api/v1/clusterroles || return 1
}

# REST GET /api/v1/clusterroles/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_160_get_api_v1_clusterroles_name() {
  local _AUTHZ_BODY=""
  _authz_route_check GET '/api/v1/clusterroles/{name}' || return 1
}

# REST PUT /api/v1/clusterroles/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_161_put_api_v1_clusterroles_name() {
  local _AUTHZ_BODY=""
  _authz_route_check PUT '/api/v1/clusterroles/{name}' || return 1
}

# REST DELETE /api/v1/clusterroles/{name}: no token=401, no-perm=403, admin GET not 401/403
case_rest_162_delete_api_v1_clusterroles_name() {
  local _AUTHZ_BODY=""
  _authz_route_check DELETE '/api/v1/clusterroles/{name}' || return 1
}

# REST POST /api/v1/clusterroles/{name}/available: no token=401, no-perm=403, admin GET not 401/403
case_rest_163_post_api_v1_clusterroles_name_available() {
  local _AUTHZ_BODY=""
  _authz_route_check POST '/api/v1/clusterroles/{name}/available' || return 1
}

