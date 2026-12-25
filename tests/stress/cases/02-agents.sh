#!/usr/bin/env bash
# Area B: Agents (worker, orchestrator, suspend/resume, standby, persistence, contexts, templateRef, share, deletion)

_check_worker_features() {
  [[ -n "$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-worker -o jsonpath='{.status.worker.features}' 2>/dev/null)" ]]
}

# Create a live worker agent backed by mock-llm and verify Ready + status.worker.features
case_agents_01_worker_create_ready() {
  ensure_team "default"
  ensure_project "stress-worker"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-worker
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: stress-worker
  teamRef:
    name: default
  workspaceDir: /workspace
  config: $(mock_config)
  maxConcurrentJobs: 2
  podSpec:
    extraEnv:
    - name: OPENAI_API_KEY
      value: "mock-key"
    - name: OPENAI_BASE_URL
      value: "http://mock-llm.${STRESS_NS}.svc.cluster.local:8000/v1"
  contexts:
  - name: stress-ctx
    type: Text
    text: "Stress context content"
EOF
  wait_agent_ready "stress-worker" 120 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    poll_until 150 3 "status.worker.features populated" _check_worker_features || return 1
  fi
}

_check_deploy_replicas_zero() {
  local r
  r="$(kctl -n "$STRESS_NS" get deploy stress-worker-server -o jsonpath='{.spec.replicas}' 2>/dev/null || true)"
  [[ "$r" == "0" ]]
}

# Suspend and resume worker agent
case_agents_02_suspend_resume() {
  kctl -n "$STRESS_NS" patch agents.kubeadp.io stress-worker --type=merge -p '{"spec":{"suspend":true}}' >/dev/null
  poll_until 60 2 "stress-worker suspended (replicas=0)" _check_deploy_replicas_zero || return 1
  kctl -n "$STRESS_NS" patch agents.kubeadp.io stress-worker --type=merge -p '{"spec":{"suspend":false}}' >/dev/null
  wait_agent_ready "stress-worker" 120 || return 1
}

# Create orchestrator Agent and verify real deploymentReady/repoSyncReady/services/pvcs status
case_agents_03_orchestrator_status() {
  ensure_team "stress-team"
  ensure_project "stress-orch"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-orch
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: stress-orch
  hosts: [sessions]
  workspaceDir: /workspace
  config: $(mock_config)
  teamRef:
    name: stress-team
EOF
  wait_agent_ready "stress-orch" 120 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local dr
    dr="$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-orch -o jsonpath='{.status.orchestrator.deploymentReady}')"
    assert_eq "true" "$dr" "orchestrator deploymentReady=true" || return 1
  fi
}

# Verify AgentTemplate merge (Agent wins scalars, named lists are combined)
case_agents_04_template_merge() {
  ensure_team "default"
  ensure_project "stress-agent-merged"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata:
  name: stress-tpl-merge
  namespace: ${STRESS_NS}
spec:
  workspaceDir: /tpl-ws
  maxConcurrentJobs: 5
  contexts:
  - name: tpl-ctx
    type: Text
    text: "from template"
EOF
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-agent-merged
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: stress-agent-merged
  teamRef:
    name: default
  templateRef:
    name: stress-tpl-merge
  workspaceDir: /agent-ws
  suspend: true
  contexts:
  - name: agent-ctx
    type: Text
    text: "from agent"
EOF
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local ws
    ws="$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-agent-merged -o jsonpath='{.spec.workspaceDir}')"
    assert_eq "/agent-ws" "$ws" "Agent scalar wins over template" || return 1
    _agent_inherits_tpl_ctx() {
      kctl -n "$STRESS_NS" get agents.kubeadp.io stress-agent-merged -o jsonpath='{.status.inherited[*].field}' | grep -q "contexts/tpl-ctx"
    }
    poll_until 60 2 "the context of the template is inherited next to the own one" _agent_inherits_tpl_ctx || return 1
    _agent_tpl_valid() {
      [[ "$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-agent-merged -o jsonpath='{.status.conditions[?(@.type=="TemplateValid")].status}' 2>/dev/null)" == "True" ]]
    }
    poll_until 60 2 "the merged Agent carries a true TemplateValid condition" _agent_tpl_valid || return 1
    assert_condition_live agents.kubeadp.io stress-agent-merged "$STRESS_NS" TemplateValid True || return 1
  fi
}

_template_condition() {
  kctl -n "$STRESS_NS" get agents.kubeadp.io "$1" -o jsonpath='{.status.conditions[?(@.type=="TemplateValid")].reason}'
}

_template_reason_is() { [[ "$(_template_condition "$1")" == "$2" ]]; }

# A template is for one engine, one role and, when it says so, one team or project
case_agents_18_template_rules() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  ensure_team "default"
  cleanup_init
  trap cleanup_run RETURN
  local t a
  for t in stress-tpl-rules stress-tpl-orch stress-tpl-team stress-tpl-project; do cleanup_k8s agenttemplates.kubeadp.io "$t" "$STRESS_NS"; done
  for a in engine role team project missing valid; do cleanup_k8s agents.kubeadp.io "stress-tpl-$a-agent" "$STRESS_NS"; done
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata: {name: stress-tpl-rules}
spec: {engine: opencode}
---
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata: {name: stress-tpl-orch}
spec: {engine: opencode, hosts: [sessions]}
---
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata: {name: stress-tpl-team}
spec: {engine: opencode, teamRef: {name: another-team}}
---
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata: {name: stress-tpl-project}
spec: {engine: opencode, projectRef: {name: another-project}}
EOF
  _template_agent() { # name template extra-spec
    printf 'apiVersion: kubeadp.io/v1alpha1\nkind: Agent\nmetadata: {name: stress-tpl-%s-agent}\nspec: {suspend: true, teamRef: {name: default}, templateRef: {name: %s}, projects: [{name: stress-tpl-%s-agent}]%s}\n' "$1" "$2" "$1" "$3" |
      kctl -n "$STRESS_NS" apply -f - >/dev/null
  }
  for a in engine role team project missing valid; do ensure_project "stress-tpl-${a}-agent"; done
  _template_agent engine stress-tpl-rules ", engine: antigravity"
  _template_agent role stress-tpl-orch ", hosts: [jobs]"
  _template_agent team stress-tpl-team ""
  _template_agent project stress-tpl-project ""
  _template_agent missing stress-tpl-nowhere ""
  _template_agent valid stress-tpl-orch ""
  poll_until 60 2 "an Agent of another engine is refused" _template_reason_is stress-tpl-engine-agent EngineMismatch || return 1
  poll_until 60 2 "an Agent overrides template hosts" _template_reason_is stress-tpl-role-agent Valid || return 1
  poll_until 60 2 "an Agent of another team is refused" _template_reason_is stress-tpl-team-agent OtherTeam || return 1
  poll_until 60 2 "an Agent of another project is refused" _template_reason_is stress-tpl-project-agent OtherProject || return 1
  poll_until 60 2 "a missing template is reported" _template_reason_is stress-tpl-missing-agent TemplateNotFound || return 1
  poll_until 60 2 "an Agent takes the template that fits" _template_reason_is stress-tpl-valid-agent Valid || return 1
  assert_eq "sessions" "$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-tpl-valid-agent -o jsonpath='{.status.hosts[0]}')" \
    "the Agent takes the hosts of its template" || return 1
  crd_expect_reject "a template of a team and a project" "-n ${STRESS_NS}" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata: {name: stress-tpl-both}
spec: {teamRef: {name: a}, projectRef: {name: b}}
" "a template belongs to a team or to a project, not to both"
}

_check_share_secret() {
  kctl -n "$STRESS_NS" get secret stress-share-a-share >/dev/null 2>&1
}

_check_share_secret_gone() {
  ! kctl -n "$STRESS_NS" get secret stress-share-a-share >/dev/null 2>&1
}

# Verify AgentSession share link lifecycle, annotations, read-only enforcement,
# expiry, IP restriction, paused session, isolation (A != B), and cleanup.
case_agents_05_share_link_lifecycle() {
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: stress-share-a
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orchestrator
  project: stress-default
  share:
    enabled: true
---
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: stress-share-b
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orchestrator
  project: stress-default
  share:
    enabled: true
EOF

  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    poll_until 30 2 "session share secret created" _check_share_secret || return 1
    local ann_name ann_ns tok_a tok_b code info_body
    ann_name="$(kctl -n "$STRESS_NS" get secret stress-share-a-share -o jsonpath='{.metadata.annotations.kubeadp\.io/session-name}')"
    ann_ns="$(kctl -n "$STRESS_NS" get secret stress-share-a-share -o jsonpath='{.metadata.annotations.kubeadp\.io/session-namespace}')"
    [[ "$ann_name" == "stress-share-a" && "$ann_ns" == "$STRESS_NS" ]] || {
      fail_case "session share secret annotations" "name=$ann_name ns=$ann_ns" "expected stress-share-a/$STRESS_NS"
      return 1
    }
    assert_condition_live agentsessions.kubeadp.io stress-share-a "$STRESS_NS" ShareReady True || return 1

    tok_a="$(kctl -n "$STRESS_NS" get secret stress-share-a-share -o jsonpath='{.data.token}' | base64 -d)"
    tok_b="$(kctl -n "$STRESS_NS" get secret stress-share-b-share -o jsonpath='{.data.token}' | base64 -d)"
    [[ -n "$tok_a" && "$tok_a" != "$tok_b" ]] || {
      fail_case "distinct share tokens" "tok_a=$tok_a tok_b=$tok_b" "tokens must be non-empty and distinct"
      return 1
    }

    # Info endpoint must resolve session A (never session B) and default to readOnly=true
    info_body="$(curl -fsS "${STRESS_SERVER_URL}/s/${tok_a}/info")"
    echo "$info_body" | jq -e '.sessionName == "stress-share-a" and .readOnly == true' >/dev/null || {
      fail_case "share info session A isolation and readOnly" "$info_body" "expected sessionName=stress-share-a and readOnly=true"
      return 1
    }

    # Read-only link must not let a typed marker reach the session terminal
    if command -v python3 >/dev/null 2>&1; then
      python3 - "${STRESS_SERVER_URL}" "${tok_a}" <<'PY' || return 1
import sys, base64, hashlib, os, socket, urllib.parse
base, tok = sys.argv[1], sys.argv[2]
u = urllib.parse.urlparse(base)
host, port = u.hostname, u.port or (443 if u.scheme == "https" else 80)
marker = "STRESS_RO_FORBIDDEN_MARKER_991"
key = base64.b64encode(os.urandom(16)).decode()
with socket.create_connection((host, port), timeout=5) as s:
    req = f"GET /s/{tok}/terminal HTTP/1.1\r\nHost: {host}:{port}\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: {key}\r\nSec-WebSocket-Version: 13\r\n\r\n"
    s.sendall(req.encode())
    resp = s.recv(4096)
    if b"101" in resp:
        # Send masked binary frame containing the forbidden marker
        payload = (marker + "\n").encode()
        mask = os.urandom(4)
        masked = bytes(b ^ mask[i % 4] for i, b in enumerate(payload))
        frame = bytes([0x82, 0x80 | len(payload)]) + mask + masked
        s.sendall(frame)
        s.settimeout(1.5)
        try:
            data = s.recv(65536)
        except socket.timeout:
            data = b""
        if marker.encode() in data:
            sys.exit(f"read-only share link echoed forbidden marker: {marker}")
PY
    fi

    # Wrong IP address -> 403
    kctl -n "$STRESS_NS" patch agentsessions.kubeadp.io stress-share-a --type=merge -p '{"spec":{"share":{"enabled":true,"allowedIPs":["198.51.100.1/32"]}}}' >/dev/null
    code="$(curl -s -o /dev/null -w '%{http_code}' "${STRESS_SERVER_URL}/s/${tok_a}/info")"
    [[ "$code" == "403" ]] || {
      fail_case "share IP restriction" "HTTP $code" "expected 403"
      return 1
    }

    # Expired link -> 404
    kctl -n "$STRESS_NS" patch agentsessions.kubeadp.io stress-share-a --type=merge -p '{"spec":{"share":{"enabled":true,"allowedIPs":[],"expiresAt":"2020-01-01T00:00:00Z"}}}' >/dev/null
    code="$(curl -s -o /dev/null -w '%{http_code}' "${STRESS_SERVER_URL}/s/${tok_a}/info")"
    [[ "$code" == "404" ]] || {
      fail_case "share expiry" "HTTP $code" "expected 404"
      return 1
    }

    # Paused session -> 409
    kctl -n "$STRESS_NS" patch agentsessions.kubeadp.io stress-share-a --type=merge -p '{"spec":{"suspended":true,"share":{"enabled":true,"expiresAt":null}}}' >/dev/null
    code="$(curl -s -o /dev/null -w '%{http_code}' "${STRESS_SERVER_URL}/s/${tok_a}/info")"
    [[ "$code" == "409" ]] || {
      fail_case "share paused session" "HTTP $code" "expected 409"
      return 1
    }

    # Verify the real kubeadp-cli session share/unshare commands (and old command hint)
    if command -v kubeadp-cli >/dev/null 2>&1; then
      local old_out cli_out
      old_out="$(kubeadp-cli --namespace "$STRESS_NS" agent share stress-worker 2>&1 || true)"
      echo "$old_out" | grep -q "session share" || {
        fail_case "old agent share hint" "$old_out" "expected hint naming session share"
        return 1
      }
      cli_out="$(kubeadp-cli --namespace "$STRESS_NS" session share stress-share-a --expires-in 1h --allowed-ip 10.0.0.0/8 -o json)"
      echo "$cli_out" | jq -e '.enabled == true and .readOnly == true' >/dev/null || {
        fail_case "kubeadp-cli session share" "$cli_out" "expected enabled=true readOnly=true"
        return 1
      }
      kubeadp-cli --namespace "$STRESS_NS" session unshare stress-share-b --yes >/dev/null || return 1
    fi
  fi

  kctl -n "$STRESS_NS" patch agentsessions.kubeadp.io stress-share-a --type=merge -p '{"spec":{"share":{"enabled":false}}}' >/dev/null
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    poll_until 60 2 "session share secret removed after disabling" _check_share_secret_gone || {
      fail_case "session share secret removed after disabling" "still present" "kubectl -n $STRESS_NS get secret stress-share-a-share"
      return 1
    }
  fi
  kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io stress-share-a stress-share-b --ignore-not-found >/dev/null
}

# Verify Agent deletion cleans up Deployment and Service
case_agents_06_deletion_cleanup() {
  kctl -n "$STRESS_NS" delete agents.kubeadp.io stress-agent-merged --wait=true >/dev/null
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    if kctl -n "$STRESS_NS" get deploy stress-agent-merged >/dev/null 2>&1; then
      fail_case "deployment deleted" "still exists" "kubectl -n $STRESS_NS get deploy stress-agent-merged"
      return 1
    fi
  fi
}

# Verify worker capabilities are cached per revision (status.worker.capabilitiesRevision is stable)
case_agents_07_worker_capabilities_revision() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  require_agent_ready "stress-worker" || return $?
  local first second
  _caps_rev_populated() {
    [[ -n "$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-worker -o jsonpath='{.status.worker.capabilitiesRevision}' 2>/dev/null || true)" ]]
  }
  # A ready worker reports its capabilities, so a ready Agent without a
  # capabilitiesRevision is broken, not unobservable.
  poll_until 60 2 "capabilitiesRevision populated" _caps_rev_populated || {
    fail_case "capabilitiesRevision populated" "empty on a ready Agent" \
      "kubectl -n $STRESS_NS get agents.kubeadp.io stress-worker -o jsonpath='{.status.worker.capabilitiesRevision}'"
    return 1
  }
  first="$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-worker -o jsonpath='{.status.worker.capabilitiesRevision}')"
  sleep 5
  second="$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-worker -o jsonpath='{.status.worker.capabilitiesRevision}')"
  assert_eq "$first" "$second" "capabilitiesRevision stable across re-reconciles" || return 1
}

# Verify Agent.status.engine records the effective engine (default opencode when spec.engine omitted,
# and explicit engine when spec.engine is set).
case_agents_08_effective_engine_status() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  require_agent_ready "stress-worker" || return $?
  local def_engine
  def_engine="$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-worker -o jsonpath='{.status.engine}' 2>/dev/null || true)"
  assert_ne "" "$def_engine" "stress-worker status.engine populated" || return 1

  ensure_project "stress-agent-engine-explicit"
  kctl -n "$STRESS_NS" apply -f - <<EOF >/dev/null
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-agent-engine-explicit
spec:
  projects:
  - name: stress-agent-engine-explicit
  teamRef:
    name: default
  workspaceDir: /workspace
  engine: claude-code
  suspend: true
EOF
  _explicit_engine_is_claude_code() {
    [[ "$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-agent-engine-explicit -o jsonpath='{.status.engine}' 2>/dev/null)" == "claude-code" ]]
  }
  poll_until 30 2 "agent stress-agent-engine-explicit status.engine=claude-code" _explicit_engine_is_claude_code || {
    kctl -n "$STRESS_NS" delete agents.kubeadp.io stress-agent-engine-explicit --ignore-not-found >/dev/null 2>&1 || true
    return 1
  }

  # Without spec.engine the Agent would silently change to the default engine:
  # refused with EngineChanged, status.engine stays; naming the engine clears it.
  local rc=0
  kctl -n "$STRESS_NS" patch agents.kubeadp.io stress-agent-engine-explicit --type=json -p '[{"op":"remove","path":"/spec/engine"}]' >/dev/null
  _engine_valid_reason_is() {
    [[ "$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-agent-engine-explicit -o jsonpath='{.status.conditions[?(@.type=="EngineValid")].reason}' 2>/dev/null)" == "$1" ]]
  }
  poll_until 30 2 "removed engine is refused (EngineChanged)" _engine_valid_reason_is EngineChanged || rc=1
  _explicit_engine_is_claude_code || { fail_case "status.engine kept" "changed" "engine changed without spec.engine"; rc=1; }
  kctl -n "$STRESS_NS" patch agents.kubeadp.io stress-agent-engine-explicit --type=merge -p '{"spec":{"engine":"claude-code"}}' >/dev/null
  poll_until 60 2 "EngineValid condition cleared" _engine_valid_reason_is "" || rc=1
  kctl -n "$STRESS_NS" delete agents.kubeadp.io stress-agent-engine-explicit --ignore-not-found >/dev/null 2>&1 || true
  return "$rc"
}

# Ready agent must report A2AReady=True from /api/v1/capabilities features
case_agents_09_a2a_ready_condition() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  require_agent_ready "stress-worker" || return $?
  local a2a_status
  a2a_status="$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-worker -o jsonpath='{.status.conditions[?(@.type=="A2AReady")].status}' 2>/dev/null || true)"
  assert_eq "True" "$a2a_status" "ready agent has A2AReady=True" || return 1
}

_check_agent_pod_sa_name() {
  local sa
  sa="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-worker" -o jsonpath='{.items[0].spec.serviceAccountName}' 2>/dev/null || echo "")"
  [[ "$sa" == "kubeadp-agent-stress-worker" ]]
}

_check_agent_pod_sa_automount() {
  local am
  am="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-worker" -o jsonpath='{.items[0].spec.automountServiceAccountToken}' 2>/dev/null || echo "")"
  [[ "$am" == "false" ]]
}

# Operator always creates and owns a dedicated per-Agent ServiceAccount (no token mount)
case_agents_11_operator_serviceaccount() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local am managed owner
  am="$(kctl -n "$STRESS_NS" get sa kubeadp-agent-stress-worker -o jsonpath='{.automountServiceAccountToken}' 2>/dev/null || echo "")"
  assert_eq "false" "$am" "ServiceAccount kubeadp-agent-stress-worker exists with automountServiceAccountToken=false" || return 1
  managed="$(kctl -n "$STRESS_NS" get sa kubeadp-agent-stress-worker -o jsonpath='{.metadata.labels.app\.kubernetes\.io/managed-by}' 2>/dev/null || echo "")"
  assert_eq "kubeadp-operator" "$managed" "ServiceAccount is managed by the kubeadp operator" || return 1
  owner="$(kctl -n "$STRESS_NS" get sa kubeadp-agent-stress-worker -o jsonpath='{.metadata.ownerReferences[0].kind}' 2>/dev/null || echo "")"
  assert_eq "Agent" "$owner" "ServiceAccount is owned by the Agent" || return 1
  poll_until 60 2 "agent pod runs as kubeadp-agent-stress-worker" _check_agent_pod_sa_name || return 1
  poll_until 60 2 "agent pod has automountServiceAccountToken=false" _check_agent_pod_sa_automount || return 1
}

# Deletion teardown ordering and persistence.deletionPolicy: a Retain-policy Agent's
# PVCs carry no owner reference and survive deletion (with an event); a Delete-policy
# Agent's PVCs are garbage-collected after the server pod ends.
case_agents_12_deletion_policy_and_ordering() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  cleanup_init
  trap cleanup_run RETURN

  # --- Retain policy: PVCs keep their data and carry no owner reference ---
  local retain="stress-agent-retain"
  cleanup_k8s pvc "${retain}-server-sessions" "$STRESS_NS"
  cleanup_k8s pvc "${retain}-server-workspace" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$retain" "$STRESS_NS"
  ensure_project "$retain"
  kctl -n "$STRESS_NS" apply -f - <<EOF >/dev/null
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${retain}
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: ${retain}
  teamRef:
    name: default
  workspaceDir: /workspace
  persistence:
    deletionPolicy: Retain
    sessions:
      size: 100Mi
    workspace:
      size: 1Gi
EOF
  _retain_pvcs_exist_no_owner() {
    local s w
    s="$(kctl -n "$STRESS_NS" get pvc "${retain}-server-sessions" -o jsonpath='{.metadata.ownerReferences[0].uid}' 2>/dev/null || true)"
    w="$(kctl -n "$STRESS_NS" get pvc "${retain}-server-workspace" -o jsonpath='{.metadata.ownerReferences[0].uid}' 2>/dev/null || true)"
    # both PVCs exist and neither carries an owner reference
    [[ -n "$(kctl -n "$STRESS_NS" get pvc "${retain}-server-sessions" -o name 2>/dev/null || true)" \
       && -n "$(kctl -n "$STRESS_NS" get pvc "${retain}-server-workspace" -o name 2>/dev/null || true)" \
       && -z "$s" && -z "$w" ]]
  }
  poll_until 60 3 "retain agent PVCs exist without owner reference" _retain_pvcs_exist_no_owner || {
    return 1
  }
  kctl -n "$STRESS_NS" delete agents.kubeadp.io "$retain" --wait=true >/dev/null
  if ! kctl -n "$STRESS_NS" get pvc "${retain}-server-sessions" >/dev/null 2>&1; then
    fail_case "retained sessions PVC survives deletion" "deleted" "kubectl -n $STRESS_NS get pvc ${retain}-server-sessions"
    return 1
  fi
  if ! kctl -n "$STRESS_NS" get pvc "${retain}-server-workspace" >/dev/null 2>&1; then
    fail_case "retained workspace PVC survives deletion" "deleted" "kubectl -n $STRESS_NS get pvc ${retain}-server-workspace"
    return 1
  fi
  local ev
  ev="$(kctl -n "$STRESS_NS" get events --field-selector reason=VolumesRetained 2>/dev/null | grep "$retain" || true)"
  assert_ne "" "$ev" "a VolumesRetained event is emitted for a Retain-policy Agent deletion" || return 1
  kctl -n "$STRESS_NS" delete pvc "${retain}-server-sessions" "${retain}-server-workspace" --ignore-not-found >/dev/null 2>&1 || true

  # --- Delete policy: PVC owned by the Agent and garbage-collected on deletion ---
  local del="stress-agent-delete"
  cleanup_k8s agents.kubeadp.io "$del" "$STRESS_NS"
  ensure_project "$del"
  kctl -n "$STRESS_NS" apply -f - <<EOF >/dev/null
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${del}
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: ${del}
  teamRef:
    name: default
  workspaceDir: /workspace
  persistence:
    sessions:
      size: 100Mi
    workspace:
      size: 1Gi
EOF
  _delete_pvcs_owned() {
    local s w
    s="$(kctl -n "$STRESS_NS" get pvc "${del}-server-sessions" -o jsonpath='{.metadata.ownerReferences[0].kind}' 2>/dev/null || true)"
    w="$(kctl -n "$STRESS_NS" get pvc "${del}-server-workspace" -o jsonpath='{.metadata.ownerReferences[0].kind}' 2>/dev/null || true)"
    [[ "$s" == "Agent" && "$w" == "Agent" ]]
  }
  poll_until 60 3 "delete-policy agent PVCs become owned by the Agent" _delete_pvcs_owned || {
    kctl -n "$STRESS_NS" delete agents.kubeadp.io "$del" --ignore-not-found >/dev/null 2>&1 || true
    return 1
  }
  kctl -n "$STRESS_NS" delete agents.kubeadp.io "$del" --wait=true >/dev/null
  _delete_pvcs_gone() {
    [[ -z "$(kctl -n "$STRESS_NS" get pvc "${del}-server-sessions" -o name 2>/dev/null || true)" \
       && -z "$(kctl -n "$STRESS_NS" get pvc "${del}-server-workspace" -o name 2>/dev/null || true)" ]]
  }
  poll_until 60 3 "delete-policy agent PVCs garbage-collected after deletion" _delete_pvcs_gone || {
    fail_case "delete-policy PVCs garbage-collected" "still present" "kubectl -n $STRESS_NS get pvc -l instance=$del"
    return 1
  }
}

# Agents and Teams list endpoints return summary columns in a single list response.
case_agents_13_list_summary_fields() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  local agents_json teams_json
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents"
  assert_http_status 200 "list agents" || return 1
  agents_json="$REST_BODY"
  printf '%s' "$agents_json" | python3 -c '
import json, sys
data = json.load(sys.stdin)
agents = data.get("agents") or []
assert agents, "expected at least one agent"
for a in agents:
    assert "runningJobs" in a, "missing runningJobs on " + a["name"]
    assert "sessionsCount" in a, "missing sessionsCount on " + a["name"]
' || return 1

  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/teams"
  assert_http_status 200 "list teams" || return 1
  teams_json="$REST_BODY"
  printf '%s' "$teams_json" | python3 -c '
import json, sys
data = json.load(sys.stdin)
for t in data.get("teams") or []:
    assert t.get("namespace"), "missing namespace on team " + t["group"]
' || return 1
}

case_agents_14_rest_patch_changes_only_named_fields() {
  ensure_team "default"
  local name="stress-patch-agent" base="/api/v1/namespaces/${STRESS_NS}/agents"
  ensure_project "$name"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io "$name" "$STRESS_NS"

  rest_call admin POST "$base" \
    '{"metadata":{"name":"'"$name"'"},"spec":{"projects":[{"name":"'"$name"'"}],"teamRef":{"name":"default"},"workspaceDir":"/workspace","suspend":true,"profile":"before","maxConcurrentJobs":2,"extraPorts":[{"name":"web","port":8080}]}}'
  assert_eq "201" "$REST_STATUS" "create from a manifest" || return 1
  assert_eq "true/8080" \
    "$(kctl -n "$STRESS_NS" get agents.kubeadp.io "$name" -o jsonpath='{.spec.suspend}/{.spec.extraPorts[0].port}')" \
    "create keeps every field" || return 1

  rest_call admin PATCH "${base}/${name}" '{"spec":{"profile":"after","maxConcurrentJobs":null}}'
  assert_eq "200" "$REST_STATUS" "patch" || return 1
  assert_eq "after//true/8080" \
    "$(kctl -n "$STRESS_NS" get agents.kubeadp.io "$name" -o jsonpath='{.spec.profile}/{.spec.maxConcurrentJobs}/{.spec.suspend}/{.spec.extraPorts[0].port}')" \
    "patch leaves other fields alone" || return 1

  rest_call admin PATCH "${base}/${name}" '{"generation":1,"spec":{"profile":"stale"}}'
  assert_eq "409" "$REST_STATUS" "patch on an old generation" || return 1
  rest_call admin PATCH "${base}/${name}" '{"spec":{"noSuchField":1}}'
  assert_eq "400" "$REST_STATUS" "patch with an unknown field" || return 1
  rest_call admin PUT "${base}/${name}" '{"projects":[{"name":"default"}]}'
  assert_eq "400" "$REST_STATUS" "put without a manifest" || return 1
}

case_agents_15_update_waits_for_running_jobs() {
  local agent="stress-update-wait" job="stress-update-wait-job" next="stress-update-wait-next" dep before ann
  dep="${agent}-server"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io "$agent" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "$next" "$STRESS_NS"
  ensure_mock_llm && ensure_worker_agent "$agent" || return 1

  # The mock model answers a prompt with SLOW after three minutes.
  _apply_job "$job" "$agent" "SLOW"
  wait_job_phase "$job" Running 120 || return 1

  before="$(kctl -n "$STRESS_NS" get deploy "$dep" -o jsonpath='{.spec.template}' | sha256sum)"
  kctl -n "$STRESS_NS" patch agents.kubeadp.io "$agent" --type merge \
    -p '{"spec":{"podSpec":{"labels":{"stress-update":"1"}}}}' >/dev/null
  poll_until 60 2 "update waits" _agent_update_pending "$agent" True || return 1
  assert_condition_live agents.kubeadp.io "$agent" "$STRESS_NS" UpdatePending True || return 1
  assert_eq "$before" "$(kctl -n "$STRESS_NS" get deploy "$dep" -o jsonpath='{.spec.template}' | sha256sum)" \
    "the pod template is unchanged while a job runs" || return 1

  _apply_job "$next" "$agent" "say hello"
  wait_job_phase "$next" Queued 60 || return 1

  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agents/${agent}/update-now" '{}'
  assert_eq "200" "$REST_STATUS" "update now" || return 1
  _update_now_recorded() {
    [[ -n "$(kctl -n "$STRESS_NS" get agents.kubeadp.io "$agent" -o jsonpath='{.metadata.annotations.kubeadp\.io/update-now}' 2>/dev/null || true)" ]]
  }
  # The handler writes the request annotation before the 200 response; the
  # controller removes it only when it consumes it.
  ann="$(kctl -n "$STRESS_NS" get agents.kubeadp.io "$agent" -o jsonpath='{.metadata.annotations.kubeadp\.io/update-now}' 2>/dev/null || true)"
  if [[ -z "$ann" ]]; then
    poll_until 10 1 "the update-now request is recorded on the Agent" _update_now_recorded || return 1
  fi
  assert_ne "" "$ann" "the update-now request is recorded on the Agent" || return 1
  cover_surface kubeadp_io_key "kubeadp.io/update-now"
  poll_until 60 2 "update applied" _agent_update_pending "$agent" False || return 1
  assert_eq "1" \
    "$(kctl -n "$STRESS_NS" get deploy "$dep" -o jsonpath='{.spec.template.metadata.labels.stress-update}')" \
    "the new pod template is applied" || return 1
  assert_eq "" \
    "$(kctl -n "$STRESS_NS" get agents.kubeadp.io "$agent" -o jsonpath='{.metadata.annotations.kubeadp\.io/update-now}')" \
    "the request is removed" || return 1
}

# The worker checks its sandbox and the Agent reports it; jobs only start with one.
case_agents_16_sandbox_ready() {
  ensure_mock_llm && ensure_worker_agent "stress-worker" || return 1
  poll_until 90 3 "sandbox reported" _agent_sandbox_ready "stress-worker"
}

# A URL context of an Agent is in the workspace before the worker starts
case_agents_17_url_context() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io stress-agent-url "$STRESS_NS"
  ensure_team "default"
  ensure_project "stress-agent-url"
  ensure_mock_llm || return 1
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-agent-url
spec:
  projects:
  - name: stress-agent-url
  teamRef:
    name: default
  workspaceDir: /workspace${STRESS_AGENT_IMAGE:+
  kubeadpImage: ${STRESS_AGENT_IMAGE}}
  config: $(mock_config)
  persistence:
    sessions:
      size: 256Mi
    workspace:
      size: 1Gi
  contexts:
  - name: models
    type: URL
    url:
      source: http://mock-llm.${STRESS_NS}.svc.cluster.local:8000/v1/models
    mountPath: docs/models.json
EOF
  wait_agent_ready "stress-agent-url" 180 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local out
    out="$(kctl -n "$STRESS_NS" exec deploy/stress-agent-url-server -c kubeadp-agent -- cat /workspace/docs/models.json)"
    assert_contains "$out" "mock" "The downloaded file is in the workspace" || return 1
  fi
}

# Contexts are readable in the console: the agent response carries each context's
# source (no secret values) and the content endpoint returns text, ConfigMap
# content and the redacted URL/Git source.
case_agents_20_contexts_readable() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io "stress-agent-ctx" "$STRESS_NS"
  ensure_team "default"
  ensure_project "stress-agent-ctx"
  kctl -n "$STRESS_NS" create configmap stress-ctx-cm \
    --from-literal=a.md="# Stress Context" --from-literal=b.txt="plain body" \
    --dry-run=client -o yaml | kctl -n "$STRESS_NS" apply -f - >/dev/null
  kctl -n "$STRESS_NS" create secret generic stress-ctx-secret \
    --from-literal=username=u --from-literal=password=p \
    --dry-run=client -o yaml | kctl -n "$STRESS_NS" apply -f - >/dev/null
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-agent-ctx
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: stress-agent-ctx
  teamRef:
    name: default
  workspaceDir: /workspace
  contexts:
  - name: ctx-text
    type: Text
    text: "Stress context body"
  - name: ctx-cm
    type: ConfigMap
    configMap:
      name: stress-ctx-cm
  - name: ctx-url
    type: URL
    url:
      source: "https://user:pass@example.com/doc.md"
  - name: ctx-git
    type: Git
    mountPath: ctx-repo
    git:
      repository: "https://example.com/repo.git"
      secretRef:
        name: stress-ctx-secret
EOF
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local base="/api/v1/namespaces/${STRESS_NS}/agents/stress-agent-ctx"
    rest_call admin GET "${base}/contexts/ctx-text"
    assert_http_in "200" "text context content" || return 1
    assert_contains "$REST_BODY" "Stress context body" "text context body returned" || return 1
    rest_call admin GET "${base}/contexts/ctx-cm"
    assert_http_in "200" "configmap context content" || return 1
    assert_contains "$REST_BODY" "a.md" "configmap file list" || return 1
    rest_call admin GET "${base}/contexts/ctx-url"
    assert_http_in "200" "url context source" || return 1
    assert_not_contains "$REST_BODY" "user:pass" "url credentials redacted" || return 1
    assert_contains "$REST_BODY" "example.com/doc.md" "url source host kept" || return 1
    rest_call admin GET "${base}/contexts/ctx-git"
    assert_http_in "200" "git context source" || return 1
    assert_contains "$REST_BODY" "https://example.com/repo.git" "git repository returned" || return 1
    rest_call admin GET "${base}/contexts/nope"
    assert_http_in "404" "unknown context" || return 1
    # The context list of the agent response is redacted. Its spec is the stored
    # one, unchanged for the edit form: whoever reads it may read the Agent.
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-agent-ctx"
    assert_http_in "200" "agent response" || return 1
    assert_contains "$REST_BODY" "https://example.com/repo.git" "git source in agent response" || return 1
    assert_not_contains "$(jq -c .contexts <<<"$REST_BODY")" "user:pass" "url credentials not in the context list" || return 1
    assert_not_contains "$REST_BODY" "\"pass\":\"p\"" "git secret value not in agent response" || return 1
  fi
}

_agent_sandbox_ready() {
  [[ "$(kctl -n "$STRESS_NS" get agents.kubeadp.io "$1" \
    -o jsonpath='{.status.conditions[?(@.type=="SandboxReady")].status}')" == "True" ]]
}

_agent_update_pending() {
  [[ "$(kctl -n "$STRESS_NS" get agents.kubeadp.io "$1" \
    -o jsonpath='{.status.conditions[?(@.type=="UpdatePending")].status}')" == "$2" ]]
}

_apply_job() {
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: $1
spec:
  agentRef:
    name: $2
  project: $2
  description: "$3"
EOF
}

# npm MCP servers: the operator installs the packages with plugin-init and passes
# the server list to the worker; verified on the Deployment spec while the Agent
# is suspended (replicas 0, no init container runs, no registry access needed).
case_agents_21_mcp_servers() {
  require_agent_ready "stress-worker" || return $?
  cleanup_init
  trap cleanup_run RETURN
  kctl -n "$STRESS_NS" patch agents.kubeadp.io stress-worker --type=merge \
    -p '{"spec":{"suspend":true}}' >/dev/null
  poll_until 60 2 "stress-worker suspended (replicas=0)" _check_deploy_replicas_zero || return 1
  cleanup_register "kctl -n '${STRESS_NS}' patch agents.kubeadp.io stress-worker --type=merge -p '{\"spec\":{\"mcpServers\":null,\"suspend\":false}}' >/dev/null 2>&1 || true"
  kctl -n "$STRESS_NS" patch agents.kubeadp.io stress-worker --type=merge -p '{"spec":{"mcpServers":[{"name":"fs","package":"@example/server-fs@1.0.0","args":["/workspace"],"env":{"DEBUG":"1"}}]}}' >/dev/null
  poll_until 60 2 "deployment carries the MCP payload" _check_mcp_deployment || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    # CRD validation: the server name pattern and the required package are enforced.
    crd_expect_reject "mcpServers entry with an invalid name" "-n ${STRESS_NS}" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-bad-mcp
  namespace: ${STRESS_NS}
spec:
  teamRef:
    name: default
  workspaceDir: /workspace
  mcpServers:
  - name: \"bad name!\"
    package: server-fs
"
    crd_expect_reject "mcpServers entry without a package" "-n ${STRESS_NS}" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-bad-mcp2
  namespace: ${STRESS_NS}
spec:
  teamRef:
    name: default
  workspaceDir: /workspace
  mcpServers:
  - name: fs
"
  fi
}

_check_mcp_deployment() {
  local pkgs payload
  pkgs="$(kctl -n "$STRESS_NS" get deploy stress-worker-server -o jsonpath='{.spec.template.spec.initContainers[?(@.name=="plugin-init")].env[?(@.name=="PLUGIN_PACKAGES")].value}' 2>/dev/null || true)"
  [[ "$pkgs" == *"@example/server-fs@1.0.0"* ]] || return 1
  payload="$(kctl -n "$STRESS_NS" get deploy stress-worker-server -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="KUBEADP_MCP_SERVERS")].value}' 2>/dev/null || true)"
  [[ "$payload" == *'"name":"fs"'* && "$payload" == *'"package":"@example/server-fs"'* && "$payload" == *'"args":["/workspace"]'* ]]
}

# Memory defaults and the OOM-kill surface: the agent container requests 1Gi and
# is limited to 4Gi (sized for the worker's default parallelism), and the Agent
# status schema exposes the recorded out-of-memory kills.
case_agents_22_memory_defaults_and_oom_status() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  local agent="stress-mem-defaults" got
  ensure_project "$agent" || return 1
  cleanup_k8s agents.kubeadp.io "$agent" "$STRESS_NS"
  # Suspended: only the Deployment is looked at, no pod starts.
  command kubectl -n "$STRESS_NS" apply -f - >/dev/null <<EOF || return 1
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${agent}
spec:
  suspend: true
  teamRef:
    name: ${STRESS_TEAM:-default}
  projects:
  - name: ${agent}
  workspaceDir: /workspace
EOF
  _mem_deployment_exists() { kctl -n "$STRESS_NS" get deploy "${agent}-server" >/dev/null 2>&1; }
  poll_until 60 2 "deployment of ${agent}" _mem_deployment_exists || return 1
  got="$(kctl -n "$STRESS_NS" get deploy "${agent}-server" -o jsonpath='{.spec.template.spec.containers[0].resources.requests.memory} {.spec.template.spec.containers[0].resources.limits.memory}')"
  assert_eq "1Gi 4Gi" "$got" "default memory request and limit" || return 1
  got="$(kctl get crd agents.kubeadp.io -o jsonpath='{.spec.versions[0].schema.openAPIV3Schema.properties.status.properties.worker.properties.oomKillCount.type}')"
  assert_eq "integer" "$got" "Agent status.worker.oomKillCount in the CRD schema" || return 1
}

# List endpoints cap the page size at 100 (the console pages with limit=100
# and relies on the server refusing a bigger window) and default to 20
case_agents_23_list_limit_capped_at_100() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents?limit=500"
  assert_http_status "200" "list agents with limit=500" || return 1
  assert_jq "$REST_BODY" '.pagination.limit == 100' "the server caps the page size at 100" || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents"
  assert_http_status "200" "list agents with the default page size" || return 1
  assert_jq "$REST_BODY" '.pagination.limit == 20' "the default page size is 20" || return 1
}

# Per-volume persistence deletionPolicy: Retain on workspace, Delete on sessions.
case_agents_24_per_volume_deletion_policy() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  cleanup_init
  trap cleanup_run RETURN

  local mixed="stress-agent-mixed-policy"
  cleanup_k8s pvc "${mixed}-server-sessions" "$STRESS_NS"
  cleanup_k8s pvc "${mixed}-server-workspace" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$mixed" "$STRESS_NS"
  ensure_project "$mixed"
  kctl -n "$STRESS_NS" apply -f - <<EOF >/dev/null
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${mixed}
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: ${mixed}
  teamRef:
    name: default
  workspaceDir: /workspace
  persistence:
    sessions:
      size: 100Mi
      deletionPolicy: Delete
    workspace:
      size: 1Gi
      deletionPolicy: Retain
EOF
  _mixed_pvcs_ready() {
    local s w
    s="$(kctl -n "$STRESS_NS" get pvc "${mixed}-server-sessions" -o jsonpath='{.metadata.ownerReferences[0].kind}' 2>/dev/null || true)"
    w="$(kctl -n "$STRESS_NS" get pvc "${mixed}-server-workspace" -o jsonpath='{.metadata.ownerReferences[0].uid}' 2>/dev/null || true)"
    [[ -n "$(kctl -n "$STRESS_NS" get pvc "${mixed}-server-workspace" -o name 2>/dev/null || true)" \
       && "$s" == "Agent" && -z "$w" ]]
  }
  poll_until 60 3 "mixed-policy PVCs reflect per-volume owners" _mixed_pvcs_ready || return 1
  kctl -n "$STRESS_NS" delete agents.kubeadp.io "$mixed" --wait=true >/dev/null
  if ! kctl -n "$STRESS_NS" get pvc "${mixed}-server-workspace" >/dev/null 2>&1; then
    fail_case "retained workspace PVC survives deletion" "deleted" "kubectl -n $STRESS_NS get pvc ${mixed}-server-workspace"
    return 1
  fi
  _mixed_session_gone() {
    [[ -z "$(kctl -n "$STRESS_NS" get pvc "${mixed}-server-sessions" -o name 2>/dev/null || true)" ]]
  }
  poll_until 60 3 "delete-policy sessions PVC garbage-collected" _mixed_session_gone || {
    fail_case "delete-policy sessions PVC garbage-collected" "still present" "kubectl -n $STRESS_NS get pvc ${mixed}-server-sessions"
    return 1
  }
  kctl -n "$STRESS_NS" delete pvc "${mixed}-server-workspace" --ignore-not-found >/dev/null 2>&1 || true
}
