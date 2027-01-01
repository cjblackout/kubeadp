#!/usr/bin/env bash
# Area: Suspended Agent must not leave its AgentSession reported as Running.
#
# Coverage note:
#   - 26-product-surfaces.sh tests Suspended=True on a standalone worker Agent
#     and Team member listing, but never attaches an AgentSession to a suspended
#     orchestrator Agent.
#   - On an older release a session kept reporting phase Running even after its
#     orchestrator Agent was suspended and its pod removed.

# Suspending an orchestrator Agent with a Running AgentSession clears the
# Running phase on the session once the Agent pod is stopped.
# Red if AgentSessionReconciler leaves status.phase=Running while Agent is suspended.
case_suspend_01_session_not_running_on_suspended_agent() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local orch="stress-susp-orch" sess="stress-susp-sess" team="stress-susp-team"
  cleanup_init
  trap cleanup_run RETURN
  # Runs last: a team with members is not deleted.
  cleanup_k8s teams.kubeadp.io "$team" "$STRESS_NS"
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$orch" "$STRESS_NS"

  ensure_mock_llm || return 1
  ensure_team "$team"
  ensure_orchestrator "$orch" "$team" || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${orch}
  project: ${orch}
  model: mock/mock-model
EOF

  _susp_sess_running() {
    local phase
    phase="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    [[ "$phase" == "Running" ]]
  }
  poll_until 120 2 "session ${sess} reaches Running before suspend" _susp_sess_running || return 1

  # Suspend the orchestrator Agent.
  kctl -n "$STRESS_NS" patch agents.kubeadp.io "$orch" --type=merge -p '{"spec":{"suspend":true}}' >/dev/null

  _susp_pod_gone() {
    local cnt
    cnt="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${orch}" --no-headers 2>/dev/null | wc -l | tr -d ' ')"
    [[ "${cnt:-0}" == "0" ]]
  }
  poll_until 90 2 "suspended agent ${orch} pod removed" _susp_pod_gone || return 1

  _susp_sess_not_running() {
    local phase
    phase="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    [[ -n "$phase" && "$phase" != "Running" ]]
  }
  poll_until 90 2 "session ${sess} leaves Running after agent suspend" _susp_sess_not_running || return 1

  local final_phase
  final_phase="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
  assert_ne "Running" "$final_phase" "session on suspended agent must not show Running" || return 1

  # Deleted now, the session waits for the agent: the agent still has it and
  # would start it again. It stays past the two minutes of older releases.
  kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io "$sess" --wait=false >/dev/null || return 1
  local since=$SECONDS
  _susp_past_old_limit() { ((SECONDS - since > 150)); }
  poll_until 200 10 "the two minutes of older releases are over" _susp_past_old_limit || return 1
  assert_eq "Pending DeleteWaitingForAgent" "$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" \
    -o jsonpath='{.status.phase} {.status.conditions[?(@.type=="Supervised")].reason}' 2>/dev/null || true)" \
    "a session deleted while its agent is suspended waits" || return 1

  kctl -n "$STRESS_NS" patch agents.kubeadp.io "$orch" --type=merge -p '{"spec":{"suspend":false}}' >/dev/null
  _susp_sess_gone() { ! kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" >/dev/null 2>&1; }
  poll_until 240 3 "session ${sess} is removed after the resume" _susp_sess_gone || return 1
  # The agent does not run it without an object.
  local known
  known="$(kctl -n "$STRESS_NS" exec "deploy/${orch}-server" -c kubeadp-agent -- kubeadp-agent orchestrator status 2>&1 || true)"
  assert_not_contains "$known" "$sess" "sessions of the agent after the resume" || return 1
}
