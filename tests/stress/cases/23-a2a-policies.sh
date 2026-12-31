#!/usr/bin/env bash
# Area W: A2APolicy REST CRUD.

# Create, list, get, update, and delete an A2APolicy via REST API
case_a2apolicies_01_crud() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local policy_name="stress-a2a-policy-$$"
  local base="/api/v1/namespaces/${STRESS_NS}/a2apolicies"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_register "rest_call admin DELETE '${base}/${policy_name}' >/dev/null 2>&1 || true"

  # Create
  rest_call admin POST "$base" "{\"name\":\"${policy_name}\",\"spec\":{\"rules\":[{\"name\":\"allow-send\",\"effect\":\"Allow\",\"actions\":[\"send\"]}]}}"
  assert_http_status "201" "create a2apolicy returns 201" || return 1

  # List
  rest_call admin GET "$base"
  assert_http_status "200" "list a2apolicies returns 200" || return 1
  assert_contains "$REST_BODY" "$policy_name" "list contains created a2apolicy" || return 1

  # Get
  rest_call admin GET "${base}/${policy_name}"
  assert_http_status "200" "get a2apolicy returns 200" || return 1
  assert_contains "$REST_BODY" "$policy_name" "get returns created a2apolicy" || return 1

  # Update
  rest_call admin PUT "${base}/${policy_name}" "{\"spec\":{\"rules\":[{\"name\":\"allow-send-reply\",\"effect\":\"Allow\",\"actions\":[\"send\",\"reply\"]}]}}"
  assert_http_status "200" "update a2apolicy returns 200" || return 1
  assert_contains "$REST_BODY" "allow-send-reply" "update persisted new rule" || return 1

  # Delete
  rest_call admin DELETE "${base}/${policy_name}"
  assert_http_status "204" "delete a2apolicy returns 204" || return 1
}

# The a2apolicies CRD has no printer column with a JSONPath Kubernetes cannot
# evaluate (kubectl renders such a column empty for every policy)
case_a2apolicies_02_printer_columns_valid() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  local cols
  cols="$(kctl get crd a2apolicies.kubeadp.io -o json | jq -r '[.spec.versions[] | .additionalPrinterColumns[]? | .jsonPath] | join(" ")')" || return 1
  assert_not_contains "$cols" "rules.length" \
    "no printer column uses .spec.rules.length (unsupported by JSONPath)" || return 1
}

# The server answers "Can A message B?" with the rules that decide real messages
case_a2apolicies_03_can_message() {
  cleanup_init
  trap cleanup_run RETURN
  ensure_mock_llm && ensure_worker_agent "stress-worker" || return $?
  local base="/api/v1/namespaces/${STRESS_NS}" name="stress-can-message"
  cleanup_register "rest_call admin DELETE '${base}/a2apolicies/${name}' >/dev/null 2>&1 || true"
  rest_call admin GET "${base}/a2a/can-message?from=stress-worker&to=nobody"
  assert_http_status "200" "ask about an unknown receiver" || return 1
  [[ "$STRESS_DRY_RUN" == "1" ]] || assert_contains "$REST_BODY" "unknown_receiver" "the receiver is unknown" || return 1
  rest_call admin GET "${base}/a2a/can-message?from=stress-worker"
  assert_http_status "400" "a question without a receiver" || return 1
  rest_call admin POST "${base}/a2apolicies" "{\"name\":\"${name}\",\"spec\":{\"rules\":[{\"name\":\"no\",\"effect\":\"Deny\",\"from\":{\"agent\":\"stress-worker\"},\"actions\":[\"interrupt\"]}]}}"
  assert_http_status "201" "create the refusing rule" || return 1
  poll_until 30 2 "the rule decides" _can_message_refused_by "$name" || return 1
}

_can_message_refused_by() {
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/a2a/can-message?from=stress-worker&to=stress-worker&action=interrupt"
  [[ "$REST_BODY" == *denied_by_rule* && "$REST_BODY" == *"$1"* ]]
}

# The compiled-policy endpoint stays protected (an unauthenticated caller is
# refused) and, for an authorized caller, serves the operator's compiled bundle:
# the body carries the revision and its sha256 content hash, computed once per
# revision rather than re-marshalled per request.
case_a2apolicies_04_policy_served_body() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  rest_call none GET "/api/v1/a2a/v1/policy"
  assert_http_status "401" "unauthenticated policy read is rejected" || return 1
  rest_call admin GET "/api/v1/a2a/v1/policy?namespace=${STRESS_NS}"
  assert_http_status "200" "authorized policy read serves the bundle" || return 1
  assert_contains "$REST_BODY" "revision" "served bundle carries its revision" || return 1
  assert_contains "$REST_BODY" "sha256" "served bundle carries its content hash" || return 1
}

# A PUT carrying the policy's current generation succeeds; one carrying a
# stale generation is refused with 409 and leaves the policy untouched
case_a2apolicies_05_update_generation_conflict() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local policy_name="stress-a2a-gen-$$"
  local base="/api/v1/namespaces/${STRESS_NS}/a2apolicies"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_register "rest_call admin DELETE '${base}/${policy_name}' >/dev/null 2>&1 || true"

  rest_call admin POST "$base" "{\"name\":\"${policy_name}\",\"spec\":{\"rules\":[{\"name\":\"a\",\"effect\":\"Allow\",\"actions\":[\"send\"]}]}}"
  assert_http_status "201" "create a2apolicy for the generation check" || return 1

  rest_call admin GET "${base}/${policy_name}"
  assert_http_status "200" "get the created a2apolicy" || return 1
  local gen
  gen="$(jq -r '.generation // empty' <<<"$REST_BODY")"
  [[ -n "$gen" ]] || { fail_case "generation in the response" "missing" "get returns the policy generation"; return 1; }

  rest_call admin PUT "${base}/${policy_name}" "{\"generation\":${gen},\"spec\":{\"rules\":[{\"name\":\"b\",\"effect\":\"Allow\",\"actions\":[\"send\"]}]}}"
  assert_http_status "200" "an update carrying the current generation succeeds" || return 1

  rest_call admin PUT "${base}/${policy_name}" "{\"generation\":${gen},\"spec\":{\"rules\":[{\"name\":\"c\",\"effect\":\"Allow\",\"actions\":[\"send\"]}]}}"
  assert_http_status "409" "an update carrying a stale generation is refused" || return 1

  rest_call admin GET "${base}/${policy_name}"
  assert_http_status "200" "get after the conflict" || return 1
  assert_contains "$REST_BODY" '"name":"b"' "the stale update did not overwrite the policy" || return 1
  assert_not_contains "$REST_BODY" '"name":"c"' "the refused rule never landed" || return 1
}

# spec.a2a.enabled:false is enforced: members of such a Team can no longer
# message each other, even when a custom allow rule covers the same Team. The
# can-message oracle runs the exact Decide call a real message uses, so it
# reports the compiled deny rule and its reason. Switching the Team back on
# restores messaging. Communication across Teams stays subject to the rules.
case_a2apolicies_06_team_disabled_blocks_members() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  ensure_mock_llm && ensure_worker_agent "stress-mesh-a" "" "" "stress-mesh" \
    && ensure_worker_agent "stress-mesh-b" "" "" "stress-mesh" || return $?
  local base="/api/v1/namespaces/${STRESS_NS}" pol="stress-mesh-allow"
  cleanup_register "rest_call admin DELETE '${base}/a2apolicies/${pol}' >/dev/null 2>&1 || true"
  # Broad allow rule for send within the team: with the Team enabled it permits
  # the message, with the Team disabled the built-in deny rule must win.
  rest_call admin POST "${base}/a2apolicies" "{\"name\":\"${pol}\",\"spec\":{\"rules\":[{\"name\":\"mesh\",\"effect\":\"Allow\",\"from\":{\"team\":\"stress-mesh\"},\"to\":{\"team\":\"stress-mesh\"},\"actions\":[\"send\"]}]}}"
  assert_http_status "201" "create the team-level allow rule" || return 1

  poll_until 30 2 "members can message while the team is enabled" _can_message_mesh_allowed || return 1

  kctl -n "$STRESS_NS" patch team stress-mesh --type=merge -p '{"spec":{"a2a":{"enabled":false}}}' >/dev/null
  poll_until 30 2 "a disabled team refuses member messages" _can_message_mesh_disabled || return 1

  kctl -n "$STRESS_NS" patch team stress-mesh --type=merge -p '{"spec":{"a2a":{"enabled":true}}}' >/dev/null
  poll_until 30 2 "a re-enabled team allows messages again" _can_message_mesh_allowed || return 1
}

_can_message_mesh_allowed() {
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/a2a/can-message?from=stress-mesh-a&to=stress-mesh-b&action=send"
  [[ "$REST_BODY" == *allowed* ]]
}

_can_message_mesh_disabled() {
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/a2a/can-message?from=stress-mesh-a&to=stress-mesh-b&action=send"
  [[ "$REST_BODY" == *denied_by_rule* && "$REST_BODY" == *team-disabled* ]]
}
