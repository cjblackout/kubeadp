#!/usr/bin/env bash
# Assertion helpers with clear failure messages (case id, expected, actual, reproduce).

fail_case() {
  local expected="$1" actual="$2" reproduce="${3:-see case $CURRENT_CASE_ID}"
  CASE_FAIL_REASON="[${CURRENT_CASE_ID}] expected=${expected} | actual=${actual} | reproduce=${reproduce}"
  return 1
}

assert_eq() {
  local expected="$1" actual="$2" msg="${3:-value mismatch}"
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  if [[ "$expected" != "$actual" ]]; then
    fail_case "$expected" "$actual" "$msg"
  fi
}

assert_ne() {
  local unexpected="$1" actual="$2" msg="${3:-unexpected value}"
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  if [[ "$unexpected" == "$actual" ]]; then
    fail_case "not $unexpected" "$actual" "$msg"
  fi
}

assert_contains() {
  local haystack="$1" needle="$2" msg="${3:-substring missing}"
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  if [[ "$haystack" != *"$needle"* ]]; then
    fail_case "contains '$needle'" "${haystack:0:200}" "$msg"
  fi
}

assert_not_contains() {
  local haystack="$1" needle="$2" msg="${3:-forbidden substring present}"
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  if [[ "$haystack" == *"$needle"* ]]; then
    fail_case "does not contain '$needle'" "${haystack:0:200}" "$msg"
  fi
}

assert_http_status() {
  local expected="$1" msg="${2:-HTTP status check}"
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  if [[ "$REST_STATUS" != "$expected" ]]; then
    fail_case "HTTP $expected" "HTTP $REST_STATUS (${REST_BODY:0:180})" "$msg"
  fi
}

assert_http_in() {
  local allowed="$1" msg="${2:-HTTP status in ($1)}"
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  local code
  for code in $allowed; do
    [[ "$REST_STATUS" == "$code" ]] && return 0
  done
  fail_case "HTTP in ($allowed)" "HTTP $REST_STATUS (${REST_BODY:0:180})" "$msg"
}

assert_jq() {
  local json="$1" expr="$2" msg="${3:-jq assertion: $expr}"
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  if ! echo "$json" | jq -e "$expr" >/dev/null 2>&1; then
    fail_case "jq '$expr' true" "${json:0:200}" "$msg"
  fi
}
