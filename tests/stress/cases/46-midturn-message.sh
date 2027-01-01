#!/usr/bin/env bash
# Area 46: mid-turn message (2027.1.1) -- a message sent to a RUNNING opencode
# job is stored in the engine's own conversation (through the job's private
# `opencode serve` child) and reaches the model as the newest message, so the
# recorded action result is truthful ("delivered" or "stored"), never a bare
# "queued". The stored synthetic message shows up in the model's next request.
case_midturn_01_message_to_running_job_is_stored_in_conversation() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local name="stress-midturn-msg"
  cleanup_k8s jobs.kubeadp.io "$name" "$STRESS_NS"
  ensure_worker_agent "stress-worker" || return $?
  require_agent_ready "stress-worker" || return $?

  local marker="MIDTURN-MSG-$(date +%s%N)"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${name}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: 'RUN: { timeout 20 tail -f /dev/null; echo done; }'
EOF

  _mt_job_running() {
    [[ "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath='{.status.phase}' 2>/dev/null || true)" == "Running" ]]
  }
  poll_until 150 3 "job ${name} phase Running" _mt_job_running || return 1

  # Baseline: how many model requests the mock has seen so far, so the marker
  # check below only looks at requests after the message was sent.
  local before
  before="$(kctl -n "$STRESS_NS" exec deploy/mock-llm -- cat /tmp/req.log 2>/dev/null | wc -l | tr -d ' ')"

  # Send a message to the running job mid-turn (an append-only actionRequest).
  kctl -n "$STRESS_NS" patch jobs.kubeadp.io "$name" --type merge -p \
    "{\"spec\":{\"actionRequests\":[{\"id\":\"midturn-1\",\"type\":\"message\",\"prompt\":\"${marker} please note this\",\"by\":\"stress\"}]}}" \
    >/dev/null 2>&1 || { fail_case "midturn message patch" "error" "patch actionRequests"; return 1; }

  # The action result is recorded truthfully: a running opencode job stores the
  # message in its conversation (delivered or stored), never a bare "queued".
  _msg_result() {
    kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath='{.status.actions[?(@.type=="message")].result}' 2>/dev/null || true
  }
  poll_until 60 2 "message action result recorded" _msg_result \
    || { fail_case "message action result" "absent" "job status.actions"; return 1; }
  # (inlined: a bare command substitution of a shell function would be read
  # as a Tekton variable reference when the case ships through a gate patch
  # param, so the lookup is spelled out here instead)
  local result
  result="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath='{.status.actions[?(@.type=="message")].result}' 2>/dev/null || true)"
  case "$result" in
    delivered | stored) : ;;
    *) fail_case "message to a running opencode job is stored in the conversation" "${result:-absent}" \
      "want delivered|stored (the engine stored it), got the recorded result"; return 1 ;;
  esac

  # The stored synthetic message reaches the model: after the turn's in-flight
  # command finishes, the model's next request carries the message's text.
  wait_job_phase "$name" "Completed" 180 || return 1
  local after_text
  after_text="$(kctl -n "$STRESS_NS" exec deploy/mock-llm -- cat /tmp/req.log 2>/dev/null | tail -n +"$((before + 1))")"
  if ! printf '%s' "$after_text" | jq -s --arg m "$marker" '[.[] | (.full_text // "")] | any(contains($m))' >/dev/null 2>&1; then
    fail_case "stored message reaches the model" "marker not in any later request" "mock-llm req.log full_text"
    return 1
  fi
  return 0
}
