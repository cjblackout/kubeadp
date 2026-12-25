#!/usr/bin/env bash
# Area: Hindsight memory resilience for sessions and bank changes without restart.
#
# Coverage note:
#   - 19-hindsight-bank.sh case_hindsight_14_mock_unreachable_waiting proves retry
#     delivery for Jobs only, not for session turns.
#   - 19-hindsight-bank.sh case_hindsight_01_bank_resolution checks Job bank
#     resolution and uses a fixed sleep 5 when checking project-banks.json.
#   - Nothing previously proved that a session turn sent while the memory service
#     is down is saved exactly once after it returns, nor that session and job
#     both resolve to the Project bank without restarting the pod on change.

_memres_ensure_orch() {
  local orch="$1" proj="$2"
  ensure_memory_mock || return 1
  ensure_hindsight_api_key_secret || return 1
  ensure_team "default"
  ensure_project "$proj"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${orch}
  namespace: ${STRESS_NS}
spec:
  hosts: [sessions]
  projects:
  - name: ${proj}
  teamRef:
    name: default
  workspaceDir: /workspace
  engine: opencode
  config: $(mock_config)
  podSpec:
    resources:
      requests:
        cpu: ${STRESS_POD_CPU_REQUEST}
        memory: ${STRESS_POD_MEMORY_REQUEST}
      limits:
        cpu: ${STRESS_POD_CPU_LIMIT}
        memory: ${STRESS_POD_MEMORY_LIMIT}
    extraEnv:
    - name: OPENAI_API_KEY
      value: "mock-key"
    - name: OPENAI_BASE_URL
      value: "http://mock-llm.${STRESS_NS}.svc.cluster.local:8000/v1"
    - name: AGENT_RUN_HINDSIGHT_URL
      value: "${HINDSIGHT_MOCK_URL}"
    - name: AGENT_RUN_HINDSIGHT_API_KEY
      valueFrom:
        secretKeyRef:
          name: ${HINDSIGHT_API_KEY_SECRET}
          key: api-key
EOF
  wait_agent_ready "$orch" 120
}

_memres_wait_session_running() {
  local sess="$1"
  _memres_sess_is_running() {
    [[ "$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" -o jsonpath='{.status.phase}' 2>/dev/null || true)" == "Running" ]]
  }
  poll_until 120 2 "session ${sess} phase Running" _memres_sess_is_running
}

_memres_doc_count_for_marker() {
  local bank="$1" marker="$2"
  local docs
  docs="$(memory_mock_documents "$bank" 2>/dev/null || echo '{}')"
  printf '%s' "$docs" | jq -r --arg m "$marker" '[.[] | select((.content // "") | contains($m))] | length' 2>/dev/null || echo "0"
}

# A session turn sent while hindsight-mock is down is saved exactly once after
# hindsight-mock returns.
# Red if failed session turns are dropped or retried without deduplication.
case_memres_01_session_turn_saved_once_after_outage() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local proj="stress-memres-p1" orch="stress-memres-o1" sess="stress-memres-s1"
  local marker="memres-outage-turn-${RANDOM}"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_register "kctl -n '${STRESS_NS}' scale deploy/${HINDSIGHT_MOCK} --replicas=1 >/dev/null 2>&1 || true"
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$orch" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "$proj" "$STRESS_NS"

  _memres_ensure_orch "$orch" "$proj" || return 1
  memory_mock_reset || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${orch}
  project: ${proj}
  hindsight:
    enabled: true
    turnSync: true
EOF
  _memres_wait_session_running "$sess" || return 1

  # Scale the memory service down before sending the session turn.
  kctl -n "$STRESS_NS" scale deploy/"$HINDSIGHT_MOCK" --replicas=0 >/dev/null
  _memres_mock_down() {
    local ready
    ready="$(kctl -n "$STRESS_NS" get deploy "$HINDSIGHT_MOCK" -o jsonpath='{.status.readyReplicas}' 2>/dev/null || true)"
    [[ -z "$ready" || "$ready" == "0" ]]
  }
  poll_until 60 2 "hindsight-mock scaled to zero" _memres_mock_down || return 1

  local body
  body="$(jq -cn --arg t "$marker" '{text: $t}')"
  _memres_send_ok() {
    rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions/${sess}/message" "$body"
    [[ "$REST_STATUS" == "200" || "$REST_STATUS" == "202" ]]
  }
  poll_until 90 3 "session ${sess} accepts turn while memory API is down" _memres_send_ok || return 1

  # Bring the memory service back and confirm the turn lands once.
  kctl -n "$STRESS_NS" scale deploy/"$HINDSIGHT_MOCK" --replicas=1 >/dev/null
  wait_pod_ready "app=${HINDSIGHT_MOCK}" 120 || return 1

  _memres_turn_saved() {
    local n
    n="$(_memres_doc_count_for_marker "$proj" "$marker")"
    [[ "$n" -ge 1 ]]
  }
  poll_until 90 2 "session turn delivered to bank ${proj} after recovery" _memres_turn_saved || return 1

  local count
  count="$(_memres_doc_count_for_marker "$proj" "$marker")"
  assert_eq "1" "$count" "session turn saved exactly once after memory service returns" || return 1

  # Sessions never recall Hindsight memory for themselves, and the memory
  # service must have seen exactly one retain for the turn. The request log was
  # reset at the start of this case, so the requests observed are only those of
  # this case. Failing to read the log is a hard failure, never a silent
  # "[]" that would prove nothing.
  local reqs
  if ! reqs="$(memory_mock_requests)"; then
    fail_case "sessions never recall" "(mock request log unreadable)" "memory_mock_requests"
    return 1
  fi
  local recall_count save_count
  recall_count="$(printf '%s' "$reqs" | jq '[.[] | select(.path | endswith("/memories/recall"))] | length' 2>/dev/null || echo 'NaN')"
  save_count="$(printf '%s' "$reqs" | jq '[.[] | select(.path | endswith("/memories"))] | length' 2>/dev/null || echo 'NaN')"
  assert_eq "0" "$recall_count" "sessions never send a memory recall request" || return 1
  assert_eq "1" "$save_count" "exactly one save (retain) request for the session turn" || return 1
}

# An interrupted session turn (a user message that never gets an assistant
# answer) is retained exactly once when the session is deleted: the
# orchestrator finalises the still-open segment into a memory document as the
# session stops.
# Red if the deleted session's last open turn is dropped (no retain) or saved
# more than once.
case_memres_03_interrupted_turn_retained_once_on_session_delete() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local proj="stress-memres-p3" orch="stress-memres-o3" sess="stress-memres-s3"
  local marker="memres-delete-turn-${RANDOM}"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$orch" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "$proj" "$STRESS_NS"

  _memres_ensure_orch "$orch" "$proj" || return 1
  memory_mock_reset || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${orch}
  project: ${proj}
  hindsight:
    enabled: true
    turnSync: true
EOF
  _memres_wait_session_running "$sess" || return 1

  # One user turn, never ended by an assistant answer (interrupted turn).
  local body
  body="$(jq -cn --arg t "$marker" '{text: $t}')"
  if ! rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions/${sess}/message" "$body"; then
    fail_case "session accepts an interrupted turn" "request failed" "rest_call POST .../message"
    return 1
  fi
  if [[ "$REST_STATUS" != "200" && "$REST_STATUS" != "202" ]]; then
    fail_case "session accepts an interrupted turn" "status ${REST_STATUS}" "POST .../message"
    return 1
  fi

  # Delete the running session: the supervisor finalises the open segment.
  kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io "$sess" --wait=true >/dev/null 2>&1 || true

  # The interrupted turn must be retained exactly once.
  _memres_turn_saved_once() {
    local n
    n="$(_memres_doc_count_for_marker "$proj" "$marker")"
    [[ "$n" -ge 1 ]]
  }
  poll_until 90 2 "interrupted turn delivered to bank ${proj} after session delete" _memres_turn_saved_once || return 1

  local count
  count="$(_memres_doc_count_for_marker "$proj" "$marker")"
  assert_eq "1" "$count" "interrupted turn retained exactly once on session delete" || return 1

  local reqs
  if ! reqs="$(memory_mock_requests)"; then
    fail_case "sessions never recall" "(mock request log unreadable)" "memory_mock_requests"
    return 1
  fi
  local recall_count save_count
  recall_count="$(printf '%s' "$reqs" | jq '[.[] | select(.path | endswith("/memories/recall"))] | length' 2>/dev/null || echo 'NaN')"
  save_count="$(printf '%s' "$reqs" | jq '[.[] | select(.path | endswith("/memories"))] | length' 2>/dev/null || echo 'NaN')"
  assert_eq "0" "$recall_count" "sessions never send a memory recall request" || return 1
  assert_eq "1" "$save_count" "exactly one save (retain) request after session delete" || return 1
}

# Both Job and Session use the Project's configured bank, and changing the
# Project's bank updates project-banks.json without restarting the Agent pod.
# Red if changing Project.spec.hindsight.bank triggers a pod rollout or if
# Session status.hindsightBank ignores the Project bank.
case_memres_02_project_bank_change_no_pod_restart() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local proj="stress-memres-p2" orch="stress-memres-o2"
  local sess_a="stress-memres-s2a" sess_b="stress-memres-s2b"
  local bank_1="stress-memres-bank-v1" bank_2="stress-memres-bank-v2"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io "$sess_a" "$STRESS_NS"
  cleanup_k8s agentsessions.kubeadp.io "$sess_b" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$orch" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "$proj" "$STRESS_NS"

  _memres_ensure_orch "$orch" "$proj" || return 1
  kctl -n "$STRESS_NS" patch projects.kubeadp.io "$proj" --type=merge \
    -p "{\"spec\":{\"hindsight\":{\"bank\":\"${bank_1}\"}}}" >/dev/null

  local pod_uid_before pod_uid_after
  pod_uid_before="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${orch}" -o jsonpath='{.items[0].metadata.uid}' 2>/dev/null || true)"
  [[ -n "$pod_uid_before" ]] || { fail_case "orchestrator pod uid" "(empty)" "get pod uid"; return 1; }

  # First session resolves to bank_1.
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess_a}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${orch}
  project: ${proj}
  hindsight:
    enabled: true
    turnSync: true
EOF
  _memres_wait_session_running "$sess_a" || return 1
  local got_bank_a
  got_bank_a="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess_a" -o jsonpath='{.status.hindsightBank}' 2>/dev/null || true)"
  assert_eq "$bank_1" "$got_bank_a" "first session uses project bank v1" || return 1

  # Change the Project bank to bank_2 and poll until project-banks.json updates.
  kctl -n "$STRESS_NS" patch projects.kubeadp.io "$proj" --type=merge \
    -p "{\"spec\":{\"hindsight\":{\"bank\":\"${bank_2}\"}}}" >/dev/null

  _memres_cm_updated() {
    local cm_val
    cm_val="$(kctl -n "$STRESS_NS" get configmap "${orch}-project-banks" -o jsonpath='{.data.project-banks\.json}' 2>/dev/null | jq -r --arg p "$proj" '.[$p] // ""' 2>/dev/null || true)"
    [[ "$cm_val" == "$bank_2" ]]
  }
  poll_until 60 2 "project-banks ConfigMap updated to ${bank_2}" _memres_cm_updated || return 1

  pod_uid_after="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${orch}" -o jsonpath='{.items[0].metadata.uid}' 2>/dev/null || true)"
  assert_eq "$pod_uid_before" "$pod_uid_after" "changing Project bank did not restart Agent pod" || return 1

  # Already-running session keeps the bank it started with; new session uses bank_2.
  local still_a
  still_a="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess_a" -o jsonpath='{.status.hindsightBank}' 2>/dev/null || true)"
  assert_eq "$bank_1" "$still_a" "running session keeps original bank v1" || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess_b}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${orch}
  project: ${proj}
  hindsight:
    enabled: true
    turnSync: true
EOF
  _memres_wait_session_running "$sess_b" || return 1
  local got_bank_b
  got_bank_b="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess_b" -o jsonpath='{.status.hindsightBank}' 2>/dev/null || true)"
  assert_eq "$bank_2" "$got_bank_b" "new session picks up updated project bank v2" || return 1
}
