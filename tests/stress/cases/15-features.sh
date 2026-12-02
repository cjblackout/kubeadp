#!/usr/bin/env bash
# Area O: Features matrix (KA-91: GET /api/v1/features reflects config)

# KA-91: GET /api/v1/features returns expected feature flags for current config
case_features_01_get_features() {
  rest_call admin GET "/api/v1/features"
  assert_http_status "200" "GET /api/v1/features" || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    assert_jq "$REST_BODY" '.features != null' "features object present" || return 1
  fi
}

# KA-91: GET /api/v1/features?agent=stress-worker returns worker-specific capabilities
case_features_02_worker_capabilities() {
  rest_call admin GET "/api/v1/features?namespace=${STRESS_NS}&agent=stress-worker"
  assert_http_status "200" "GET /api/v1/features for worker" || return 1
}
