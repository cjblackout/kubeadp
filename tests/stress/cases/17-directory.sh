#!/usr/bin/env bash
# Area Q: A2A operator directory (KA-75 M2) — REST index over Agents/AgentSessions/Jobs
# and the SSE change stream, plus the RouteAuthzTable permission.

# KA-75 M2: the directory lists the operator's peer index (agents, sessions, jobs)
# with URL/kind/role/state entries; a viewer (agents get/list) may read it
case_directory_01_lists_peers() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  ensure_worker_agent "stress-worker" "opencode"
  rest_call viewer GET "/api/v1/a2a/v1/directory?namespace=${STRESS_NS}"
  assert_http_status "200" "viewer GET directory returns 200" || return 1
  assert_jq "$REST_BODY" '.entries | length >= 1' "directory lists the worker agent" || return 1
  # The worker agent carries its service URL, kind and role for the daemon registry.
  assert_jq "$REST_BODY" '.entries[] | select(.name == "stress-worker") | .url != null' \
    "worker agent entry carries a url" || return 1
  assert_jq "$REST_BODY" '.entries[] | select(.name == "stress-worker") | .kind == "agent"' \
    "worker agent entry kind is agent" || return 1
}

# KA-75 M2: sessions and jobs of a hosting agent appear in the directory and
# resolve to the hosting agent's URL (the daemon sends to the agent, not to the
# session/job directly)
case_directory_02_lists_sessions_and_jobs() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  ensure_worker_agent "stress-worker" "opencode"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: stress-dir-sess
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
EOF
  rest_call viewer GET "/api/v1/a2a/v1/directory?namespace=${STRESS_NS}"
  local rc=0
  assert_http_status "200" "viewer GET directory returns 200" || rc=1
  assert_jq "$REST_BODY" '.entries[] | select(.name == "stress-dir-sess") | .kind == "session"' \
    "session appears with kind session" || rc=1
  assert_jq "$REST_BODY" '.entries[] | select(.name == "stress-dir-sess") | .url != null' \
    "session entry resolves to the hosting agent url" || rc=1
  kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io stress-dir-sess --wait=true >/dev/null 2>&1 || true
  return "$rc"
}

# KA-75 M2: authz — an unauthenticated caller and a no-permission SA are refused;
# the viewer (agents list) role is what the chart/example roles grant for the route
case_directory_03_authz() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  rest_call none GET "/api/v1/a2a/v1/directory"
  assert_http_status "401" "unauthenticated directory is rejected" || return 1
  rest_call no-perm GET "/api/v1/a2a/v1/directory"
  assert_http_status "403" "no-permission directory is rejected" || return 1
}

# KA-75 M2: the ?watch=1 SSE stream emits at least the initial snapshot event
# before the connection is closed (existence + framing check; the watch itself
# is exercised by the daemon in live deployments)
case_directory_04_watch_stream() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  ensure_worker_agent "stress-worker" "opencode"
  local token="${ROLE_TOKENS[viewer]:-}"
  if [[ -z "$token" ]]; then
    fail_case "viewer token present" "empty" "setup_rest_auth ran?" || return 1
  fi
  local out
  # time-bound the SSE read (the watch streams until the client disconnects)
  out="$(timeout 12 curl -sS -N -X GET "${STRESS_BASE_URL}/api/v1/a2a/v1/directory?watch=1&namespace=${STRESS_NS}" \
    -H "Authorization: Bearer ${token}" </dev/null 2>/dev/null || true)"
  assert_contains "$out" "data: {" "watch emits an SSE data event" || return 1
  assert_contains "$out" '"entries"' "watch data carries the entries index" || return 1
}
