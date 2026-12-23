#!/usr/bin/env bash
# Generated REST authz matrix from internal/server/authz.go

# REST GET /api/v1/namespaces across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_011_get_api_v1_namespaces() {
  local p="/api/v1/namespaces"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/jobs across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_012_get_api_v1_jobs() {
  local p="/api/v1/jobs"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/jobs/ across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_013_get_api_v1_namespaces_namespace_jobs() {
  local p="/api/v1/namespaces/{namespace}/jobs/"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/jobs/ across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_014_post_api_v1_namespaces_namespace_jobs() {
  local p="/api/v1/namespaces/{namespace}/jobs/"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_015_get_api_v1_namespaces_namespace_jobs_name() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST PUT /api/v1/namespaces/{namespace}/jobs/{name}/access across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_016_put_api_v1_namespaces_namespace_jobs_name_access() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/access"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST DELETE /api/v1/namespaces/{namespace}/jobs/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_017_delete_api_v1_namespaces_namespace_jobs_name() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/stop across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_018_post_api_v1_namespaces_namespace_jobs_name_stop() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/stop"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/logs across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_019_get_api_v1_namespaces_namespace_jobs_name_logs() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/logs"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/session across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_020_get_api_v1_namespaces_namespace_jobs_name_sessio() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/session"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/session/messages across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_021_get_api_v1_namespaces_namespace_jobs_name_sessio() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/session/messages"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/retry across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_022_post_api_v1_namespaces_namespace_jobs_name_retry() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/retry"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/kill across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_023_post_api_v1_namespaces_namespace_jobs_name_kill() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/kill"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/commit across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_024_post_api_v1_namespaces_namespace_jobs_name_commi() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/commit"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/discard across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_025_post_api_v1_namespaces_namespace_jobs_name_disca() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/discard"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/clean across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_026_post_api_v1_namespaces_namespace_jobs_name_clean() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/clean"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/review across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_027_post_api_v1_namespaces_namespace_jobs_name_revie() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/review"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/message across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_028_post_api_v1_namespaces_namespace_jobs_name_messa() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/message"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/interrupt across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_029_post_api_v1_namespaces_namespace_jobs_name_inter() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/interrupt"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/pause across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_030_post_api_v1_namespaces_namespace_jobs_name_pause() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/pause"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/resume across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_031_post_api_v1_namespaces_namespace_jobs_name_resum() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/resume"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/unrevert across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_032_post_api_v1_namespaces_namespace_jobs_name_unrev() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/unrevert"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/compact across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_033_post_api_v1_namespaces_namespace_jobs_name_compa() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/compact"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/fork across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_034_post_api_v1_namespaces_namespace_jobs_name_fork() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/fork"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/revert across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_035_post_api_v1_namespaces_namespace_jobs_name_rever() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/revert"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/jobs/{name}/quota-override across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_036_post_api_v1_namespaces_namespace_jobs_name_quota() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/quota-override"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/export across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_037_get_api_v1_namespaces_namespace_jobs_name_export() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/export"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/diff across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_038_get_api_v1_namespaces_namespace_jobs_name_diff() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/diff"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/files across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_039_get_api_v1_namespaces_namespace_jobs_name_files() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/files"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/cat across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_040_get_api_v1_namespaces_namespace_jobs_name_cat() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/cat"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/job-log across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_041_get_api_v1_namespaces_namespace_jobs_name_job_lo() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/job-log"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/report across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_042_get_api_v1_namespaces_namespace_jobs_name_report() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/report"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/events across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_043_get_api_v1_namespaces_namespace_jobs_name_events() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/events"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/todo across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_044_get_api_v1_namespaces_namespace_jobs_name_todo() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/todo"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/jobs/{name}/permissions across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_045_get_api_v1_namespaces_namespace_jobs_name_permis() {
  local p="/api/v1/namespaces/{namespace}/jobs/{name}/permissions"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/cronjobs across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_046_get_api_v1_cronjobs() {
  local p="/api/v1/cronjobs"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/cronjobs/ across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_047_get_api_v1_namespaces_namespace_cronjobs() {
  local p="/api/v1/namespaces/{namespace}/cronjobs/"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/cronjobs/ across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_048_post_api_v1_namespaces_namespace_cronjobs() {
  local p="/api/v1/namespaces/{namespace}/cronjobs/"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/cronjobs/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_049_get_api_v1_namespaces_namespace_cronjobs_name() {
  local p="/api/v1/namespaces/{namespace}/cronjobs/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST PUT /api/v1/namespaces/{namespace}/cronjobs/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_050_put_api_v1_namespaces_namespace_cronjobs_name() {
  local p="/api/v1/namespaces/{namespace}/cronjobs/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST PATCH /api/v1/namespaces/{namespace}/cronjobs/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_051_patch_api_v1_namespaces_namespace_cronjobs_name() {
  local p="/api/v1/namespaces/{namespace}/cronjobs/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none PATCH "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm PATCH "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST DELETE /api/v1/namespaces/{namespace}/cronjobs/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_052_delete_api_v1_namespaces_namespace_cronjobs_name() {
  local p="/api/v1/namespaces/{namespace}/cronjobs/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/cronjobs/{name}/suspend across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_053_post_api_v1_namespaces_namespace_cronjobs_name_s() {
  local p="/api/v1/namespaces/{namespace}/cronjobs/{name}/suspend"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/cronjobs/{name}/resume across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_054_post_api_v1_namespaces_namespace_cronjobs_name_r() {
  local p="/api/v1/namespaces/{namespace}/cronjobs/{name}/resume"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/cronjobs/{name}/trigger across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_055_post_api_v1_namespaces_namespace_cronjobs_name_t() {
  local p="/api/v1/namespaces/{namespace}/cronjobs/{name}/trigger"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/cronjobs/{name}/history across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_056_get_api_v1_namespaces_namespace_cronjobs_name_hi() {
  local p="/api/v1/namespaces/{namespace}/cronjobs/{name}/history"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/agenttemplates across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_057_get_api_v1_agenttemplates() {
  local p="/api/v1/agenttemplates"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agenttemplates/ across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_058_get_api_v1_namespaces_namespace_agenttemplates() {
  local p="/api/v1/namespaces/{namespace}/agenttemplates/"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agenttemplates/ across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_059_post_api_v1_namespaces_namespace_agenttemplates() {
  local p="/api/v1/namespaces/{namespace}/agenttemplates/"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agenttemplates/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_060_get_api_v1_namespaces_namespace_agenttemplates_n() {
  local p="/api/v1/namespaces/{namespace}/agenttemplates/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST PUT /api/v1/namespaces/{namespace}/agenttemplates/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_061_put_api_v1_namespaces_namespace_agenttemplates_n() {
  local p="/api/v1/namespaces/{namespace}/agenttemplates/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST PATCH /api/v1/namespaces/{namespace}/agenttemplates/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_062_patch_api_v1_namespaces_namespace_agenttemplates() {
  local p="/api/v1/namespaces/{namespace}/agenttemplates/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none PATCH "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm PATCH "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST DELETE /api/v1/namespaces/{namespace}/agenttemplates/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_063_delete_api_v1_namespaces_namespace_agenttemplate() {
  local p="/api/v1/namespaces/{namespace}/agenttemplates/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agenttemplates/{name}/contexts/{context} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_064_get_api_v1_namespaces_namespace_agenttemplates_n() {
  local p="/api/v1/namespaces/{namespace}/agenttemplates/{name}/contexts/{context}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/agentsessions across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_065_get_api_v1_agentsessions() {
  local p="/api/v1/agentsessions"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agentsessions/ across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_066_get_api_v1_namespaces_namespace_agentsessions() {
  local p="/api/v1/namespaces/{namespace}/agentsessions/"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agentsessions/ across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_067_post_api_v1_namespaces_namespace_agentsessions() {
  local p="/api/v1/namespaces/{namespace}/agentsessions/"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agentsessions/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_068_get_api_v1_namespaces_namespace_agentsessions_na() {
  local p="/api/v1/namespaces/{namespace}/agentsessions/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST PATCH /api/v1/namespaces/{namespace}/agentsessions/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_069_patch_api_v1_namespaces_namespace_agentsessions_() {
  local p="/api/v1/namespaces/{namespace}/agentsessions/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none PATCH "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm PATCH "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST PUT /api/v1/namespaces/{namespace}/agentsessions/{name}/access across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_070_put_api_v1_namespaces_namespace_agentsessions_na() {
  local p="/api/v1/namespaces/{namespace}/agentsessions/{name}/access"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST DELETE /api/v1/namespaces/{namespace}/agentsessions/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_071_delete_api_v1_namespaces_namespace_agentsessions() {
  local p="/api/v1/namespaces/{namespace}/agentsessions/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agentsessions/{name}/start across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_072_post_api_v1_namespaces_namespace_agentsessions_n() {
  local p="/api/v1/namespaces/{namespace}/agentsessions/{name}/start"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agentsessions/{name}/stop across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_073_post_api_v1_namespaces_namespace_agentsessions_n() {
  local p="/api/v1/namespaces/{namespace}/agentsessions/{name}/stop"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agentsessions/{name}/restart across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_074_post_api_v1_namespaces_namespace_agentsessions_n() {
  local p="/api/v1/namespaces/{namespace}/agentsessions/{name}/restart"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agentsessions/{name}/log across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_075_get_api_v1_namespaces_namespace_agentsessions_na() {
  local p="/api/v1/namespaces/{namespace}/agentsessions/{name}/log"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agentsessions/{name}/message across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_076_post_api_v1_namespaces_namespace_agentsessions_n() {
  local p="/api/v1/namespaces/{namespace}/agentsessions/{name}/message"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agentsessions/{name}/terminal across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_077_get_api_v1_namespaces_namespace_agentsessions_na() {
  local p="/api/v1/namespaces/{namespace}/agentsessions/{name}/terminal"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/teams/ across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_078_get_api_v1_namespaces_namespace_teams() {
  local p="/api/v1/namespaces/{namespace}/teams/"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/teams/{group} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_079_get_api_v1_namespaces_namespace_teams_group() {
  local p="/api/v1/namespaces/{namespace}/teams/{group}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/config across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_080_get_api_v1_config() {
  local p="/api/v1/config"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST PUT /api/v1/config across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_081_put_api_v1_config() {
  local p="/api/v1/config"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST PATCH /api/v1/config across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_082_patch_api_v1_config() {
  local p="/api/v1/config"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none PATCH "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm PATCH "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/system/logs across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_083_get_api_v1_system_logs() {
  local p="/api/v1/system/logs"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/system/logs/{pod} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_084_get_api_v1_system_logs_pod() {
  local p="/api/v1/system/logs/{pod}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/registries across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_085_get_api_v1_registries() {
  local p="/api/v1/registries"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/registries/ across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_086_get_api_v1_namespaces_namespace_registries() {
  local p="/api/v1/namespaces/{namespace}/registries/"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/registries/ across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_087_post_api_v1_namespaces_namespace_registries() {
  local p="/api/v1/namespaces/{namespace}/registries/"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/registries/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_088_get_api_v1_namespaces_namespace_registries_name() {
  local p="/api/v1/namespaces/{namespace}/registries/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST PUT /api/v1/namespaces/{namespace}/registries/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_089_put_api_v1_namespaces_namespace_registries_name() {
  local p="/api/v1/namespaces/{namespace}/registries/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST PATCH /api/v1/namespaces/{namespace}/registries/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_090_patch_api_v1_namespaces_namespace_registries_nam() {
  local p="/api/v1/namespaces/{namespace}/registries/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none PATCH "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm PATCH "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST DELETE /api/v1/namespaces/{namespace}/registries/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_091_delete_api_v1_namespaces_namespace_registries_na() {
  local p="/api/v1/namespaces/{namespace}/registries/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/agents across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_092_get_api_v1_agents() {
  local p="/api/v1/agents"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agents/ across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_093_get_api_v1_namespaces_namespace_agents() {
  local p="/api/v1/namespaces/{namespace}/agents/"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agents/ across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_094_post_api_v1_namespaces_namespace_agents() {
  local p="/api/v1/namespaces/{namespace}/agents/"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_095_get_api_v1_namespaces_namespace_agents_name() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/contexts/{context} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_096_get_api_v1_namespaces_namespace_agents_name_cont() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/contexts/{context}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST PUT /api/v1/namespaces/{namespace}/agents/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_097_put_api_v1_namespaces_namespace_agents_name() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST PATCH /api/v1/namespaces/{namespace}/agents/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_098_patch_api_v1_namespaces_namespace_agents_name() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none PATCH "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm PATCH "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST PUT /api/v1/namespaces/{namespace}/agents/{name}/access across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_099_put_api_v1_namespaces_namespace_agents_name_acce() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/access"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST DELETE /api/v1/namespaces/{namespace}/agents/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_100_delete_api_v1_namespaces_namespace_agents_name() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/suspend across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_101_post_api_v1_namespaces_namespace_agents_name_sus() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/suspend"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/resume across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_102_post_api_v1_namespaces_namespace_agents_name_res() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/resume"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/update-now across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_103_post_api_v1_namespaces_namespace_agents_name_upd() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/update-now"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/share across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_104_get_api_v1_namespaces_namespace_agents_name_shar() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/share"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/share across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_105_post_api_v1_namespaces_namespace_agents_name_sha() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/share"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST DELETE /api/v1/namespaces/{namespace}/agents/{name}/share across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_106_delete_api_v1_namespaces_namespace_agents_name_s() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/share"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/terminal across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_107_get_api_v1_namespaces_namespace_agents_name_term() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/terminal"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/quota across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_108_get_api_v1_namespaces_namespace_agents_name_quot() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/quota"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/quota/refresh across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_109_post_api_v1_namespaces_namespace_agents_name_quo() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/quota/refresh"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/worker/info across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_110_get_api_v1_namespaces_namespace_agents_name_work() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/info"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/worker/capabilities across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_111_get_api_v1_namespaces_namespace_agents_name_work() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/capabilities"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/worker/models across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_112_get_api_v1_namespaces_namespace_agents_name_work() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/models"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/worker/logs across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_113_get_api_v1_namespaces_namespace_agents_name_work() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/logs"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/worker/quota across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_114_get_api_v1_namespaces_namespace_agents_name_work() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/quota"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/worker/projects across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_115_get_api_v1_namespaces_namespace_agents_name_work() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/projects"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/pods across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_116_get_api_v1_namespaces_namespace_agents_name_pods() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/pods"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/pods/{pod}/logs across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_117_get_api_v1_namespaces_namespace_agents_name_pods() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/pods/{pod}/logs"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_118_get_api_v1_namespaces_namespace_agents_name_work() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_119_post_api_v1_namespaces_namespace_agents_name_wor() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/status across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_120_get_api_v1_namespaces_namespace_agents_name_work() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/status"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/methods across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_121_get_api_v1_namespaces_namespace_agents_name_work() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/methods"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/status across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_122_get_api_v1_namespaces_namespace_agents_name_work() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/status"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/start across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_123_post_api_v1_namespaces_namespace_agents_name_wor() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/start"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/code across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_124_post_api_v1_namespaces_namespace_agents_name_wor() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/code"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/cancel across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_125_post_api_v1_namespaces_namespace_agents_name_wor() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/cancel"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST PUT /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_126_put_api_v1_namespaces_namespace_agents_name_work() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST DELETE /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials/{provider} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_127_delete_api_v1_namespaces_namespace_agents_name_w() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials/{provider}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/enable across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_128_post_api_v1_namespaces_namespace_agents_name_wor() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/enable"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/disable across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_129_post_api_v1_namespaces_namespace_agents_name_wor() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/disable"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/worker/gc across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_130_post_api_v1_namespaces_namespace_agents_name_wor() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/gc"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/worker/init across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_131_post_api_v1_namespaces_namespace_agents_name_wor() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/init"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs/repair across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_132_post_api_v1_namespaces_namespace_agents_name_wor() {
  local p="/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs/repair"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/projects across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_133_get_api_v1_namespaces_namespace_projects() {
  local p="/api/v1/namespaces/{namespace}/projects"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/projects across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_134_post_api_v1_namespaces_namespace_projects() {
  local p="/api/v1/namespaces/{namespace}/projects"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/projects/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_135_get_api_v1_namespaces_namespace_projects_name() {
  local p="/api/v1/namespaces/{namespace}/projects/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST PUT /api/v1/namespaces/{namespace}/projects/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_136_put_api_v1_namespaces_namespace_projects_name() {
  local p="/api/v1/namespaces/{namespace}/projects/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST PATCH /api/v1/namespaces/{namespace}/projects/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_137_patch_api_v1_namespaces_namespace_projects_name() {
  local p="/api/v1/namespaces/{namespace}/projects/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none PATCH "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm PATCH "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST DELETE /api/v1/namespaces/{namespace}/projects/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_138_delete_api_v1_namespaces_namespace_projects_name() {
  local p="/api/v1/namespaces/{namespace}/projects/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/projects/{name}/repos/{repo}/branches across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_139_get_api_v1_namespaces_namespace_projects_name_re() {
  local p="/api/v1/namespaces/{namespace}/projects/{name}/repos/{repo}/branches"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/projects/{name}/contexts/{context} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_140_get_api_v1_namespaces_namespace_projects_name_co() {
  local p="/api/v1/namespaces/{namespace}/projects/{name}/contexts/{context}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/teams across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_141_post_api_v1_namespaces_namespace_teams() {
  local p="/api/v1/namespaces/{namespace}/teams"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST PUT /api/v1/namespaces/{namespace}/teams/{group} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_142_put_api_v1_namespaces_namespace_teams_group() {
  local p="/api/v1/namespaces/{namespace}/teams/{group}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST DELETE /api/v1/namespaces/{namespace}/teams/{group} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_143_delete_api_v1_namespaces_namespace_teams_group() {
  local p="/api/v1/namespaces/{namespace}/teams/{group}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/teams/{group}/members/{agent}/move across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_144_post_api_v1_namespaces_namespace_teams_group_mem() {
  local p="/api/v1/namespaces/{namespace}/teams/{group}/members/{agent}/move"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/schemas/{kind} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_145_get_api_v1_schemas_kind() {
  local p="/api/v1/schemas/{kind}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/references/{kind} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_146_get_api_v1_namespaces_namespace_references_kind() {
  local p="/api/v1/namespaces/{namespace}/references/{kind}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/a2a/v1/directory across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_147_get_api_v1_a2a_v1_directory() {
  local p="/api/v1/a2a/v1/directory"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/a2a/v1/audit across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_148_get_api_v1_a2a_v1_audit() {
  local p="/api/v1/a2a/v1/audit"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/a2apolicies/ across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_149_get_api_v1_namespaces_namespace_a2apolicies() {
  local p="/api/v1/namespaces/{namespace}/a2apolicies/"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/a2apolicies/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_150_get_api_v1_namespaces_namespace_a2apolicies_name() {
  local p="/api/v1/namespaces/{namespace}/a2apolicies/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST POST /api/v1/namespaces/{namespace}/a2apolicies across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_151_post_api_v1_namespaces_namespace_a2apolicies() {
  local p="/api/v1/namespaces/{namespace}/a2apolicies"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm POST "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST PUT /api/v1/namespaces/{namespace}/a2apolicies/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_152_put_api_v1_namespaces_namespace_a2apolicies_name() {
  local p="/api/v1/namespaces/{namespace}/a2apolicies/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm PUT "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST DELETE /api/v1/namespaces/{namespace}/a2apolicies/{name} across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_153_delete_api_v1_namespaces_namespace_a2apolicies_n() {
  local p="/api/v1/namespaces/{namespace}/a2apolicies/{name}"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm DELETE "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/a2a/can-message across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_154_get_api_v1_namespaces_namespace_a2a_can_message() {
  local p="/api/v1/namespaces/{namespace}/a2a/can-message"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/access/roles across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_155_get_api_v1_namespaces_namespace_access_roles() {
  local p="/api/v1/namespaces/{namespace}/access/roles"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

# REST GET /api/v1/namespaces/{namespace}/access/discovery across roles (none=401, no-perm=403, admin=2xx/4xx)
case_rest_156_get_api_v1_namespaces_namespace_access_discovery() {
  local p="/api/v1/namespaces/{namespace}/access/discovery"
  p="${p//\{ns\}/$STRESS_NS}"
  p="${p//\{namespace\}/$STRESS_NS}"
  p="${p//\{name\}/stress-worker}"
  p="${p//\{id\}/stress-job-simple}"
  rest_call none GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "401 404" "unauth"; fi
  rest_call no-perm GET "$p"
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then assert_http_in "403 404" "no-perm"; fi
}

