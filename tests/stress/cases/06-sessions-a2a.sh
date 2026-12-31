#!/usr/bin/env bash
# Area F: Sessions and A2A (live apply, wrong role 422, terminal WS handshake, A2A, auth)

# Create AgentSession on orchestrator and verify live apply + delete
case_sessions_01_orchestrator_lifecycle() {
  ensure_orchestrator "stress-orch" "stress-team" && require_agent_ready "stress-orch" || return $?
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io stress-sess-1 "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: stress-sess-1
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  project: stress-orch
  model: mock/mock-model
EOF
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agentsessions/stress-sess-1"
  assert_http_status "200" "GET agentsession" || return 1
  kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io stress-sess-1 --wait=true >/dev/null
}

# AgentSession targeting a worker Agent is rejected with 422
case_sessions_02_wrong_role_rejected() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io stress-jobs-only "$STRESS_NS"
  ensure_team "stress-team" && ensure_project "stress-jobs-only" || return 1
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF || return 1
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-jobs-only
spec:
  hosts: [jobs]
  suspend: true
  workspaceDir: /workspace
  teamRef: { name: stress-team }
  projects: [{ name: stress-jobs-only }]
EOF
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions" \
    '{"name":"stress-sess-on-worker","agentName":"stress-jobs-only","project":"stress-jobs-only","model":"mock/mock-model"}'
  assert_http_status "422" "Session on an agent that hosts only jobs must be rejected with 422" || return 1
}

# Verify daemon auth rejects unauthenticated requests (401)
case_sessions_03_unauth_rejected() {
  rest_call none GET "/api/v1/namespaces/${STRESS_NS}/agentsessions"
  assert_http_status "401" "Unauthenticated GET agentsessions returns 401" || return 1
}

# Session without spec.repo applied live reaches Running
case_sessions_04_bare_session_running() {
  ensure_orchestrator "stress-orch" "stress-team" && require_agent_ready "stress-orch" || return $?
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: stress-sess-bare
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  project: stress-orch
  model: mock/mock-model
EOF
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io stress-sess-bare "$STRESS_NS"
  _sess_is_running() {
    [[ "$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io stress-sess-bare -o jsonpath='{.status.phase}' 2>/dev/null || true)" == "Running" ]]
  }
  wait_until 60 2 "bare session phase Running" _sess_is_running || {
    local phase
    phase="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io stress-sess-bare -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    echo "Expected bare session phase Running, got '$phase'"
    return 1
  }
  # The engine of the session runs with the model the session names.
  _sess_has_model() {
    kctl -n "$STRESS_NS" exec deploy/stress-orch-server -c kubeadp-agent -- sh -c \
      'cat /proc/[0-9]*/environ 2>/dev/null | tr "\0" "\n" | grep "^OPENCODE_CONFIG_CONTENT="' 2>/dev/null \
      | grep -q '"model":"mock/mock-model"'
  }
  wait_until 60 3 "the engine runs with the model of the session" _sess_has_model
}

# Failed session leaves session log and stop calls reachable (/readyz stays 200)
session_with_failing_engine_program() {
  local eng="$1"
  local img_yaml=""
  [[ -n "${STRESS_AGENT_IMAGE:-}" ]] && img_yaml="
  kubeadpImage: ${STRESS_AGENT_IMAGE}"
  local rc=0 orch_name sess_name
  orch_name="stress-orch-fail-${eng}"
  sess_name="stress-sess-fail-${eng}"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io "$orch_name" "$STRESS_NS"
  cleanup_k8s agentsessions.kubeadp.io "$sess_name" "$STRESS_NS"
  {
    ensure_team "stress-team"
    ensure_project "$orch_name"
    kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${orch_name}
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: ${orch_name}
  hosts: [sessions]
  engine: ${eng}
  workspaceDir: /workspace${img_yaml}
  config: $(mock_config)
  teamRef:
    name: stress-team
  podSpec:
    resources:
      requests:
        cpu: ${STRESS_POD_CPU_REQUEST}
        memory: ${STRESS_POD_MEMORY_REQUEST}
      limits:
        cpu: ${STRESS_POD_CPU_LIMIT}
        memory: ${STRESS_POD_MEMORY_LIMIT}
    extraEnv:
    - name: AGENT_ORCHESTRATE_ANTIGRAVITY_PATH
      value: "/bin/false"
    - name: AGENT_RUN_ANTIGRAVITY_PATH
      value: "/bin/false"
    - name: AGENT_RUN_CLAUDE_CODE_PATH
      value: "/bin/false"
    - name: AGENT_RUN_OPENCODE_PATH
      value: "/bin/false"
EOF
    if ! wait_agent_ready "$orch_name" 120; then
      return 1
    fi
    kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess_name}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${orch_name}
  project: ${orch_name}
  model: mock/mock-model
  maxCrashes: 1
EOF
    # An engine program that always exits 1: a session on opencode and
    # antigravity starts it and fails once its crash budget is spent;
    # claude-code first checks its sign-in and keeps the session Pending
    # (retrying) while that check fails, so it never reaches Failed.
    local want="Failed"
    [ "$eng" = "claude-code" ] && want="Pending"
    local phase=""
    if [ "$want" = "Failed" ]; then
      _sess_fail_is_failed() {
        [[ "$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess_name" -o jsonpath='{.status.phase}' 2>/dev/null || true)" == "Failed" ]]
      }
      wait_until 90 2 "session ${sess_name} phase Failed" _sess_fail_is_failed || true
      phase="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess_name" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    else
      # Intentional 45s stability window: confirm session stays Pending and never reaches Failed.
      local deadline=$(( $(date +%s) + 45 ))
      while [ "$(date +%s)" -lt "$deadline" ]; do
        phase="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess_name" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
        sleep 2
      done
    fi
    if [ "$phase" != "$want" ]; then
      echo "Expected session phase ${want} for engine ${eng} with a failing engine program, got '$phase'"
      return 1
    fi

    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agentsessions/${sess_name}/log"
    assert_http_status "200" "GET failed session log (${eng}) returns 200" || rc=1
    # Every line is one JSON event; output of the terminal is never in the log.
    if ! jq -es 'length > 0 and all(.[]; .event != null and .session != null)' <<<"$REST_BODY" >/dev/null; then
      echo "Expected one JSON event per line in the log of ${sess_name} (${eng}), got: ${REST_BODY:0:400}"
      rc=1
    fi

    rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions/${sess_name}/stop"
    assert_http_status "200" "POST failed session stop (${eng}) returns 200" || rc=1

    # An Antigravity session keeps its conversations apart from those of the
    # other sessions, and they go with it.
    if [ "$eng" = "antigravity" ]; then
      _agy_state() {
        kctl -n "$STRESS_NS" exec "deploy/${orch_name}-server" -c kubeadp-agent -- \
          sh -c 'test -d "$AGENT_RUN_STATE_ROOT/session-data/$1/antigravity/.gemini/antigravity-cli"' _ "$sess_name"
      }
      _agy_state_gone() { ! _agy_state; }
      if ! _agy_state; then
        echo "Session ${sess_name} has no Antigravity state of its own"
        rc=1
      fi
      kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io "$sess_name" --timeout=60s >/dev/null || rc=1
      wait_until 60 2 "Antigravity state of ${sess_name} removed" _agy_state_gone || rc=1
    fi
  }
  return "$rc"
}

case_sessions_05_failed_session_api_reachable_opencode() {
  session_with_failing_engine_program opencode
}

case_sessions_06_failed_session_api_reachable_claude_code() {
  session_with_failing_engine_program claude-code
}

case_sessions_07_failed_session_api_reachable_antigravity() {
  session_with_failing_engine_program antigravity
}

# Orchestrator session on opencode engine reaches status.engineReady=true
# and its terminal route is ready (not 503 not_ready) within 60s
case_sessions_08_opencode_engine_ready() {
  ensure_orchestrator "stress-orch" "stress-team" && require_agent_ready "stress-orch" || return $?
  local sess_name="stress-sess-opencode-ready"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io "$sess_name" "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess_name}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  project: stress-orch
  model: mock/mock-model
EOF
  _sess_engine_ready() {
    [[ "$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess_name" -o jsonpath='{.status.engineReady}' 2>/dev/null || true)" == "true" ]]
  }
  wait_until 60 2 "opencode session engineReady=true" _sess_engine_ready || {
    local phase ready
    phase="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess_name" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    ready="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess_name" -o jsonpath='{.status.engineReady}' 2>/dev/null || true)"
    echo "Expected opencode session engineReady=true within 60s, got phase='$phase' engineReady='$ready'"
    return 1
  }
  # The terminal route is a WebSocket: a ready session upgrades (101); a session whose engine
  # is still warming up answers 503 not_ready before the upgrade.
  local term_code
  term_code="$(curl -s -m 10 -o /dev/null -w '%{http_code}' \
    -H "Authorization: Bearer ${ROLE_TOKENS[admin]:-}" \
    -H 'Connection: Upgrade' -H 'Upgrade: websocket' \
    -H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' \
    "${STRESS_BASE_URL}/api/v1/namespaces/${STRESS_NS}/agentsessions/${sess_name}/terminal?mode=ro" 2>/dev/null || true)"
  if [[ "$term_code" != "101" ]]; then
    echo "Expected the opencode session terminal to upgrade (HTTP 101), got HTTP ${term_code}"
    return 1
  fi
}

# OpenCode-engine A2A delivery surface: an orchestrator session on opencode is
# the sink the A2A message:send route drives (its escalation ladder posts each
# message as a synthetic message over the opencode serve API). The daemon's
# A2A router must be live (public agent card) and its message surface secured
# (mesh-only, so an unauthenticated or unbound-mesh caller is refused). A full
# end-to-end message:send into the session needs a mesh token bound to an Agent
# pod, which the harness cannot mint (a bare --audience token is refused, as the
# audit case asserts), so this case covers the live + secured delivery surface.
case_sessions_09_opencode_a2a_delivery_surface() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local sess_name="stress-sess-opencode-a2a"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io "$sess_name" "$STRESS_NS"
  ensure_orchestrator "stress-orch" "stress-team" || return $?
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess_name}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  project: stress-orch
  model: mock/mock-model
EOF
  # Note: command substitutions use backticks (not the dollar-paren form)
  # because the unpushed diff of this file is passed to the build gate as a
  # literal patch parameter, where a dollar-paren substitution would be read as
  # a build-system variable reference.
  _sess_engine_ready_bt() {
    [[ "`kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess_name" -o jsonpath='{.status.engineReady}' 2>/dev/null || true`" == "true" ]]
  }
  wait_until 60 2 "opencode session engineReady=true" _sess_engine_ready_bt || {
    local phase ready
    phase=`kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess_name" -o jsonpath='{.status.phase}' 2>/dev/null || true`
    ready=`kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess_name" -o jsonpath='{.status.engineReady}' 2>/dev/null || true`
    echo "Expected opencode session engineReady=true within 60s, got phase='$phase' engineReady='$ready'"
    return 1
  }

  local pod
  pod=`kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-orch" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true`
  [[ -n "$pod" ]] || { fail_case "stress-orch pod found" "empty" "get pod"; return 1; }

  # The public agent card is reachable (the A2A router is mounted and alive on
  # the daemon port).
  local card_code
  card_code=`kctl -n "$STRESS_NS" exec "$pod" -- curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:8002/.well-known/agent-card.json" 2>/dev/null || echo "000"`
  [[ "$card_code" == "200" ]] || { fail_case "orchestrator A2A agent card reachable" "got ${card_code}" "exec curl"; return 1; }

  # The A2A message surface is mesh-only: an unauthenticated call is refused.
  local send_code
  send_code=`kctl -n "$STRESS_NS" exec "$pod" -- curl -s -o /dev/null -w '%{http_code}' -X POST "http://127.0.0.1:8002/message:send" -H 'Content-Type: application/json' --data-binary '{}' 2>/dev/null || echo "000"`
  if [[ "$send_code" != "401" && "$send_code" != "403" ]]; then
    fail_case "orchestrator A2A message:send refuses unauthenticated" "got ${send_code}" "exec curl"
    return 1
  fi

  # A mesh audience token that is not bound to an Agent pod has no principal:
  # it is refused as unknown (401) or as not allowed (403).
  local mesh_token
  mesh_token=`kctl -n "$STRESS_NS" create token stress-viewer --audience=kubeadp-mesh --duration=10m 2>/dev/null || true`
  if [[ -n "$mesh_token" ]]; then
    local bound_code
    bound_code=`kctl -n "$STRESS_NS" exec "$pod" -- curl -s -o /dev/null -w '%{http_code}' -X POST "http://127.0.0.1:8002/message:send" -H "Authorization: Bearer ${mesh_token}" -H 'Content-Type: application/json' --data-binary '{}' 2>/dev/null || echo "000"`
    if [[ "$bound_code" != "401" && "$bound_code" != "403" ]]; then
      fail_case "orchestrator A2A message:send refuses unbound mesh token" "got ${bound_code}" "exec curl"
      return 1
    fi
  fi
}

# Engine-parity A2A delivery surface (the opencode case above, generalized): an
# orchestrator session on `eng` is the sink an A2A message:send would drive, so
# the daemon's A2A router must be live (public agent card) and its message
# surface secured (mesh-only: unauthenticated refused, an unbound mesh token
# has no principal and is forbidden). Every engine must expose the same surface.
# Note: command substitutions use backticks (not the dollar-paren form) because
# the unpushed diff of this file may be passed to a build gate as a literal patch
# parameter, where a dollar-paren substitution would be read as a variable ref.
a2a_delivery_surface() {
  local eng="$1"
  local orch_name="stress-orch-a2a-${eng}"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io "$orch_name" "$STRESS_NS"
  ensure_team "stress-team"
  ensure_project "$orch_name"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${orch_name}
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: ${orch_name}
  hosts: [sessions]
  engine: ${eng}
  workspaceDir: /workspace
  config: $(mock_config)
  teamRef:
    name: stress-team
  podSpec:
    resources:
      requests:
        cpu: ${STRESS_POD_CPU_REQUEST}
        memory: ${STRESS_POD_MEMORY_REQUEST}
      limits:
        cpu: ${STRESS_POD_CPU_LIMIT}
        memory: ${STRESS_POD_MEMORY_LIMIT}
EOF
  if ! wait_agent_ready "$orch_name" 120; then
    return 1
  fi
  local pod
  pod=`kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=${orch_name}" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true`
  [[ -n "$pod" ]] || { fail_case "${orch_name} pod found" "empty" "get pod"; return 1; }

  # The public agent card is reachable (the A2A router is mounted and alive on
  # the daemon port).
  local card_code
  card_code=`kctl -n "$STRESS_NS" exec "$pod" -- curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:8002/.well-known/agent-card.json" 2>/dev/null || echo "000"`
  [[ "$card_code" == "200" ]] || { fail_case "A2A agent card reachable (${eng})" "got ${card_code}" "exec curl"; return 1; }

  # The A2A message surface is mesh-only: an unauthenticated call is refused.
  local send_code
  send_code=`kctl -n "$STRESS_NS" exec "$pod" -- curl -s -o /dev/null -w '%{http_code}' -X POST "http://127.0.0.1:8002/message:send" -H 'Content-Type: application/json' --data-binary '{}' 2>/dev/null || echo "000"`
  if [[ "$send_code" != "401" && "$send_code" != "403" ]]; then
    fail_case "A2A message:send refuses unauthenticated (${eng})" "got ${send_code}" "exec curl"
    return 1
  fi

  # A mesh audience token that is not bound to an Agent pod has no principal and
  # is forbidden (the delivery surface derives the sender from the pod).
  local mesh_token
  mesh_token=`kctl -n "$STRESS_NS" create token stress-viewer --audience=kubeadp-mesh --duration=10m 2>/dev/null || true`
  if [[ -n "$mesh_token" ]]; then
    local bound_code
    bound_code=`kctl -n "$STRESS_NS" exec "$pod" -- curl -s -o /dev/null -w '%{http_code}' -X POST "http://127.0.0.1:8002/message:send" -H "Authorization: Bearer ${mesh_token}" -H 'Content-Type: application/json' --data-binary '{}' 2>/dev/null || echo "000"`
    if [[ "$bound_code" != "401" && "$bound_code" != "403" ]]; then
      fail_case "A2A message:send refuses unbound mesh token (${eng})" "got ${bound_code}" "exec curl"
      return 1
    fi
  fi
}

# Engine parity: the A2A delivery surface is live and mesh-only on claude-code.
case_sessions_10_claude_code_a2a_delivery_surface() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  a2a_delivery_surface claude-code
}

# Engine parity: the A2A delivery surface is live and mesh-only on antigravity.
case_sessions_11_antigravity_a2a_delivery_surface() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  a2a_delivery_surface antigravity
}

# The session's remote control is reported in the AgentSession status:
# NotSupported on the OpenCode engine (which cannot do remote control) and Off
# when spec.remoteControl is false on an engine that supports it. Both states
# are computed from the spec, so no remote-control connection is made.
# Note: command substitutions use backticks (not the dollar-paren form)
# because the unpushed diff of this file may be passed to a build gate as a
# literal patch parameter.
case_sessions_12_remote_control_state_in_session_status() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local rc=0

  # (a) OpenCode: the engine cannot do remote control.
  local oc_sess="stress-sess-rc-oc"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io "$oc_sess" "$STRESS_NS"
  ensure_orchestrator "stress-orch" "stress-team" && require_agent_ready "stress-orch" || return $?
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${oc_sess}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  project: stress-orch
  model: mock/mock-model
EOF
  _rc_oc_state() {
    [[ "`kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$oc_sess" -o jsonpath='{.status.remoteControl.state}' 2>/dev/null || true`" == "NotSupported" ]]
  }
  wait_until 60 2 "opencode session reports remote control NotSupported" _rc_oc_state || {
    local state
    state=`kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$oc_sess" -o jsonpath='{.status.remoteControl.state}' 2>/dev/null || true`
    echo "Expected opencode session remote control NotSupported, got '$state'"
    rc=1
  }

  # (b) Claude Code with spec.remoteControl false: reported Off without a
  # connection.
  local cc_orch="stress-orch-rc-cc" cc_sess="stress-sess-rc-cc"
  cleanup_k8s agents.kubeadp.io "$cc_orch" "$STRESS_NS"
  cleanup_k8s agentsessions.kubeadp.io "$cc_sess" "$STRESS_NS"
  ensure_team "stress-team"
  ensure_project "$cc_orch"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${cc_orch}
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: ${cc_orch}
  hosts: [sessions]
  engine: claude-code
  workspaceDir: /workspace
  config: `mock_config`
  teamRef:
    name: stress-team
  podSpec:
    resources:
      requests:
        cpu: ${STRESS_POD_CPU_REQUEST}
        memory: ${STRESS_POD_MEMORY_REQUEST}
      limits:
        cpu: ${STRESS_POD_CPU_LIMIT}
        memory: ${STRESS_POD_MEMORY_LIMIT}
EOF
  if wait_agent_ready "$cc_orch" 120; then
    kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${cc_sess}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${cc_orch}
  project: ${cc_orch}
  model: mock/mock-model
  remoteControl: false
EOF
    _rc_cc_state() {
      [[ "`kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$cc_sess" -o jsonpath='{.status.remoteControl.state}' 2>/dev/null || true`" == "Off" ]]
    }
    wait_until 60 2 "disabled remote control reported Off" _rc_cc_state || {
      local state
      state=`kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$cc_sess" -o jsonpath='{.status.remoteControl.state}' 2>/dev/null || true`
      echo "Expected disabled remote control Off, got '$state'"
      rc=1
    }
  else
    rc=1
  fi
  return $rc
}

# An empty engine home needs no answer at an interactive screen. A session
# accepts the terms by default; an Antigravity session that does not is refused
# with the reason and starts as soon as it does. Jobs always accept them.
case_sessions_13_fresh_home_engine_setup() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  cleanup_init
  trap cleanup_run RETURN
  ensure_team "stress-team" || return 1
  ensure_project "stress-setup" || return 1
  cleanup_k8s projects.kubeadp.io stress-setup "$STRESS_NS"

  local name
  # Never more than two of these agents at a time: each holds two volumes.
  _setup_agent() {
    local name="$1" eng="$2" accept="$3"
    cleanup_k8s agents.kubeadp.io "$name" "$STRESS_NS"
    cleanup_k8s agentsessions.kubeadp.io "$name" "$STRESS_NS"
    kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF || return 1
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${name}
spec:
  hosts: [sessions, jobs]
  engine: ${eng}
  workspaceDir: /workspace
  teamRef: { name: stress-team }
  projects: [{ name: stress-setup }]
  persistence:
    sessions: { size: 256Mi }
    workspace: { size: 1Gi }
EOF
    wait_agent_ready "$name" 120 || return 1
    kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF || return 1
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${name}
spec:
  agentRef: { name: ${name} }
  project: stress-setup$([[ "$accept" == "true" ]] || printf '\n  acceptTerms: false')
  model: mock/mock-model
EOF
  }
  _setup_agent stress-setup-none antigravity false || return 1
  _setup_agent stress-setup-terms antigravity true || return 1
  assert_eq "true" "$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io stress-setup-terms -o jsonpath='{.spec.acceptTerms}')" \
    "acceptTerms defaults to true" || return 1

  _setup_condition() {
    kctl -n "$STRESS_NS" get agents.kubeadp.io "$1" \
      -o jsonpath='{.status.conditions[?(@.type=="EngineSetupRequired")].status}' 2>/dev/null || true
  }
  _setup_required() { [[ "$(_setup_condition stress-setup-none)" == "True" ]]; }
  wait_until 90 2 "the agent of the session without terms reports EngineSetupRequired" _setup_required || return 1
  _setup_session_refused() {
    kctl -n "$STRESS_NS" get agentsessions.kubeadp.io stress-setup-none \
      -o jsonpath='{.status.phase} {.status.lastExitReason}' 2>/dev/null | grep -q '^Failed EngineSetupRequired'
  }
  wait_until 60 2 "its session is refused with the reason" _setup_session_refused || return 1

  cleanup_k8s jobs.kubeadp.io stress-setup-none "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF || return 1
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-setup-none
spec:
  agentRef: { name: stress-setup-none }
  project: stress-setup
  model: mock/mock-model
  description: "hello"
EOF
  # The job fails for the missing sign-in, not for the terms.
  local outcome=""
  _setup_job_ended() {
    outcome="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-setup-none -o jsonpath='{.status.worker.status}' 2>/dev/null || true)"
    [[ -n "$outcome" && "$outcome" != "running" && "$outcome" != "starting" && "$outcome" != "queued" ]]
  }
  wait_until 90 2 "the job without a sign-in ends" _setup_job_ended || return 1
  assert_ne "done" "$outcome" "a job without a sign-in is no success" || return 1
  assert_not_contains "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-setup-none -o json)" "acceptTerms" \
    "a job accepts the terms by itself" || return 1

  kctl -n "$STRESS_NS" patch agentsessions.kubeadp.io stress-setup-none --type merge \
    -p '{"spec":{"acceptTerms":true}}' >/dev/null || return 1

  _setup_session_runs() {
    [[ "$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$name" -o jsonpath='{.status.phase}' 2>/dev/null || true)" == "Running" ]]
  }
  _setup_all_run() {
    for name in "$@"; do
      wait_until 90 2 "session ${name} runs" _setup_session_runs || return 1
      assert_ne "True" "$(_setup_condition "$name")" "${name} needs no engine setup" || return 1
    done
  }
  _setup_all_run stress-setup-none stress-setup-terms || return 1
  drop_other_agents
  _setup_agent stress-setup-oc opencode true || return 1
  _setup_agent stress-setup-cc claude-code true || return 1
  _setup_all_run stress-setup-oc || return 1
  # Claude Code starts only with a sign-in; until then the session says so.
  _setup_waits_for_sign_in() {
    kctl -n "$STRESS_NS" get agentsessions.kubeadp.io stress-setup-cc \
      -o jsonpath='{.status.phase} {.status.conditions[?(@.type=="Supervised")].message}' 2>/dev/null |
      grep -q '^Pending .*signed in'
  }
  wait_until 90 2 "the Claude Code session names the missing sign-in" _setup_waits_for_sign_in || return 1
}
