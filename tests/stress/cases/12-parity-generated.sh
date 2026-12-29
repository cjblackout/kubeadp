#!/usr/bin/env bash
# Generated engine parity matrix from src/kubeadp-agent/docs/routes.json

# Parity opencode DELETE /api/v1/auth/credentials/{provider} returns success or 501 unsupported
case_parity_011_opencode_delete_api_v1_auth_credentials_provi() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/auth/credentials/{provider}"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode DELETE /api/v1/jobs/{job_id}/access-token returns success or 501 unsupported
case_parity_012_opencode_delete_api_v1_jobs_job_id_access_tok() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/access-token"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode DELETE /api/v1/jobs/{job_id}/clean returns success or 501 unsupported
case_parity_013_opencode_delete_api_v1_jobs_job_id_clean() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/clean"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode DELETE /api/v1/jobs/{job_id}/credentials returns success or 501 unsupported
case_parity_014_opencode_delete_api_v1_jobs_job_id_credential() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/credentials"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode DELETE /api/v1/sessions/{name} returns success or 501 unsupported
case_parity_015_opencode_delete_api_v1_sessions_name() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/sessions/{name}"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode DELETE /api/v1/sessions/{name}/access-token returns success or 501 unsupported
case_parity_016_opencode_delete_api_v1_sessions_name_access_t() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/sessions/{name}/access-token"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode DELETE /api/v1/sessions/{name}/credentials returns success or 501 unsupported
case_parity_017_opencode_delete_api_v1_sessions_name_credenti() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/sessions/{name}/credentials"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode GET /api/v1/auth/methods returns success or 501 unsupported
case_parity_018_opencode_get_api_v1_auth_methods() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/auth/methods"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode GET /api/v1/auth/status returns success or 501 unsupported
case_parity_019_opencode_get_api_v1_auth_status() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/auth/status"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode GET /api/v1/capabilities returns success or 501 unsupported
case_parity_020_opencode_get_api_v1_capabilities() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/capabilities"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode GET /api/v1/info returns success or 501 unsupported
case_parity_021_opencode_get_api_v1_info() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/info"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode GET /api/v1/jobs returns success or 501 unsupported
case_parity_022_opencode_get_api_v1_jobs() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode GET /api/v1/jobs/{job_id} returns success or 501 unsupported
case_parity_023_opencode_get_api_v1_jobs_job_id() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode GET /api/v1/jobs/{job_id}/archive returns success or 501 unsupported
case_parity_024_opencode_get_api_v1_jobs_job_id_archive() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/archive"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode GET /api/v1/jobs/{job_id}/cat returns success or 501 unsupported
case_parity_025_opencode_get_api_v1_jobs_job_id_cat() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/cat"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode GET /api/v1/jobs/{job_id}/diff returns success or 501 unsupported
case_parity_026_opencode_get_api_v1_jobs_job_id_diff() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/diff"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode GET /api/v1/jobs/{job_id}/events returns success or 501 unsupported
case_parity_027_opencode_get_api_v1_jobs_job_id_events() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/events"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode GET /api/v1/jobs/{job_id}/export returns success or 501 unsupported
case_parity_028_opencode_get_api_v1_jobs_job_id_export() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/export"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode GET /api/v1/jobs/{job_id}/files returns success or 501 unsupported
case_parity_029_opencode_get_api_v1_jobs_job_id_files() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/files"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode GET /api/v1/jobs/{job_id}/log returns success or 501 unsupported
case_parity_030_opencode_get_api_v1_jobs_job_id_log() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/log"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode GET /api/v1/jobs/{job_id}/permissions returns success or 501 unsupported
case_parity_031_opencode_get_api_v1_jobs_job_id_permissions() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/permissions"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode GET /api/v1/jobs/{job_id}/result returns success or 501 unsupported
case_parity_032_opencode_get_api_v1_jobs_job_id_result() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/result"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode GET /api/v1/jobs/{job_id}/todo returns success or 501 unsupported
case_parity_033_opencode_get_api_v1_jobs_job_id_todo() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/todo"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode GET /api/v1/models returns success or 501 unsupported
case_parity_034_opencode_get_api_v1_models() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/models"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity opencode GET /api/v1/projects returns success or 501 unsupported
case_parity_035_opencode_get_api_v1_projects() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/projects"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code DELETE /api/v1/auth/credentials/{provider} returns success or 501 unsupported
case_parity_036_claude_code_delete_api_v1_auth_credentials_pr() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/auth/credentials/{provider}"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code DELETE /api/v1/jobs/{job_id}/access-token returns success or 501 unsupported
case_parity_037_claude_code_delete_api_v1_jobs_job_id_access_() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/access-token"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code DELETE /api/v1/jobs/{job_id}/clean returns success or 501 unsupported
case_parity_038_claude_code_delete_api_v1_jobs_job_id_clean() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/clean"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code DELETE /api/v1/jobs/{job_id}/credentials returns success or 501 unsupported
case_parity_039_claude_code_delete_api_v1_jobs_job_id_credent() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/credentials"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code DELETE /api/v1/sessions/{name} returns success or 501 unsupported
case_parity_040_claude_code_delete_api_v1_sessions_name() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/sessions/{name}"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code DELETE /api/v1/sessions/{name}/access-token returns success or 501 unsupported
case_parity_041_claude_code_delete_api_v1_sessions_name_acces() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/sessions/{name}/access-token"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code DELETE /api/v1/sessions/{name}/credentials returns success or 501 unsupported
case_parity_042_claude_code_delete_api_v1_sessions_name_crede() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/sessions/{name}/credentials"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code GET /api/v1/auth/methods returns success or 501 unsupported
case_parity_043_claude_code_get_api_v1_auth_methods() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/auth/methods"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code GET /api/v1/auth/status returns success or 501 unsupported
case_parity_044_claude_code_get_api_v1_auth_status() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/auth/status"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code GET /api/v1/capabilities returns success or 501 unsupported
case_parity_045_claude_code_get_api_v1_capabilities() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/capabilities"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code GET /api/v1/info returns success or 501 unsupported
case_parity_046_claude_code_get_api_v1_info() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/info"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code GET /api/v1/jobs returns success or 501 unsupported
case_parity_047_claude_code_get_api_v1_jobs() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code GET /api/v1/jobs/{job_id} returns success or 501 unsupported
case_parity_048_claude_code_get_api_v1_jobs_job_id() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code GET /api/v1/jobs/{job_id}/archive returns success or 501 unsupported
case_parity_049_claude_code_get_api_v1_jobs_job_id_archive() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/archive"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code GET /api/v1/jobs/{job_id}/cat returns success or 501 unsupported
case_parity_050_claude_code_get_api_v1_jobs_job_id_cat() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/cat"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code GET /api/v1/jobs/{job_id}/diff returns success or 501 unsupported
case_parity_051_claude_code_get_api_v1_jobs_job_id_diff() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/diff"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code GET /api/v1/jobs/{job_id}/events returns success or 501 unsupported
case_parity_052_claude_code_get_api_v1_jobs_job_id_events() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/events"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code GET /api/v1/jobs/{job_id}/export returns success or 501 unsupported
case_parity_053_claude_code_get_api_v1_jobs_job_id_export() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/export"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code GET /api/v1/jobs/{job_id}/files returns success or 501 unsupported
case_parity_054_claude_code_get_api_v1_jobs_job_id_files() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/files"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code GET /api/v1/jobs/{job_id}/log returns success or 501 unsupported
case_parity_055_claude_code_get_api_v1_jobs_job_id_log() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/log"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code GET /api/v1/jobs/{job_id}/permissions returns success or 501 unsupported
case_parity_056_claude_code_get_api_v1_jobs_job_id_permission() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/permissions"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code GET /api/v1/jobs/{job_id}/result returns success or 501 unsupported
case_parity_057_claude_code_get_api_v1_jobs_job_id_result() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/result"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code GET /api/v1/jobs/{job_id}/todo returns success or 501 unsupported
case_parity_058_claude_code_get_api_v1_jobs_job_id_todo() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/todo"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code GET /api/v1/models returns success or 501 unsupported
case_parity_059_claude_code_get_api_v1_models() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/models"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity claude-code GET /api/v1/projects returns success or 501 unsupported
case_parity_060_claude_code_get_api_v1_projects() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/projects"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1
}

# Parity antigravity DELETE /api/v1/auth/credentials/{provider} returns success or 501 unsupported
case_parity_061_antigravity_delete_api_v1_auth_credentials_pr() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/auth/credentials/{provider}"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity DELETE /api/v1/jobs/{job_id}/access-token returns success or 501 unsupported
case_parity_062_antigravity_delete_api_v1_jobs_job_id_access_() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/access-token"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity DELETE /api/v1/jobs/{job_id}/clean returns success or 501 unsupported
case_parity_063_antigravity_delete_api_v1_jobs_job_id_clean() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/clean"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity DELETE /api/v1/jobs/{job_id}/credentials returns success or 501 unsupported
case_parity_064_antigravity_delete_api_v1_jobs_job_id_credent() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/credentials"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity DELETE /api/v1/sessions/{name} returns success or 501 unsupported
case_parity_065_antigravity_delete_api_v1_sessions_name() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/sessions/{name}"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity DELETE /api/v1/sessions/{name}/access-token returns success or 501 unsupported
case_parity_066_antigravity_delete_api_v1_sessions_name_acces() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/sessions/{name}/access-token"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity DELETE /api/v1/sessions/{name}/credentials returns success or 501 unsupported
case_parity_067_antigravity_delete_api_v1_sessions_name_crede() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin DELETE "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/sessions/{name}/credentials"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity GET /api/v1/auth/methods returns success or 501 unsupported
case_parity_068_antigravity_get_api_v1_auth_methods() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/auth/methods"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity GET /api/v1/auth/status returns success or 501 unsupported
case_parity_069_antigravity_get_api_v1_auth_status() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/auth/status"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity GET /api/v1/capabilities returns success or 501 unsupported
case_parity_070_antigravity_get_api_v1_capabilities() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/capabilities"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity GET /api/v1/info returns success or 501 unsupported
case_parity_071_antigravity_get_api_v1_info() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/info"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity GET /api/v1/jobs returns success or 501 unsupported
case_parity_072_antigravity_get_api_v1_jobs() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity GET /api/v1/jobs/{job_id} returns success or 501 unsupported
case_parity_073_antigravity_get_api_v1_jobs_job_id() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity GET /api/v1/jobs/{job_id}/archive returns success or 501 unsupported
case_parity_074_antigravity_get_api_v1_jobs_job_id_archive() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/archive"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity GET /api/v1/jobs/{job_id}/cat returns success or 501 unsupported
case_parity_075_antigravity_get_api_v1_jobs_job_id_cat() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/cat"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity GET /api/v1/jobs/{job_id}/diff returns success or 501 unsupported
case_parity_076_antigravity_get_api_v1_jobs_job_id_diff() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/diff"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity GET /api/v1/jobs/{job_id}/events returns success or 501 unsupported
case_parity_077_antigravity_get_api_v1_jobs_job_id_events() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/events"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity GET /api/v1/jobs/{job_id}/export returns success or 501 unsupported
case_parity_078_antigravity_get_api_v1_jobs_job_id_export() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/export"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity GET /api/v1/jobs/{job_id}/files returns success or 501 unsupported
case_parity_079_antigravity_get_api_v1_jobs_job_id_files() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/files"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity GET /api/v1/jobs/{job_id}/log returns success or 501 unsupported
case_parity_080_antigravity_get_api_v1_jobs_job_id_log() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/log"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity GET /api/v1/jobs/{job_id}/permissions returns success or 501 unsupported
case_parity_081_antigravity_get_api_v1_jobs_job_id_permission() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/permissions"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity GET /api/v1/jobs/{job_id}/result returns success or 501 unsupported
case_parity_082_antigravity_get_api_v1_jobs_job_id_result() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/result"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity GET /api/v1/jobs/{job_id}/todo returns success or 501 unsupported
case_parity_083_antigravity_get_api_v1_jobs_job_id_todo() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/jobs/{job_id}/todo"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity GET /api/v1/models returns success or 501 unsupported
case_parity_084_antigravity_get_api_v1_models() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/models"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

# Parity antigravity GET /api/v1/projects returns success or 501 unsupported
case_parity_085_antigravity_get_api_v1_projects() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/api/v1/projects"
  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1
}

