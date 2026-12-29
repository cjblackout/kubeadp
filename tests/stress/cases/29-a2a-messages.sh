#!/usr/bin/env bash
# Area K: A2A message delivery through the operator — POST
# /api/v1/a2a/v1/messages is the server-side relay that checks the run belongs
# to the calling Agent, applies policy, stamps the sender, writes audit and
# delivers to the receiving Agent's worker over POST /api/v1/a2a/deliver.
#
# The sender authenticates with a kubeadp-mesh ServiceAccount token projected
# into an Agent pod (the operator derives the sending run and Agent from the
# TokenReview pod-name/pod-uid extras). A bare --audience token is not bound to
# an Agent pod and therefore has no sender principal. No user or anonymous
# caller may post a message. These make up the production-exercisable contract
# of the route.

# The messages route is mesh-only — anonymous and any user token are
# refused; a kubeadp-mesh token without an Agent pod has no sender principal.
case_messages_01_mesh_only() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local body='{"messageId":"stress-msg-1","from":{"kind":"job","name":"stress-job"},"to":{"namespace":"'${STRESS_NS}'","agent":"stress-worker","kind":"job","name":"stress-job"},"text":"hello"}'
  rest_call none POST "/api/v1/a2a/v1/messages" "$body"
  assert_http_status "401" "unauthenticated message post is rejected" || return 1
  rest_call viewer POST "/api/v1/a2a/v1/messages" "$body"
  assert_http_status "401" "user-token message post is rejected (mesh only)" || return 1
  rest_call admin POST "/api/v1/a2a/v1/messages" "$body"
  assert_http_status "401" "admin user-token message post is rejected (mesh only)" || return 1
}

# A kubeadp-mesh audience token that is not bound to an Agent pod is
# refused 403 — the sender identity is derived from the pod the token is bound
# to, so a bare --audience token has no principal.
case_messages_02_mesh_without_agent_pod_rejected() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local mesh_token
  mesh_token="$(kctl -n "$STRESS_NS" create token stress-viewer --audience=kubeadp-mesh --duration=10m 2>/dev/null || true)"
  if [[ -z "$mesh_token" ]]; then
    fail_case "mesh audience token created" "empty" "kubectl create token --audience failed" || return 1
  fi
  local body='{"messageId":"stress-msg-2","from":{"kind":"job","name":"stress-job"},"to":{"namespace":"'${STRESS_NS}'","agent":"stress-worker","kind":"job","name":"stress-job"},"text":"hello"}'
  local status
  status="$(curl -s -o /dev/null -w '%{http_code}' -X POST "${STRESS_BASE_URL}/api/v1/a2a/v1/messages" \
    -H "Authorization: Bearer ${mesh_token}" -H 'Content-Type: application/json' \
    --data-binary "$body" 2>/dev/null || true)"
  assert_contains "$status" "403" "mesh token without an agent pod is forbidden" || return 1
}
