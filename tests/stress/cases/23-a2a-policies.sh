#!/usr/bin/env bash
# Stress/API test for A2APolicy REST CRUD (M7).
set -euo pipefail

: "${SERVER_URL:?SERVER_URL must be set}"
: "${NAMESPACE:=default}"

AUTH_HEADER=()
if [[ -n "${KUBEADP_TOKEN:-}" ]]; then
  AUTH_HEADER=(-H "Authorization: Bearer ${KUBEADP_TOKEN}")
fi

POLICY_NAME="stress-a2a-policy-$$"
BASE="${SERVER_URL%/}/api/v1/namespaces/${NAMESPACE}/a2apolicies"

# Create
curl -fsS "${AUTH_HEADER[@]}" -H "Content-Type: application/json" -X POST "${BASE}" \
  -d "{\"name\":\"${POLICY_NAME}\",\"spec\":{\"rules\":[{\"name\":\"allow-send\",\"effect\":\"Allow\",\"actions\":[\"send\"]}]}}" \
  >/dev/null

# List
curl -fsS "${AUTH_HEADER[@]}" "${BASE}" | grep -q "${POLICY_NAME}"

# Get
curl -fsS "${AUTH_HEADER[@]}" "${BASE}/${POLICY_NAME}" | grep -q "${POLICY_NAME}"

# Update
curl -fsS "${AUTH_HEADER[@]}" -H "Content-Type: application/json" -X PUT "${BASE}/${POLICY_NAME}" \
  -d "{\"spec\":{\"rules\":[{\"name\":\"allow-send-reply\",\"effect\":\"Allow\",\"actions\":[\"send\",\"reply\"]}]}}" \
  | grep -q "allow-send-reply"

# Delete
curl -fsS "${AUTH_HEADER[@]}" -X DELETE "${BASE}/${POLICY_NAME}" >/dev/null
echo "23-a2a-policies: PASS"
