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
  local at_start
  at_start="$(kctl -n "$STRESS_NS" exec deploy/mock-llm -- cat /tmp/req.log 2>/dev/null | wc -l | tr -d ' ')"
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

  # Mid-turn means that the engine is up and has asked the model; before that
  # a message is rightly "queued" (the case of a message during the start).
  _mt_requests() {
    kctl -n "$STRESS_NS" exec deploy/mock-llm -- cat /tmp/req.log 2>/dev/null | wc -l | tr -d ' '
  }
  _mt_turn_runs() { (( $(_mt_requests) > at_start )); }
  poll_until 60 2 "job ${name} asked the model" _mt_turn_runs || return 1

  # Only requests after the message count for the marker check below.
  local before
  before="$(_mt_requests)"

  # Send a message to the running job mid-turn (an append-only actionRequest).
  kctl -n "$STRESS_NS" patch jobs.kubeadp.io "$name" --type merge -p \
    "{\"spec\":{\"actionRequests\":[{\"id\":\"midturn-1\",\"type\":\"message\",\"prompt\":\"${marker} please note this\",\"by\":\"stress\"}]}}" \
    >/dev/null 2>&1 || { fail_case "midturn message patch" "error" "patch actionRequests"; return 1; }

  # The action result is recorded truthfully: a running opencode job stores the
  # message in its conversation (delivered or stored), never a bare "queued".
  local result=""
  _msg_recorded() {
    result="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath='{.status.actions[?(@.type=="message")].result}' 2>/dev/null || true)"
    [[ -n "$result" ]]
  }
  poll_until 60 2 "message action result recorded" _msg_recorded || return 1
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
  if ! printf '%s' "$after_text" | jq -es --arg m "$marker" '[.[] | (.full_text // "")] | any(contains($m))' >/dev/null 2>&1; then
    fail_case "stored message reaches the model" "marker not in any later request" "mock-llm req.log full_text"
    return 1
  fi
  return 0
}
# A message to an INTERRUPTED job resumes the job with the message as the new
# turn's newest user message (no compaction), so the recorded result is
# "delivered" and the model's next request carries the message's text.
case_midturn_02_message_to_interrupted_job_resumes_with_it() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local name="stress-midturn-msg-2"
  cleanup_k8s jobs.kubeadp.io "$name" "$STRESS_NS"
  ensure_worker_agent "stress-worker" || return $?
  require_agent_ready "stress-worker" || return $?

  local marker="MIDTURN-M2-$(date +%s%N)"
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

  _mt2_phase_running() {
    [[ "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath='{.status.phase}' 2>/dev/null || true)" == "Running" ]]
  }
  _mt2_worker_interrupted() {
    [[ "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath='{.status.worker.status}' 2>/dev/null || true)" == "interrupted" ]]
  }
  _mt2_worker_running() {
    [[ "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath='{.status.worker.status}' 2>/dev/null || true)" == "running" ]]
  }
  poll_until 150 3 "job ${name} phase Running" _mt2_phase_running || return 1

  # Interrupt the running turn; the worker settles to "interrupted" and the
  # Job stays Running (the slot is held, no timeout pause).
  kctl -n "$STRESS_NS" patch jobs.kubeadp.io "$name" --type merge -p \
    '{"spec":{"actionRequests":[{"id":"mt2-int","type":"interrupt","by":"stress"}]}}' \
    >/dev/null 2>&1 || { fail_case "midturn interrupt patch" "error" "patch actionRequests"; return 1; }
  poll_until 90 3 "worker status interrupted" _mt2_worker_interrupted || return 1

  # Baseline: model requests seen so far, so the marker check only looks at
  # requests after the message was sent.
  local before
  before="$(kctl -n "$STRESS_NS" exec deploy/mock-llm -- cat /tmp/req.log 2>/dev/null | wc -l | tr -d ' ')"

  # Message the interrupted job: the operator resumes it through the retry
  # path (compaction off) and records the truthful result.
  kctl -n "$STRESS_NS" patch jobs.kubeadp.io "$name" --type merge -p \
    "{\"spec\":{\"actionRequests\":[{\"id\":\"mt2-msg\",\"type\":\"message\",\"prompt\":\"${marker} please note this\",\"by\":\"stress\"}]}}" \
    >/dev/null 2>&1 || { fail_case "midturn message patch" "error" "patch actionRequests"; return 1; }

  local result=""
  _mt2_msg_recorded() {
    result="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath='{.status.actions[?(@.type=="message")].result}' 2>/dev/null || true)"
    [[ -n "$result" ]]
  }
  poll_until 60 2 "message action result recorded" _mt2_msg_recorded || return 1
  case "$result" in
    delivered) : ;;
    *) fail_case "message to an interrupted job resumes it (recorded delivered)" "${result:-absent}" \
      "want delivered (the retry path starts the turn with the message)"; return 1 ;;
  esac

  # The job is running again with the new turn.
  poll_until 60 2 "worker running after the message" _mt2_worker_running || return 1

  # The new turn's prompt carries the message to the model.
  wait_job_phase "$name" "Completed" 180 || return 1
  local after_text
  after_text="$(kctl -n "$STRESS_NS" exec deploy/mock-llm -- cat /tmp/req.log 2>/dev/null | tail -n +"$((before + 1))")"
  if ! printf '%s' "$after_text" | jq -es --arg m "$marker" '[.[] | (.full_text // "")] | any(contains($m))' >/dev/null 2>&1; then
    fail_case "resumed turn reaches the model with the message" "marker not in any later request" "mock-llm req.log full_text"
    return 1
  fi
  return 0
}

# A message sent while the engine still starts has no conversation to go to. It
# waits in the queue and is stored as soon as the conversation is there, in the
# same turn: nobody sends it again.
case_midturn_03_message_during_the_start_reaches_the_model() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local name="stress-midturn-early" marker before
  marker="EARLY-MSG-$(date +%s%N)"
  cleanup_k8s jobs.kubeadp.io "$name" "$STRESS_NS"
  ensure_worker_agent "stress-worker" || return $?
  require_agent_ready "stress-worker" || return $?
  before="$(kctl -n "$STRESS_NS" exec deploy/mock-llm -- cat /tmp/req.log 2>/dev/null | wc -l | tr -d ' ')"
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
  description: 'RUN: { timeout 45 tail -f /dev/null; echo done; }'
  actionRequests:
  - { id: early-1, type: message, prompt: "${marker} please note this", by: stress }
EOF
  wait_job_phase "$name" "Completed" 240 || return 1
  local requests queued
  requests="$(kctl -n "$STRESS_NS" exec deploy/mock-llm -- cat /tmp/req.log 2>/dev/null | tail -n +"$((before + 1))")"
  if ! printf '%s' "$requests" | jq -es --arg m "$marker" '[.[] | (.full_text // "")] | any(contains($m))' >/dev/null 2>&1; then
    fail_case "a message sent during the start reaches the model" "not in any request" "mock-llm req.log full_text"
    return 1
  fi
  queued="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath='{.status.worker.queuedMessages}')"
  assert_eq "" "$queued" "no message is left in the queue"
}
