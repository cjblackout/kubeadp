#!/usr/bin/env bash
# Area: Live enforcement when Team.spec.a2a.enabled is toggled off and back on.
#
# Coverage note:
#   - 23-a2a-policies.sh case_a2apolicies_06_team_disabled_blocks_members checks
#     only the GET /a2a/can-message oracle, not a real message sent between two
#     live member sessions, and does not assert that pod UIDs stay unchanged.
#   - This case sends real messages between two live orchestrator sessions on
#     the same Team, asserts the refusal text names the Team, and proves recovery
#     without restarting either Agent pod.

_teamoff_send() {
  local from_agent="$1" from_sess="$2" to_agent="$3" to_sess="$4" msg_id="$5" text="$6"
  local pod token payload out
  pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${from_agent}" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  [[ -n "$pod" ]] || { fail_case "pod for ${from_agent}" "empty" "get pod"; return 1; }
  token="$(kctl -n "$STRESS_NS" exec "$pod" -- cat /var/run/secrets/kubeadp/mesh/token 2>/dev/null || true)"
  [[ -n "$token" ]] || { fail_case "projected mesh token in ${from_agent}" "empty" "read mesh token"; return 1; }
  payload="$(jq -cn \
    --arg id "$msg_id" --arg fk "session" --arg fn "$from_sess" \
    --arg ns "$STRESS_NS" --arg ta "$to_agent" --arg tk "session" --arg tn "$to_sess" \
    --arg text "$text" \
    '{messageId:$id,from:{kind:$fk,name:$fn},to:{namespace:$ns,agent:$ta,kind:$tk,name:$tn},text:$text}')"
  out="$(curl -sS -w '\n%{http_code}' -X POST "${STRESS_BASE_URL}/api/v1/a2a/v1/messages" \
    -H "Authorization: Bearer ${token}" -H 'Content-Type: application/json' \
    --data-binary "$payload" 2>/dev/null || true)"
  TEAMOFF_STATUS="${out##*$'\n'}"
  TEAMOFF_BODY="${out%$'\n'*}"
}

# Disabling A2A on a Team refuses real member messages with text naming the Team;
# re-enabling it restores member messaging without restarting either Agent pod.
# Red if team-disabled rule is omitted, does not name the team, or triggers a pod restart.
case_teamoff_01_live_refusal_names_team_and_restores_without_restart() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local team="stress-teamoff" oa="stress-teamoff-a" ob="stress-teamoff-b"
  local sa="stress-teamoff-sa" sb="stress-teamoff-sb"
  cleanup_init
  trap cleanup_run RETURN
  # Runs last: a team with members is not deleted.
  cleanup_k8s teams.kubeadp.io "$team" "$STRESS_NS"
  cleanup_register "kctl -n '${STRESS_NS}' patch teams.kubeadp.io '${team}' --type=merge -p '{\"spec\":{\"a2a\":{\"enabled\":true}}}' >/dev/null 2>&1 || true"
  cleanup_k8s agentsessions.kubeadp.io "$sa" "$STRESS_NS"
  cleanup_k8s agentsessions.kubeadp.io "$sb" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$oa" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$ob" "$STRESS_NS"

  ensure_mock_llm || return 1
  ensure_team "$team"
  ensure_orchestrator "$oa" "$team" || return 1
  ensure_orchestrator "$ob" "$team" || return 1

  for pair in "${sa}:${oa}" "${sb}:${ob}"; do
    local sn="${pair%%:*}" an="${pair#*:}"
    kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sn}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${an}
  project: ${an}
  model: mock/mock-model
EOF
  done

  _teamoff_both_running() {
    local pa pb
    pa="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sa" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    pb="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sb" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    [[ "$pa" == "Running" && "$pb" == "Running" ]]
  }
  poll_until 120 2 "both team sessions Running" _teamoff_both_running || return 1

  local uid_a_before uid_b_before
  uid_a_before="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${oa}" -o jsonpath='{.items[0].metadata.uid}' 2>/dev/null || true)"
  uid_b_before="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${ob}" -o jsonpath='{.items[0].metadata.uid}' 2>/dev/null || true)"

  # 1. Baseline: enabled team allows real message.
  _teamoff_send "$oa" "$sa" "$ob" "$sb" "teamoff-pre-${RANDOM}" "hello-before" || return 1
  assert_eq "200" "$TEAMOFF_STATUS" "enabled team allows real member message (${TEAMOFF_BODY})" || return 1

  # 2. Switch Team messaging off and verify refusal names the Team.
  kctl -n "$STRESS_NS" patch teams.kubeadp.io "$team" --type=merge -p '{"spec":{"a2a":{"enabled":false}}}' >/dev/null
  _teamoff_refused() {
    _teamoff_send "$oa" "$sa" "$ob" "$sb" "teamoff-deny-${RANDOM}" "should-be-blocked" || return 1
    [[ "$TEAMOFF_STATUS" == "403" && "$TEAMOFF_BODY" == *"$team"* ]]
  }
  poll_until 60 2 "disabled team refuses real message and names ${team}" _teamoff_refused || return 1
  assert_contains "$TEAMOFF_BODY" "team-disabled" "refusal includes team-disabled rule" || return 1

  # 3. Switch Team messaging back on and verify recovery without pod restart.
  kctl -n "$STRESS_NS" patch teams.kubeadp.io "$team" --type=merge -p '{"spec":{"a2a":{"enabled":true}}}' >/dev/null
  _teamoff_allowed_again() {
    _teamoff_send "$oa" "$sa" "$ob" "$sb" "teamoff-post-${RANDOM}" "hello-after" || return 1
    [[ "$TEAMOFF_STATUS" == "200" ]]
  }
  poll_until 60 2 "re-enabled team allows real member message again" _teamoff_allowed_again || return 1

  local uid_a_after uid_b_after
  uid_a_after="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${oa}" -o jsonpath='{.items[0].metadata.uid}' 2>/dev/null || true)"
  uid_b_after="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${ob}" -o jsonpath='{.items[0].metadata.uid}' 2>/dev/null || true)"
  assert_eq "$uid_a_before" "$uid_a_after" "agent ${oa} pod did not restart" || return 1
  assert_eq "$uid_b_before" "$uid_b_after" "agent ${ob} pod did not restart" || return 1
}
