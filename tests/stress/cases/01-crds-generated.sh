#!/usr/bin/env bash
# Generated CRD schema positive/negative cases from charts/kubeadp/crds/*.yaml
# Regenerate with: python3 tests/stress/gen-cases.py

GEN_OUT=""
GEN_RC=0
# _gen_apply <ns|- > <manifest-json>: dry-run=server apply, capture output.
_gen_apply() {
  local ns="$1" m="${2//\$\{STRESS_NS\}/$STRESS_NS}"
  GEN_RC=0
  if [[ "$ns" == "-" ]]; then
    GEN_OUT=$(kubectl apply -f - --dry-run=server <<<"$m" 2>&1) || GEN_RC=$?
  else
    GEN_OUT=$(kubectl -n "$ns" apply -f - --dry-run=server <<<"$m" 2>&1) || GEN_RC=$?
  fi
}
# _gen_ok <desc>: the last _gen_apply must have been accepted.
_gen_ok() {
  if [[ "$GEN_RC" -ne 0 ]]; then
    fail_case "valid object accepted: $1" "rejected: $GEN_OUT" "kubectl apply --dry-run=server"
    return 1
  fi
  return 0
}
# _gen_reject <desc> <expected-text>: the last _gen_apply must have been
# rejected, and the error must name the field or the rule (expected text).
_gen_reject() {
  local desc="$1" want="$2"
  if [[ "$GEN_RC" -eq 0 ]]; then
    fail_case "$desc rejected" "accepted: $GEN_OUT" "kubectl apply --dry-run=server"
    return 1
  fi
  if [[ -n "$want" ]] && ! grep -qF -- "$want" <<<"$GEN_OUT"; then
    fail_case "$desc rejected with expected error" "got: $GEN_OUT (wanted: $want)" "kubectl apply --dry-run=server"
    return 1
  fi
  return 0
}
# _gen_exists <plural> <name>: true while the object exists.
_gen_exists() {
  kctl -n "$STRESS_NS" get "$1" "$2" >/dev/null 2>&1
}

# CRD A2APolicy enum field spec.rules[].actions[]: all values valid, bogus value rejected
case_crds_011_a2apolicy_enum_rules_actions() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "from": {"principalKind": "agent"}, "actions": ["send"]}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value send accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "from": {"principalKind": "agent"}, "actions": ["reply"]}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value reply accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "from": {"principalKind": "agent"}, "actions": ["read-task"]}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value read-task accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "from": {"principalKind": "agent"}, "actions": ["list"]}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value list accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "from": {"principalKind": "agent"}, "actions": ["interrupt"]}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value interrupt accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "from": {"principalKind": "agent"}, "actions": ["jobs:start"]}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value jobs:start accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "from": {"principalKind": "agent"}, "actions": ["jobs:control"]}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value jobs:control accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "from": {"principalKind": "agent"}, "actions": ["NotAValue"]}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD A2APolicy enum field spec.rules[].effect: all values valid, bogus value rejected
case_crds_012_a2apolicy_enum_rules_effect() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "from": {"principalKind": "agent"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Allow accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Deny", "from": {"principalKind": "agent"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Deny accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "NotAValue", "from": {"principalKind": "agent"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD A2APolicy enum field spec.rules[].from.principalKind: all values valid, bogus value rejected
case_crds_013_a2apolicy_enum_rules_from_principalkind() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "from": {"principalKind": "agent"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value agent accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "from": {"principalKind": "session"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value session accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "from": {"principalKind": "job"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value job accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "from": {"principalKind": "NotAValue"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD A2APolicy enum field spec.rules[].to.principalKind: all values valid, bogus value rejected
case_crds_014_a2apolicy_enum_rules_to_principalkind() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "to": {"principalKind": "agent"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value agent accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "to": {"principalKind": "session"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value session accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "to": {"principalKind": "job"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value job accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "to": {"principalKind": "NotAValue"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD A2APolicy CEL rule: an A2A principal selector must match on at least one field
case_crds_015_a2apolicy_cel_an_a2a_principal_selector_must() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "from": {"principalKind": "agent"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule an A2A principal selector must match on at least one field" || return 1
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "from": {}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: an A2A principal selector must match on at least one field" 'an A2A principal selector must match on at least one field' || return 1
}

# CRD A2APolicy CEL rule: an A2A principal selector must match on at least one field
case_crds_016_a2apolicy_cel_an_a2a_principal_selector_must_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "from": {"principalKind": "agent"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule an A2A principal selector must match on at least one field" || return 1
  _gen_apply $STRESS_NS '{"spec": {"rules": [{"name": "gen-rule", "effect": "Allow", "to": {}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: an A2A principal selector must match on at least one field" 'an A2A principal selector must match on at least one field' || return 1
}

# CRD Agent enum field spec.engine: all values valid, bogus value rejected
case_crds_017_agent_enum_engine() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "engine": "opencode"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value opencode accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "engine": "antigravity"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value antigravity accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "engine": "claude-code"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value claude-code accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "engine": "NotAValue"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD Agent enum field spec.extraPorts[].protocol: all values valid, bogus value rejected
case_crds_018_agent_enum_extraports_protocol() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "extraPorts": [{"name": "gen-port", "port": 9100, "protocol": "TCP"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value TCP accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "extraPorts": [{"name": "gen-port", "port": 9100, "protocol": "UDP"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value UDP accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "extraPorts": [{"name": "gen-port", "port": 9100, "protocol": "NotAValue"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD Agent enum field spec.hosts[]: all values valid, bogus value rejected
case_crds_019_agent_enum_hosts() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "hosts": ["jobs"]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value jobs accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "hosts": ["sessions"]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value sessions accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "hosts": ["NotAValue"]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD Agent enum field spec.persistence.deletionPolicy: all values valid, bogus value rejected
case_crds_020_agent_enum_persistence_deletionpolicy() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "persistence": {"deletionPolicy": "Delete", "sessions": {"size": "1Gi"}, "workspace": {"size": "1Gi"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Delete accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "persistence": {"deletionPolicy": "Retain", "sessions": {"size": "1Gi"}, "workspace": {"size": "1Gi"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Retain accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "persistence": {"deletionPolicy": "NotAValue", "sessions": {"size": "1Gi"}, "workspace": {"size": "1Gi"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD Agent enum field spec.persistence.sessions.deletionPolicy: all values valid, bogus value rejected
case_crds_021_agent_enum_persistence_sessions_deletionp() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "persistence": {"sessions": {"size": "1Gi", "deletionPolicy": "Delete"}, "workspace": {"size": "1Gi"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Delete accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "persistence": {"sessions": {"size": "1Gi", "deletionPolicy": "Retain"}, "workspace": {"size": "1Gi"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Retain accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "persistence": {"sessions": {"size": "1Gi", "deletionPolicy": "NotAValue"}, "workspace": {"size": "1Gi"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD Agent enum field spec.persistence.workspace.deletionPolicy: all values valid, bogus value rejected
case_crds_022_agent_enum_persistence_workspace_deletion() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "persistence": {"sessions": {"size": "1Gi"}, "workspace": {"size": "1Gi", "deletionPolicy": "Delete"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Delete accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "persistence": {"sessions": {"size": "1Gi"}, "workspace": {"size": "1Gi", "deletionPolicy": "Retain"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Retain accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "persistence": {"sessions": {"size": "1Gi"}, "workspace": {"size": "1Gi", "deletionPolicy": "NotAValue"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD Agent enum field spec.plugins[].target: all values valid, bogus value rejected
case_crds_023_agent_enum_plugins_target() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "plugins": [{"name": "gen-plugin", "target": "server"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value server accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "plugins": [{"name": "gen-plugin", "target": "tui"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value tui accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "plugins": [{"name": "gen-plugin", "target": "NotAValue"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD Agent enum field spec.quota.provider.enforcement: all values valid, bogus value rejected
case_crds_024_agent_enum_quota_provider_enforcement() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "quota": {"provider": {"enforcement": "Off"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Off accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "quota": {"provider": {"enforcement": "Audit"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Audit accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "quota": {"provider": {"enforcement": "Warn"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Warn accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "quota": {"provider": {"enforcement": "Strict"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Strict accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "quota": {"provider": {"enforcement": "NotAValue"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD Agent duration field spec.podSpec.extraVolumes[].projected.sources[].serviceAccountToken.expirationSeconds valid/invalid
case_crds_025_agent_dur_podspec_extravolumes_projected() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "podSpec": {"extraVolumes": [{"name": "gen-vol", "projected": {"sources": [{"serviceAccountToken": {"path": "token", "expirationSeconds": 3600}}]}}]}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_ok "duration field spec.podSpec.extraVolumes[].projected.sources[].serviceAccountToken.expirationSeconds accepts valid value" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "podSpec": {"extraVolumes": [{"name": "gen-vol", "projected": {"sources": [{"serviceAccountToken": {"path": "token", "expirationSeconds": "forever"}}]}}]}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_reject "duration field spec.podSpec.extraVolumes[].projected.sources[].serviceAccountToken.expirationSeconds rejects invalid value" expirationSeconds || return 1
}

# CRD Agent duration field spec.podSpec.lifecycle.postStart.sleep valid/invalid
case_crds_026_agent_dur_podspec_lifecycle_poststart_sl() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "podSpec": {"lifecycle": {"postStart": {"sleep": {"seconds": 5}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_ok "duration field spec.podSpec.lifecycle.postStart.sleep accepts valid value" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "podSpec": {"lifecycle": {"postStart": {"sleep": {"seconds": "forever"}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_reject "duration field spec.podSpec.lifecycle.postStart.sleep rejects invalid value" sleep || return 1
}

# CRD Agent duration field spec.podSpec.lifecycle.preStop.sleep valid/invalid
case_crds_027_agent_dur_podspec_lifecycle_prestop_slee() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "podSpec": {"lifecycle": {"preStop": {"sleep": {"seconds": 5}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_ok "duration field spec.podSpec.lifecycle.preStop.sleep accepts valid value" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "podSpec": {"lifecycle": {"preStop": {"sleep": {"seconds": "forever"}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_reject "duration field spec.podSpec.lifecycle.preStop.sleep rejects invalid value" sleep || return 1
}

# CRD Agent duration field spec.quota.windowSeconds valid/invalid
case_crds_028_agent_dur_quota_windowseconds() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "quota": {"maxJobStarts": 5, "windowSeconds": 300}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_ok "duration field spec.quota.windowSeconds accepts valid value" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "quota": {"maxJobStarts": 5, "windowSeconds": "forever"}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_reject "duration field spec.quota.windowSeconds rejects invalid value" windowSeconds || return 1
}

# CRD Agent duration field spec.standby.idleTimeout valid/invalid
case_crds_029_agent_dur_standby_idletimeout() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "standby": {"idleTimeout": "30s"}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_ok "duration field spec.standby.idleTimeout accepts valid value" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "standby": {"idleTimeout": "forever"}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_reject "duration field spec.standby.idleTimeout rejects invalid value" idleTimeout || return 1
}

# CRD Agent duration field spec.worker.a2a.inboxTtlSecs valid/invalid
case_crds_030_agent_dur_worker_a2a_inboxttlsecs() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "worker": {"a2a": {"inboxTtlSecs": 600}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_ok "duration field spec.worker.a2a.inboxTtlSecs accepts valid value" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "worker": {"a2a": {"inboxTtlSecs": "forever"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_reject "duration field spec.worker.a2a.inboxTtlSecs rejects invalid value" inboxTtlSecs || return 1
}

# CRD Agent duration field spec.worker.maxRuntime valid/invalid
case_crds_031_agent_dur_worker_maxruntime() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "worker": {"maxRuntime": "30m"}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_ok "duration field spec.worker.maxRuntime accepts valid value" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "worker": {"maxRuntime": 42}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_reject "duration field spec.worker.maxRuntime rejects invalid value" maxRuntime || return 1
}

# CRD Agent CEL rule: spec.sessions and deprecated spec.orchestrator cannot both be set
case_crds_032_agent_cel_spec_sessions_and_deprecated_s() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule spec.sessions and deprecated spec.orchestrator cannot both be set" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "sessions": {}, "orchestrator": {}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: spec.sessions and deprecated spec.orchestrator cannot both be set" 'spec.sessions and deprecated spec.orchestrator cannot both be set' || return 1
}

# CRD Agent CEL rule: spec.sessions requires sessions in spec.hosts
case_crds_033_agent_cel_spec_sessions_requires_session() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule spec.sessions requires sessions in spec.hosts" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "hosts": ["jobs"], "sessions": {}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: spec.sessions requires sessions in spec.hosts" 'spec.sessions requires sessions in spec.hosts' || return 1
}

# CRD Agent CEL rule: spec.config and spec.configRef are mutually exclusive
case_crds_034_agent_cel_spec_config_and_spec_configref() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule spec.config and spec.configRef are mutually exclusive" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "config": {"opencode": {}}, "configRef": {"configMapRef": {"name": "gen-cm"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: spec.config and spec.configRef are mutually exclusive" 'spec.config and spec.configRef are mutually exclusive' || return 1
}

# CRD Agent CEL rule: either configMapRef or secretRef must be specified
case_crds_035_agent_cel_either_configmapref_or_secretr() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule either configMapRef or secretRef must be specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "caBundle": {}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: either configMapRef or secretRef must be specified" 'either configMapRef or secretRef must be specified' || return 1
}

# CRD Agent CEL rule: only one of configMapRef or secretRef can be specified
case_crds_036_agent_cel_only_one_of_configmapref_or_se() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule only one of configMapRef or secretRef can be specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "caBundle": {"configMapRef": {"name": "gen-a"}, "secretRef": {"name": "gen-b"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: only one of configMapRef or secretRef can be specified" 'only one of configMapRef or secretRef can be specified' || return 1
}

# CRD Agent CEL rule: keepTokens must be smaller than thresholdTokens
case_crds_037_agent_cel_keeptokens_must_be_smaller_tha() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule keepTokens must be smaller than thresholdTokens" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "compaction": {"keepTokens": 2000, "thresholdTokens": 1000}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: keepTokens must be smaller than thresholdTokens" 'keepTokens must be smaller than thresholdTokens' || return 1
}

# CRD Agent CEL rule: either configMapRef or secretRef must be specified
case_crds_038_agent_cel_either_configmapref_or_secretr_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule either configMapRef or secretRef must be specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "configRef": {}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: either configMapRef or secretRef must be specified" 'either configMapRef or secretRef must be specified' || return 1
}

# CRD Agent CEL rule: only one of configMapRef or secretRef can be specified
case_crds_039_agent_cel_only_one_of_configmapref_or_se_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule only one of configMapRef or secretRef can be specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "configRef": {"configMapRef": {"name": "gen-a"}, "secretRef": {"name": "gen-b"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: only one of configMapRef or secretRef can be specified" 'only one of configMapRef or secretRef can be specified' || return 1
}

# CRD Agent CEL rule: env can only be set when secretRef.key is specified
case_crds_040_agent_cel_env_can_only_be_set_when_secre() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule env can only be set when secretRef.key is specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "credentials": [{"name": "gen-cred", "secretRef": {"name": "gen-secret"}, "env": "GEN_VAR"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: env can only be set when secretRef.key is specified" 'env can only be set when secretRef.key is specified' || return 1
}

# CRD Agent CEL rule: portEnd must be >= portStart
case_crds_041_agent_cel_portend_must_be_portstart() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule portEnd must be >= portStart" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "hosts": ["sessions"], "sessions": {"preview": {"portStart": 9000, "portEnd": 8000}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: portEnd must be >= portStart" 'portEnd must be >= portStart' || return 1
}

# CRD Agent CEL rule: at most 100 preview ports
case_crds_042_agent_cel_at_most_100_preview_ports() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule at most 100 preview ports" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "hosts": ["sessions"], "sessions": {"preview": {"portStart": 9000, "portEnd": 9200}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: at most 100 preview ports" 'at most 100 preview ports' || return 1
}

# CRD Agent CEL rule: size must be a valid resource quantity (e.g. '1Gi', '512Mi') when set
case_crds_043_agent_cel_size_must_be_a_valid_resource() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule size must be a valid resource quantity (e.g. '1Gi', '512Mi') when set" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "persistence": {"sessions": {"size": "1gib"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: size must be a valid resource quantity (e.g. '1Gi', '512Mi') when set" 'size must be a valid resource quantity (e.g. '"'"'1Gi'"'"', '"'"'512Mi'"'"') when set' || return 1
}

# CRD Agent CEL rule: size must be a valid resource quantity (e.g. '1Gi', '512Mi') when set
case_crds_044_agent_cel_size_must_be_a_valid_resource_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule size must be a valid resource quantity (e.g. '1Gi', '512Mi') when set" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "persistence": {"workspace": {"size": "1gib"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: size must be a valid resource quantity (e.g. '1Gi', '512Mi') when set" 'size must be a valid resource quantity (e.g. '"'"'1Gi'"'"', '"'"'512Mi'"'"') when set' || return 1
}

# CRD Agent CEL rule: spec.quota.maxJobStarts and spec.quota.windowSeconds must be set together
case_crds_045_agent_cel_spec_quota_maxjobstarts_and_sp() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule spec.quota.maxJobStarts and spec.quota.windowSeconds must be set together" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "quota": {"maxJobStarts": 5}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: spec.quota.maxJobStarts and spec.quota.windowSeconds must be set together" 'spec.quota.maxJobStarts and spec.quota.windowSeconds must be set together' || return 1
}

# CRD Agent CEL rule: spec.quota requires either the (maxJobStarts, windowSeconds) pair or a provider
case_crds_046_agent_cel_spec_quota_requires_either_the() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule spec.quota requires either the (maxJobStarts, windowSeconds) pair or a provider" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "quota": {}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: spec.quota requires either the (maxJobStarts, windowSeconds) pair or a provider" 'spec.quota requires either the (maxJobStarts, windowSeconds) pair or a provider' || return 1
}

# CRD Agent CEL rule: portEnd must be >= portStart
case_crds_047_agent_cel_portend_must_be_portstart_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule portEnd must be >= portStart" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "hosts": ["sessions"], "sessions": {"preview": {"portStart": 9000, "portEnd": 8000}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: portEnd must be >= portStart" 'portEnd must be >= portStart' || return 1
}

# CRD Agent CEL rule: at most 100 preview ports
case_crds_048_agent_cel_at_most_100_preview_ports_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule at most 100 preview ports" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "hosts": ["sessions"], "sessions": {"preview": {"portStart": 9000, "portEnd": 9200}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: at most 100 preview ports" 'at most 100 preview ports' || return 1
}

# CRD Agent CEL rule: exactly one of value or secretKeyRef must be specified
case_crds_049_agent_cel_exactly_one_of_value_or_secret() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule exactly one of value or secretKeyRef must be specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "worker": {"proxy": {"http": {"value": "http://gen-proxy:3128", "secretKeyRef": {"name": "gen-secret", "key": "gen-key"}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: exactly one of value or secretKeyRef must be specified" 'exactly one of value or secretKeyRef must be specified' || return 1
}

# CRD Agent CEL rule: exactly one of value or secretKeyRef must be specified
case_crds_050_agent_cel_exactly_one_of_value_or_secret_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule exactly one of value or secretKeyRef must be specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "worker": {"proxy": {"https": {"value": "http://gen-proxy:3128", "secretKeyRef": {"name": "gen-secret", "key": "gen-key"}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: exactly one of value or secretKeyRef must be specified" 'exactly one of value or secretKeyRef must be specified' || return 1
}

# CRD Agent CEL rule: exactly one of value or secretKeyRef must be specified
case_crds_051_agent_cel_exactly_one_of_value_or_secret_3() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule exactly one of value or secretKeyRef must be specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"projects": [{"name": "stress-agent-min"}], "teamRef": {"name": "stress-agents"}, "workspaceDir": "/workspace", "worker": {"proxy": {"noProxy": {"value": "http://gen-proxy:3128", "secretKeyRef": {"name": "gen-secret", "key": "gen-key"}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: exactly one of value or secretKeyRef must be specified" 'exactly one of value or secretKeyRef must be specified' || return 1
}

# CRD AgentSession enum field spec.access.roles[].kind: all values valid, bogus value rejected
case_crds_052_agentsession_enum_access_roles_kind() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "access": {"roles": [{"kind": "Role", "name": "stress-access-role", "namespace": "${STRESS_NS}"}]}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Role accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "access": {"roles": [{"kind": "ClusterRole", "name": "stress-access-role", "namespace": "${STRESS_NS}"}]}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value ClusterRole accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "access": {"roles": [{"kind": "NotAValue", "name": "stress-access-role", "namespace": "${STRESS_NS}"}]}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD AgentSession enum field spec.contexts[].git.sync.policy: all values valid, bogus value rejected
case_crds_053_agentsession_enum_contexts_git_sync_policy() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "contexts": [{"name": "gen-ctx", "type": "Git", "mountPath": "gen-ctx", "git": {"repository": "https://example.com/gen/repo.git", "sync": {"policy": "HotReload"}}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value HotReload accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "contexts": [{"name": "gen-ctx", "type": "Git", "mountPath": "gen-ctx", "git": {"repository": "https://example.com/gen/repo.git", "sync": {"policy": "Rollout"}}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Rollout accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "contexts": [{"name": "gen-ctx", "type": "Git", "mountPath": "gen-ctx", "git": {"repository": "https://example.com/gen/repo.git", "sync": {"policy": "NotAValue"}}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD AgentSession enum field spec.contexts[].type: all values valid, bogus value rejected
case_crds_054_agentsession_enum_contexts_type() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "contexts": [{"name": "gen-ctx", "type": "Text", "text": "gen text"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Text accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "contexts": [{"name": "gen-ctx", "type": "ConfigMap", "configMap": {"name": "gen-cm"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value ConfigMap accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "contexts": [{"name": "gen-ctx", "type": "Git", "mountPath": "gen-ctx", "git": {"repository": "https://example.com/gen/repo.git"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Git accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "contexts": [{"name": "gen-ctx", "type": "Runtime"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Runtime accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "contexts": [{"name": "gen-ctx", "type": "URL", "url": {"source": "https://example.com/gen/doc"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value URL accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "contexts": [{"name": "gen-ctx", "type": "Skill", "skill": {"repository": "https://example.com/gen/repo.git"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Skill accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "contexts": [{"name": "gen-ctx", "type": "NotAValue"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD AgentSession CEL rule: session names must not look like an ID (8 or 12 hexadecimal characters)
case_crds_055_agentsession_cel_session_names_must_not_look_li() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule session names must not look like an ID (8 or 12 hexadecimal characters)" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "12345678"}}'
  _gen_reject "CEL rule violated: session names must not look like an ID (8 or 12 hexadecimal characters)" 'session names must not look like an ID (8 or 12 hexadecimal characters)' || return 1
}

# CRD AgentSession CEL rule: grants require sandbox=true
case_crds_056_agentsession_cel_grants_require_sandbox_true() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule grants require sandbox=true" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "sandbox": false, "grants": {}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: grants require sandbox=true" 'grants require sandbox=true' || return 1
}

# CRD AgentSession immutable rule: agentRef is immutable
case_crds_057_agentsession_immut_agentref_is_immutable() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io stress-gen-imm-agentsession $STRESS_NS
  local out obj='{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "stress-gen-imm-agentsession"}}'
  obj="${obj//\$\{STRESS_NS\}/$STRESS_NS}"
  if ! out=$(kctl -n "$STRESS_NS" apply -f - --dry-run=server <<<"$obj" 2>&1); then
    fail_case "immutable rule base object accepted" "$out" "kubectl apply --dry-run=server"; return 1
  fi
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$obj" >/dev/null; then
    fail_case "immutable rule base object created" "create failed" "kubectl apply"; return 1
  fi
  poll_until 30 2 "stress-gen-imm-agentsession created" _gen_exists agentsessions.kubeadp.io stress-gen-imm-agentsession || { fail_case "stress-gen-imm-agentsession created" "not found after 30s" "kubectl get"; return 1; }
  if out=$(kctl -n "$STRESS_NS" patch agentsessions.kubeadp.io stress-gen-imm-agentsession --type merge -p '{"spec": {"agentRef": {"name": "stress-orch-2"}}}' 2>&1); then
    fail_case "immutable field patch rejected" "patch accepted: $out" "kubectl patch"; return 1
  fi
  if ! grep -qF -- 'agentRef is immutable' <<<"$out"; then
    fail_case "immutable patch rejected with expected error" "got: $out (wanted: agentRef is immutable)" "kubectl patch"; return 1
  fi
  assert_eq "ok" "ok" "immutable rule verified live: agentRef is immutable"
}

# CRD AgentSession CEL rule: text is required when type is Text
case_crds_058_agentsession_cel_text_is_required_when_type_is() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule text is required when type is Text" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "contexts": [{"name": "gen-ctx", "type": "Text"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: text is required when type is Text" 'text is required when type is Text' || return 1
}

# CRD AgentSession CEL rule: configMap is required when type is ConfigMap
case_crds_059_agentsession_cel_configmap_is_required_when_typ() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule configMap is required when type is ConfigMap" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "contexts": [{"name": "gen-ctx", "type": "ConfigMap"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: configMap is required when type is ConfigMap" 'configMap is required when type is ConfigMap' || return 1
}

# CRD AgentSession CEL rule: git is required when type is Git
case_crds_060_agentsession_cel_git_is_required_when_type_is_g() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule git is required when type is Git" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "contexts": [{"name": "gen-ctx", "type": "Git"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: git is required when type is Git" 'git is required when type is Git' || return 1
}

# CRD AgentSession CEL rule: url is required when type is URL
case_crds_061_agentsession_cel_url_is_required_when_type_is_u() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule url is required when type is URL" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "contexts": [{"name": "gen-ctx", "type": "URL"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: url is required when type is URL" 'url is required when type is URL' || return 1
}

# CRD AgentSession CEL rule: skill is required when type is Skill
case_crds_062_agentsession_cel_skill_is_required_when_type_is() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule skill is required when type is Skill" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "contexts": [{"name": "gen-ctx", "type": "Skill"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: skill is required when type is Skill" 'skill is required when type is Skill' || return 1
}

# CRD AgentSession CEL rule: mountPath is required for Git context type
case_crds_063_agentsession_cel_mountpath_is_required_for_git() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule mountPath is required for Git context type" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "contexts": [{"name": "gen-ctx", "type": "Git", "git": {"repository": "https://example.com/gen/repo.git"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: mountPath is required for Git context type" 'mountPath is required for Git context type' || return 1
}

# CRD AgentSession CEL rule: env can only be set when secretRef.key is specified
case_crds_064_agentsession_cel_env_can_only_be_set_when_secre() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule env can only be set when secretRef.key is specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "credentials": [{"name": "gen-cred", "secretRef": {"name": "gen-secret"}, "env": "GEN_VAR"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: env can only be set when secretRef.key is specified" 'env can only be set when secretRef.key is specified' || return 1
}

# CRD AgentSession CEL rule: paths must be absolute and must not be /, /proc, /dev or contain ..
case_crds_065_agentsession_cel_paths_must_be_absolute_and_mus() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule paths must be absolute and must not be /, /proc, /dev or contain .." || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "sandbox": true, "grants": {"roPaths": ["/gen-ok", "/proc"]}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: paths must be absolute and must not be /, /proc, /dev or contain .." 'paths must be absolute and must not be /, /proc, /dev or contain ..' || return 1
}

# CRD AgentSession CEL rule: paths must be absolute and must not be /, /proc, /dev or contain ..
case_crds_066_agentsession_cel_paths_must_be_absolute_and_mus_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule paths must be absolute and must not be /, /proc, /dev or contain .." || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "sandbox": true, "grants": {"rwPaths": ["/gen-ok", "/proc"]}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: paths must be absolute and must not be /, /proc, /dev or contain .." 'paths must be absolute and must not be /, /proc, /dev or contain ..' || return 1
}

# CRD AgentSession immutable rule: project is immutable
case_crds_067_agentsession_immut_project_is_immutable() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io stress-gen-imm-agentsession $STRESS_NS
  local out obj='{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "stress-gen-imm-agentsession"}}'
  obj="${obj//\$\{STRESS_NS\}/$STRESS_NS}"
  if ! out=$(kctl -n "$STRESS_NS" apply -f - --dry-run=server <<<"$obj" 2>&1); then
    fail_case "immutable rule base object accepted" "$out" "kubectl apply --dry-run=server"; return 1
  fi
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$obj" >/dev/null; then
    fail_case "immutable rule base object created" "create failed" "kubectl apply"; return 1
  fi
  poll_until 30 2 "stress-gen-imm-agentsession created" _gen_exists agentsessions.kubeadp.io stress-gen-imm-agentsession || { fail_case "stress-gen-imm-agentsession created" "not found after 30s" "kubectl get"; return 1; }
  if out=$(kctl -n "$STRESS_NS" patch agentsessions.kubeadp.io stress-gen-imm-agentsession --type merge -p '{"spec": {"project": "stress-orch-2"}}' 2>&1); then
    fail_case "immutable field patch rejected" "patch accepted: $out" "kubectl patch"; return 1
  fi
  if ! grep -qF -- 'project is immutable' <<<"$out"; then
    fail_case "immutable patch rejected with expected error" "got: $out (wanted: project is immutable)" "kubectl patch"; return 1
  fi
  assert_eq "ok" "ok" "immutable rule verified live: project is immutable"
}

# CRD AgentSession CEL rule: git source is required
case_crds_068_agentsession_cel_git_source_is_required() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule git source is required" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": true, "skills": [{"name": "gen-skill"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: git source is required" 'git source is required' || return 1
}

# CRD AgentTemplate enum field spec.engine: all values valid, bogus value rejected
case_crds_069_agenttemplate_enum_engine() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "engine": "opencode"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value opencode accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "engine": "antigravity"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value antigravity accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "engine": "claude-code"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value claude-code accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "engine": "NotAValue"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD AgentTemplate enum field spec.extraPorts[].protocol: all values valid, bogus value rejected
case_crds_070_agenttemplate_enum_extraports_protocol() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "extraPorts": [{"name": "gen-port", "port": 9100, "protocol": "TCP"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value TCP accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "extraPorts": [{"name": "gen-port", "port": 9100, "protocol": "UDP"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value UDP accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "extraPorts": [{"name": "gen-port", "port": 9100, "protocol": "NotAValue"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD AgentTemplate enum field spec.hosts[]: all values valid, bogus value rejected
case_crds_071_agenttemplate_enum_hosts() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "hosts": ["jobs"]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value jobs accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "hosts": ["sessions"]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value sessions accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "hosts": ["NotAValue"]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD AgentTemplate enum field spec.persistence.deletionPolicy: all values valid, bogus value rejected
case_crds_072_agenttemplate_enum_persistence_deletionpolicy() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "persistence": {"deletionPolicy": "Delete", "sessions": {"size": "1Gi"}, "workspace": {"size": "1Gi"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Delete accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "persistence": {"deletionPolicy": "Retain", "sessions": {"size": "1Gi"}, "workspace": {"size": "1Gi"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Retain accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "persistence": {"deletionPolicy": "NotAValue", "sessions": {"size": "1Gi"}, "workspace": {"size": "1Gi"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD AgentTemplate enum field spec.persistence.sessions.deletionPolicy: all values valid, bogus value rejected
case_crds_073_agenttemplate_enum_persistence_sessions_deletionp() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "persistence": {"sessions": {"size": "1Gi", "deletionPolicy": "Delete"}, "workspace": {"size": "1Gi"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Delete accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "persistence": {"sessions": {"size": "1Gi", "deletionPolicy": "Retain"}, "workspace": {"size": "1Gi"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Retain accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "persistence": {"sessions": {"size": "1Gi", "deletionPolicy": "NotAValue"}, "workspace": {"size": "1Gi"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD AgentTemplate enum field spec.persistence.workspace.deletionPolicy: all values valid, bogus value rejected
case_crds_074_agenttemplate_enum_persistence_workspace_deletion() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "persistence": {"sessions": {"size": "1Gi"}, "workspace": {"size": "1Gi", "deletionPolicy": "Delete"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Delete accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "persistence": {"sessions": {"size": "1Gi"}, "workspace": {"size": "1Gi", "deletionPolicy": "Retain"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Retain accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "persistence": {"sessions": {"size": "1Gi"}, "workspace": {"size": "1Gi", "deletionPolicy": "NotAValue"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD AgentTemplate enum field spec.plugins[].target: all values valid, bogus value rejected
case_crds_075_agenttemplate_enum_plugins_target() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "plugins": [{"name": "gen-plugin", "target": "server"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value server accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "plugins": [{"name": "gen-plugin", "target": "tui"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value tui accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "plugins": [{"name": "gen-plugin", "target": "NotAValue"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD AgentTemplate enum field spec.quota.provider.enforcement: all values valid, bogus value rejected
case_crds_076_agenttemplate_enum_quota_provider_enforcement() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "quota": {"provider": {"enforcement": "Off"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Off accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "quota": {"provider": {"enforcement": "Audit"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Audit accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "quota": {"provider": {"enforcement": "Warn"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Warn accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "quota": {"provider": {"enforcement": "Strict"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Strict accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "quota": {"provider": {"enforcement": "NotAValue"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD AgentTemplate duration field spec.podSpec.extraVolumes[].projected.sources[].serviceAccountToken.expirationSeconds valid/invalid
case_crds_077_agenttemplate_dur_podspec_extravolumes_projected() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "podSpec": {"extraVolumes": [{"name": "gen-vol", "projected": {"sources": [{"serviceAccountToken": {"path": "token", "expirationSeconds": 3600}}]}}]}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_ok "duration field spec.podSpec.extraVolumes[].projected.sources[].serviceAccountToken.expirationSeconds accepts valid value" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "podSpec": {"extraVolumes": [{"name": "gen-vol", "projected": {"sources": [{"serviceAccountToken": {"path": "token", "expirationSeconds": "forever"}}]}}]}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_reject "duration field spec.podSpec.extraVolumes[].projected.sources[].serviceAccountToken.expirationSeconds rejects invalid value" expirationSeconds || return 1
}

# CRD AgentTemplate duration field spec.podSpec.lifecycle.postStart.sleep valid/invalid
case_crds_078_agenttemplate_dur_podspec_lifecycle_poststart_sl() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "podSpec": {"lifecycle": {"postStart": {"sleep": {"seconds": 5}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_ok "duration field spec.podSpec.lifecycle.postStart.sleep accepts valid value" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "podSpec": {"lifecycle": {"postStart": {"sleep": {"seconds": "forever"}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_reject "duration field spec.podSpec.lifecycle.postStart.sleep rejects invalid value" sleep || return 1
}

# CRD AgentTemplate duration field spec.podSpec.lifecycle.preStop.sleep valid/invalid
case_crds_079_agenttemplate_dur_podspec_lifecycle_prestop_slee() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "podSpec": {"lifecycle": {"preStop": {"sleep": {"seconds": 5}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_ok "duration field spec.podSpec.lifecycle.preStop.sleep accepts valid value" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "podSpec": {"lifecycle": {"preStop": {"sleep": {"seconds": "forever"}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_reject "duration field spec.podSpec.lifecycle.preStop.sleep rejects invalid value" sleep || return 1
}

# CRD AgentTemplate duration field spec.quota.windowSeconds valid/invalid
case_crds_080_agenttemplate_dur_quota_windowseconds() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "quota": {"maxJobStarts": 5, "windowSeconds": 300}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_ok "duration field spec.quota.windowSeconds accepts valid value" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "quota": {"maxJobStarts": 5, "windowSeconds": "forever"}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_reject "duration field spec.quota.windowSeconds rejects invalid value" windowSeconds || return 1
}

# CRD AgentTemplate duration field spec.worker.a2a.inboxTtlSecs valid/invalid
case_crds_081_agenttemplate_dur_worker_a2a_inboxttlsecs() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "worker": {"a2a": {"inboxTtlSecs": 600}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_ok "duration field spec.worker.a2a.inboxTtlSecs accepts valid value" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "worker": {"a2a": {"inboxTtlSecs": "forever"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_reject "duration field spec.worker.a2a.inboxTtlSecs rejects invalid value" inboxTtlSecs || return 1
}

# CRD AgentTemplate duration field spec.worker.maxRuntime valid/invalid
case_crds_082_agenttemplate_dur_worker_maxruntime() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "worker": {"maxRuntime": "30m"}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_ok "duration field spec.worker.maxRuntime accepts valid value" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "worker": {"maxRuntime": 42}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_reject "duration field spec.worker.maxRuntime rejects invalid value" maxRuntime || return 1
}

# CRD AgentTemplate CEL rule: spec.sessions and deprecated spec.orchestrator cannot both be set
case_crds_083_agenttemplate_cel_spec_sessions_and_deprecated_s() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule spec.sessions and deprecated spec.orchestrator cannot both be set" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "sessions": {}, "orchestrator": {}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: spec.sessions and deprecated spec.orchestrator cannot both be set" 'spec.sessions and deprecated spec.orchestrator cannot both be set' || return 1
}

# CRD AgentTemplate CEL rule: spec.sessions requires sessions in spec.hosts
case_crds_084_agenttemplate_cel_spec_sessions_requires_session() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule spec.sessions requires sessions in spec.hosts" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "hosts": ["jobs"], "sessions": {}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: spec.sessions requires sessions in spec.hosts" 'spec.sessions requires sessions in spec.hosts' || return 1
}

# CRD AgentTemplate CEL rule: spec.config and spec.configRef are mutually exclusive
case_crds_085_agenttemplate_cel_spec_config_and_spec_configref() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule spec.config and spec.configRef are mutually exclusive" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "config": {"opencode": {}}, "configRef": {"configMapRef": {"name": "gen-cm"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: spec.config and spec.configRef are mutually exclusive" 'spec.config and spec.configRef are mutually exclusive' || return 1
}

# CRD AgentTemplate CEL rule: a template belongs to a team or to a project, not to both
case_crds_086_agenttemplate_cel_a_template_belongs_to_a_team_o() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule a template belongs to a team or to a project, not to both" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "teamRef": {"name": "default"}, "projectRef": {"name": "gen-project"}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: a template belongs to a team or to a project, not to both" 'a template belongs to a team or to a project, not to both' || return 1
}

# CRD AgentTemplate CEL rule: either configMapRef or secretRef must be specified
case_crds_087_agenttemplate_cel_either_configmapref_or_secretr() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule either configMapRef or secretRef must be specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "caBundle": {}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: either configMapRef or secretRef must be specified" 'either configMapRef or secretRef must be specified' || return 1
}

# CRD AgentTemplate CEL rule: only one of configMapRef or secretRef can be specified
case_crds_088_agenttemplate_cel_only_one_of_configmapref_or_se() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule only one of configMapRef or secretRef can be specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "caBundle": {"configMapRef": {"name": "gen-a"}, "secretRef": {"name": "gen-b"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: only one of configMapRef or secretRef can be specified" 'only one of configMapRef or secretRef can be specified' || return 1
}

# CRD AgentTemplate CEL rule: keepTokens must be smaller than thresholdTokens
case_crds_089_agenttemplate_cel_keeptokens_must_be_smaller_tha() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule keepTokens must be smaller than thresholdTokens" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "compaction": {"keepTokens": 2000, "thresholdTokens": 1000}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: keepTokens must be smaller than thresholdTokens" 'keepTokens must be smaller than thresholdTokens' || return 1
}

# CRD AgentTemplate CEL rule: either configMapRef or secretRef must be specified
case_crds_090_agenttemplate_cel_either_configmapref_or_secretr_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule either configMapRef or secretRef must be specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "configRef": {}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: either configMapRef or secretRef must be specified" 'either configMapRef or secretRef must be specified' || return 1
}

# CRD AgentTemplate CEL rule: only one of configMapRef or secretRef can be specified
case_crds_091_agenttemplate_cel_only_one_of_configmapref_or_se_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule only one of configMapRef or secretRef can be specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "configRef": {"configMapRef": {"name": "gen-a"}, "secretRef": {"name": "gen-b"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: only one of configMapRef or secretRef can be specified" 'only one of configMapRef or secretRef can be specified' || return 1
}

# CRD AgentTemplate CEL rule: env can only be set when secretRef.key is specified
case_crds_092_agenttemplate_cel_env_can_only_be_set_when_secre() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule env can only be set when secretRef.key is specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "credentials": [{"name": "gen-cred", "secretRef": {"name": "gen-secret"}, "env": "GEN_VAR"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: env can only be set when secretRef.key is specified" 'env can only be set when secretRef.key is specified' || return 1
}

# CRD AgentTemplate CEL rule: portEnd must be >= portStart
case_crds_093_agenttemplate_cel_portend_must_be_portstart() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule portEnd must be >= portStart" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "hosts": ["sessions"], "sessions": {"preview": {"portStart": 9000, "portEnd": 8000}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: portEnd must be >= portStart" 'portEnd must be >= portStart' || return 1
}

# CRD AgentTemplate CEL rule: at most 100 preview ports
case_crds_094_agenttemplate_cel_at_most_100_preview_ports() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule at most 100 preview ports" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "hosts": ["sessions"], "sessions": {"preview": {"portStart": 9000, "portEnd": 9200}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: at most 100 preview ports" 'at most 100 preview ports' || return 1
}

# CRD AgentTemplate CEL rule: size must be a valid resource quantity (e.g. '1Gi', '512Mi') when set
case_crds_095_agenttemplate_cel_size_must_be_a_valid_resource() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule size must be a valid resource quantity (e.g. '1Gi', '512Mi') when set" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "persistence": {"sessions": {"size": "1gib"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: size must be a valid resource quantity (e.g. '1Gi', '512Mi') when set" 'size must be a valid resource quantity (e.g. '"'"'1Gi'"'"', '"'"'512Mi'"'"') when set' || return 1
}

# CRD AgentTemplate CEL rule: size must be a valid resource quantity (e.g. '1Gi', '512Mi') when set
case_crds_096_agenttemplate_cel_size_must_be_a_valid_resource_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule size must be a valid resource quantity (e.g. '1Gi', '512Mi') when set" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "persistence": {"workspace": {"size": "1gib"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: size must be a valid resource quantity (e.g. '1Gi', '512Mi') when set" 'size must be a valid resource quantity (e.g. '"'"'1Gi'"'"', '"'"'512Mi'"'"') when set' || return 1
}

# CRD AgentTemplate CEL rule: spec.quota.maxJobStarts and spec.quota.windowSeconds must be set together
case_crds_097_agenttemplate_cel_spec_quota_maxjobstarts_and_sp() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule spec.quota.maxJobStarts and spec.quota.windowSeconds must be set together" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "quota": {"maxJobStarts": 5}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: spec.quota.maxJobStarts and spec.quota.windowSeconds must be set together" 'spec.quota.maxJobStarts and spec.quota.windowSeconds must be set together' || return 1
}

# CRD AgentTemplate CEL rule: spec.quota requires either the (maxJobStarts, windowSeconds) pair or a provider
case_crds_098_agenttemplate_cel_spec_quota_requires_either_the() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule spec.quota requires either the (maxJobStarts, windowSeconds) pair or a provider" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "quota": {}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: spec.quota requires either the (maxJobStarts, windowSeconds) pair or a provider" 'spec.quota requires either the (maxJobStarts, windowSeconds) pair or a provider' || return 1
}

# CRD AgentTemplate CEL rule: portEnd must be >= portStart
case_crds_099_agenttemplate_cel_portend_must_be_portstart_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule portEnd must be >= portStart" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "hosts": ["sessions"], "sessions": {"preview": {"portStart": 9000, "portEnd": 8000}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: portEnd must be >= portStart" 'portEnd must be >= portStart' || return 1
}

# CRD AgentTemplate CEL rule: at most 100 preview ports
case_crds_100_agenttemplate_cel_at_most_100_preview_ports_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule at most 100 preview ports" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "hosts": ["sessions"], "sessions": {"preview": {"portStart": 9000, "portEnd": 9200}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: at most 100 preview ports" 'at most 100 preview ports' || return 1
}

# CRD AgentTemplate CEL rule: exactly one of value or secretKeyRef must be specified
case_crds_101_agenttemplate_cel_exactly_one_of_value_or_secret() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule exactly one of value or secretKeyRef must be specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "worker": {"proxy": {"http": {"value": "http://gen-proxy:3128", "secretKeyRef": {"name": "gen-secret", "key": "gen-key"}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: exactly one of value or secretKeyRef must be specified" 'exactly one of value or secretKeyRef must be specified' || return 1
}

# CRD AgentTemplate CEL rule: exactly one of value or secretKeyRef must be specified
case_crds_102_agenttemplate_cel_exactly_one_of_value_or_secret_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule exactly one of value or secretKeyRef must be specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "worker": {"proxy": {"https": {"value": "http://gen-proxy:3128", "secretKeyRef": {"name": "gen-secret", "key": "gen-key"}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: exactly one of value or secretKeyRef must be specified" 'exactly one of value or secretKeyRef must be specified' || return 1
}

# CRD AgentTemplate CEL rule: exactly one of value or secretKeyRef must be specified
case_crds_103_agenttemplate_cel_exactly_one_of_value_or_secret_3() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule exactly one of value or secretKeyRef must be specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"workspaceDir": "/workspace", "worker": {"proxy": {"noProxy": {"value": "http://gen-proxy:3128", "secretKeyRef": {"name": "gen-secret", "key": "gen-key"}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: exactly one of value or secretKeyRef must be specified" 'exactly one of value or secretKeyRef must be specified' || return 1
}

# CRD CronJob enum field spec.concurrencyPolicy: all values valid, bogus value rejected
case_crds_104_cronjob_enum_concurrencypolicy() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}}, "concurrencyPolicy": "Allow"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Allow accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}}, "concurrencyPolicy": "Forbid"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Forbid accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}}, "concurrencyPolicy": "Replace"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Replace accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}}, "concurrencyPolicy": "NotAValue"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD CronJob enum field spec.jobTemplate.spec.access.roles[].kind: all values valid, bogus value rejected
case_crds_105_cronjob_enum_jobtemplate_access_roles_kind() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "access": {"roles": [{"kind": "Role", "name": "stress-access-role", "namespace": "${STRESS_NS}"}]}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Role accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "access": {"roles": [{"kind": "ClusterRole", "name": "stress-access-role", "namespace": "${STRESS_NS}"}]}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value ClusterRole accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "access": {"roles": [{"kind": "NotAValue", "name": "stress-access-role", "namespace": "${STRESS_NS}"}]}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD CronJob enum field spec.jobTemplate.spec.actionRequests[].hindsight: all values valid, bogus value rejected
case_crds_106_cronjob_enum_jobtemplate_actionrequests_hin() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "retry", "hindsight": "on"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value on accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "retry", "hindsight": "off"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value off accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "retry", "hindsight": "NotAValue"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD CronJob enum field spec.jobTemplate.spec.actionRequests[].type: all values valid, bogus value rejected
case_crds_107_cronjob_enum_jobtemplate_actionrequests_typ() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "retry"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value retry accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "kill"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value kill accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "interrupt"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value interrupt accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "pause"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value pause accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "resume"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value resume accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "message"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value message accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "compact"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value compact accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "fork"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value fork accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "revert"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value revert accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "unrevert"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value unrevert accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "commit"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value commit accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "discard"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value discard accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "review"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value review accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "clean"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value clean accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "NotAValue"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD CronJob enum field spec.jobTemplate.spec.contexts[].git.sync.policy: all values valid, bogus value rejected
case_crds_108_cronjob_enum_jobtemplate_contexts_git_sync() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Git", "mountPath": "gen-ctx", "git": {"repository": "https://example.com/gen/repo.git", "sync": {"policy": "HotReload"}}}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value HotReload accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Git", "mountPath": "gen-ctx", "git": {"repository": "https://example.com/gen/repo.git", "sync": {"policy": "Rollout"}}}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Rollout accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Git", "mountPath": "gen-ctx", "git": {"repository": "https://example.com/gen/repo.git", "sync": {"policy": "NotAValue"}}}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD CronJob enum field spec.jobTemplate.spec.contexts[].type: all values valid, bogus value rejected
case_crds_109_cronjob_enum_jobtemplate_contexts_type() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Text", "text": "gen text"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Text accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "ConfigMap", "configMap": {"name": "gen-cm"}}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value ConfigMap accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Git", "mountPath": "gen-ctx", "git": {"repository": "https://example.com/gen/repo.git"}}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Git accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Runtime"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Runtime accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "URL", "url": {"source": "https://example.com/gen/doc"}}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value URL accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Skill", "skill": {"repository": "https://example.com/gen/repo.git"}}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Skill accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "NotAValue"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD CronJob enum field spec.jobTemplate.spec.effort: all values valid, bogus value rejected
case_crds_110_cronjob_enum_jobtemplate_effort() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "effort": "low"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value low accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "effort": "medium"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value medium accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "effort": "high"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value high accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "effort": "max"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value max accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "effort": "NotAValue"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD CronJob duration field spec.jobTemplate.spec.timeout valid/invalid
case_crds_111_cronjob_dur_jobtemplate_timeout() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "timeout": "20s"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_ok "duration field spec.jobTemplate.spec.timeout accepts valid value" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "timeout": "forever"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_reject "duration field spec.jobTemplate.spec.timeout rejects invalid value" timeout || return 1
}

# CRD CronJob CEL rule: agentRef is required: a job runs on an Agent
case_crds_112_cronjob_cel_agentref_is_required_a_job_run() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule agentRef is required: a job runs on an Agent" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"project": "stress-agent-min", "model": "mock/mock-model"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: agentRef is required: a job runs on an Agent" 'agentRef is required: a job runs on an Agent' || return 1
}

# CRD CronJob CEL rule: project is required: a job runs in a Project
case_crds_113_cronjob_cel_project_is_required_a_job_runs() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule project is required: a job runs in a Project" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "model": "mock/mock-model"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: project is required: a job runs in a Project" 'project is required: a job runs in a Project' || return 1
}

# CRD CronJob CEL rule: model is required: a job names its model
case_crds_114_cronjob_cel_model_is_required_a_job_names() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule model is required: a job names its model" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: model is required: a job names its model" 'model is required: a job names its model' || return 1
}

# CRD CronJob CEL rule: text is required when type is Text
case_crds_115_cronjob_cel_text_is_required_when_type_is() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule text is required when type is Text" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Text"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: text is required when type is Text" 'text is required when type is Text' || return 1
}

# CRD CronJob CEL rule: configMap is required when type is ConfigMap
case_crds_116_cronjob_cel_configmap_is_required_when_typ() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule configMap is required when type is ConfigMap" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "ConfigMap"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: configMap is required when type is ConfigMap" 'configMap is required when type is ConfigMap' || return 1
}

# CRD CronJob CEL rule: git is required when type is Git
case_crds_117_cronjob_cel_git_is_required_when_type_is_g() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule git is required when type is Git" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Git"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: git is required when type is Git" 'git is required when type is Git' || return 1
}

# CRD CronJob CEL rule: url is required when type is URL
case_crds_118_cronjob_cel_url_is_required_when_type_is_u() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule url is required when type is URL" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "URL"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: url is required when type is URL" 'url is required when type is URL' || return 1
}

# CRD CronJob CEL rule: skill is required when type is Skill
case_crds_119_cronjob_cel_skill_is_required_when_type_is() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule skill is required when type is Skill" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Skill"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: skill is required when type is Skill" 'skill is required when type is Skill' || return 1
}

# CRD CronJob CEL rule: mountPath is required for Git context type
case_crds_120_cronjob_cel_mountpath_is_required_for_git() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule mountPath is required for Git context type" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Git", "git": {"repository": "https://example.com/gen/repo.git"}}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: mountPath is required for Git context type" 'mountPath is required for Git context type' || return 1
}

# CRD CronJob CEL rule: env can only be set when secretRef.key is specified
case_crds_121_cronjob_cel_env_can_only_be_set_when_secre() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule env can only be set when secretRef.key is specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "credentials": [{"name": "gen-cred", "secretRef": {"name": "gen-secret"}, "env": "GEN_VAR"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: env can only be set when secretRef.key is specified" 'env can only be set when secretRef.key is specified' || return 1
}

# CRD CronJob CEL rule: exactly one of configMapKeyRef or non-empty text must be specified
case_crds_122_cronjob_cel_exactly_one_of_configmapkeyref() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule exactly one of configMapKeyRef or non-empty text must be specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "fromPatch": {"text": "gen text", "configMapKeyRef": {"name": "gen-cm", "key": "gen-key"}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: exactly one of configMapKeyRef or non-empty text must be specified" 'exactly one of configMapKeyRef or non-empty text must be specified' || return 1
}

# CRD CronJob CEL rule: paths must be absolute and must not be /, /proc, /dev or contain ..
case_crds_123_cronjob_cel_paths_must_be_absolute_and_mus() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule paths must be absolute and must not be /, /proc, /dev or contain .." || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "sandbox": true, "grants": {"roPaths": ["/gen-ok", "/proc"]}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: paths must be absolute and must not be /, /proc, /dev or contain .." 'paths must be absolute and must not be /, /proc, /dev or contain ..' || return 1
}

# CRD CronJob CEL rule: paths must be absolute and must not be /, /proc, /dev or contain ..
case_crds_124_cronjob_cel_paths_must_be_absolute_and_mus_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule paths must be absolute and must not be /, /proc, /dev or contain .." || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "sandbox": true, "grants": {"rwPaths": ["/gen-ok", "/proc"]}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: paths must be absolute and must not be /, /proc, /dev or contain .." 'paths must be absolute and must not be /, /proc, /dev or contain ..' || return 1
}

# CRD CronJob CEL rule: git source is required
case_crds_125_cronjob_cel_git_source_is_required() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule git source is required" || return 1
  _gen_apply $STRESS_NS '{"spec": {"schedule": "0 0 1 1 *", "jobTemplate": {"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "skills": [{"name": "gen-skill"}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: git source is required" 'git source is required' || return 1
}

# CRD Job enum field spec.access.roles[].kind: all values valid, bogus value rejected
case_crds_126_job_enum_access_roles_kind() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "access": {"roles": [{"kind": "Role", "name": "stress-access-role", "namespace": "${STRESS_NS}"}]}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Role accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "access": {"roles": [{"kind": "ClusterRole", "name": "stress-access-role", "namespace": "${STRESS_NS}"}]}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value ClusterRole accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "access": {"roles": [{"kind": "NotAValue", "name": "stress-access-role", "namespace": "${STRESS_NS}"}]}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD Job enum field spec.actionRequests[].hindsight: all values valid, bogus value rejected
case_crds_127_job_enum_actionrequests_hindsight() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "retry", "hindsight": "on"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value on accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "retry", "hindsight": "off"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value off accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "retry", "hindsight": "NotAValue"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD Job enum field spec.actionRequests[].type: all values valid, bogus value rejected
case_crds_128_job_enum_actionrequests_type() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "retry"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value retry accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "kill"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value kill accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "interrupt"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value interrupt accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "pause"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value pause accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "resume"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value resume accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "message"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value message accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "compact"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value compact accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "fork"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value fork accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "revert"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value revert accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "unrevert"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value unrevert accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "commit"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value commit accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "discard"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value discard accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "review"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value review accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "clean"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value clean accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "actionRequests": [{"id": "gen-act", "type": "NotAValue"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD Job enum field spec.contexts[].git.sync.policy: all values valid, bogus value rejected
case_crds_129_job_enum_contexts_git_sync_policy() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Git", "mountPath": "gen-ctx", "git": {"repository": "https://example.com/gen/repo.git", "sync": {"policy": "HotReload"}}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value HotReload accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Git", "mountPath": "gen-ctx", "git": {"repository": "https://example.com/gen/repo.git", "sync": {"policy": "Rollout"}}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Rollout accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Git", "mountPath": "gen-ctx", "git": {"repository": "https://example.com/gen/repo.git", "sync": {"policy": "NotAValue"}}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD Job enum field spec.contexts[].type: all values valid, bogus value rejected
case_crds_130_job_enum_contexts_type() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Text", "text": "gen text"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Text accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "ConfigMap", "configMap": {"name": "gen-cm"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value ConfigMap accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Git", "mountPath": "gen-ctx", "git": {"repository": "https://example.com/gen/repo.git"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Git accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Runtime"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Runtime accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "URL", "url": {"source": "https://example.com/gen/doc"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value URL accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Skill", "skill": {"repository": "https://example.com/gen/repo.git"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Skill accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "NotAValue"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD Job enum field spec.effort: all values valid, bogus value rejected
case_crds_131_job_enum_effort() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "effort": "low"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value low accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "effort": "medium"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value medium accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "effort": "high"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value high accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "effort": "max"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value max accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "effort": "NotAValue"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD Job duration field spec.timeout valid/invalid
case_crds_132_job_dur_timeout() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "timeout": "20s"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_ok "duration field spec.timeout accepts valid value" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "timeout": "forever"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-dur"}}'
  _gen_reject "duration field spec.timeout rejects invalid value" timeout || return 1
}

# CRD Job CEL rule: agentRef is required: a job runs on an Agent
case_crds_133_job_cel_agentref_is_required_a_job_run() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule agentRef is required: a job runs on an Agent" || return 1
  _gen_apply $STRESS_NS '{"spec": {"project": "stress-agent-min", "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: agentRef is required: a job runs on an Agent" 'agentRef is required: a job runs on an Agent' || return 1
}

# CRD Job immutable rule: agentRef cannot be added or removed on an existing job
case_crds_134_job_immut_agentref_cannot_be_added_or_re() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-gen-imm-job $STRESS_NS
  local out obj='{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "stress-gen-imm-job"}}'
  obj="${obj//\$\{STRESS_NS\}/$STRESS_NS}"
  if ! out=$(kctl -n "$STRESS_NS" apply -f - --dry-run=server <<<"$obj" 2>&1); then
    fail_case "immutable rule base object accepted" "$out" "kubectl apply --dry-run=server"; return 1
  fi
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$obj" >/dev/null; then
    fail_case "immutable rule base object created" "create failed" "kubectl apply"; return 1
  fi
  poll_until 30 2 "stress-gen-imm-job created" _gen_exists jobs.kubeadp.io stress-gen-imm-job || { fail_case "stress-gen-imm-job created" "not found after 30s" "kubectl get"; return 1; }
  if out=$(kctl -n "$STRESS_NS" patch jobs.kubeadp.io stress-gen-imm-job --type merge -p '{"spec": {"agentRef": null}}' 2>&1); then
    fail_case "immutable field patch rejected" "patch accepted: $out" "kubectl patch"; return 1
  fi
  if ! grep -qF -- 'agentRef cannot be added or removed' <<<"$out"; then
    fail_case "immutable patch rejected with expected error" "got: $out (wanted: agentRef cannot be added or removed)" "kubectl patch"; return 1
  fi
  assert_eq "ok" "ok" "immutable rule verified live: agentRef cannot be added or removed on an existing job"
}

# CRD Job immutable rule: agentRef is immutable
case_crds_135_job_immut_agentref_is_immutable() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-gen-imm-job $STRESS_NS
  local out obj='{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "stress-gen-imm-job"}}'
  obj="${obj//\$\{STRESS_NS\}/$STRESS_NS}"
  if ! out=$(kctl -n "$STRESS_NS" apply -f - --dry-run=server <<<"$obj" 2>&1); then
    fail_case "immutable rule base object accepted" "$out" "kubectl apply --dry-run=server"; return 1
  fi
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$obj" >/dev/null; then
    fail_case "immutable rule base object created" "create failed" "kubectl apply"; return 1
  fi
  poll_until 30 2 "stress-gen-imm-job created" _gen_exists jobs.kubeadp.io stress-gen-imm-job || { fail_case "stress-gen-imm-job created" "not found after 30s" "kubectl get"; return 1; }
  if out=$(kctl -n "$STRESS_NS" patch jobs.kubeadp.io stress-gen-imm-job --type merge -p '{"spec": {"agentRef": {"name": "stress-agent-min-2"}}}' 2>&1); then
    fail_case "immutable field patch rejected" "patch accepted: $out" "kubectl patch"; return 1
  fi
  if ! grep -qF -- 'agentRef is immutable' <<<"$out"; then
    fail_case "immutable patch rejected with expected error" "got: $out (wanted: agentRef is immutable)" "kubectl patch"; return 1
  fi
  assert_eq "ok" "ok" "immutable rule verified live: agentRef is immutable"
}

# CRD Job CEL rule: project is required: a job runs in a Project
case_crds_136_job_cel_project_is_required_a_job_runs() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule project is required: a job runs in a Project" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: project is required: a job runs in a Project" 'project is required: a job runs in a Project' || return 1
}

# CRD Job immutable rule: project cannot be added or removed on an existing job
case_crds_137_job_immut_project_cannot_be_added_or_rem() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-gen-imm-job $STRESS_NS
  local out obj='{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "stress-gen-imm-job"}}'
  obj="${obj//\$\{STRESS_NS\}/$STRESS_NS}"
  if ! out=$(kctl -n "$STRESS_NS" apply -f - --dry-run=server <<<"$obj" 2>&1); then
    fail_case "immutable rule base object accepted" "$out" "kubectl apply --dry-run=server"; return 1
  fi
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$obj" >/dev/null; then
    fail_case "immutable rule base object created" "create failed" "kubectl apply"; return 1
  fi
  poll_until 30 2 "stress-gen-imm-job created" _gen_exists jobs.kubeadp.io stress-gen-imm-job || { fail_case "stress-gen-imm-job created" "not found after 30s" "kubectl get"; return 1; }
  if out=$(kctl -n "$STRESS_NS" patch jobs.kubeadp.io stress-gen-imm-job --type merge -p '{"spec": {"project": null}}' 2>&1); then
    fail_case "immutable field patch rejected" "patch accepted: $out" "kubectl patch"; return 1
  fi
  if ! grep -qF -- 'project cannot be added or removed' <<<"$out"; then
    fail_case "immutable patch rejected with expected error" "got: $out (wanted: project cannot be added or removed)" "kubectl patch"; return 1
  fi
  assert_eq "ok" "ok" "immutable rule verified live: project cannot be added or removed on an existing job"
}

# CRD Job immutable rule: project is immutable
case_crds_138_job_immut_project_is_immutable() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-gen-imm-job $STRESS_NS
  local out obj='{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "stress-gen-imm-job"}}'
  obj="${obj//\$\{STRESS_NS\}/$STRESS_NS}"
  if ! out=$(kctl -n "$STRESS_NS" apply -f - --dry-run=server <<<"$obj" 2>&1); then
    fail_case "immutable rule base object accepted" "$out" "kubectl apply --dry-run=server"; return 1
  fi
  if ! kctl -n "$STRESS_NS" apply -f - <<<"$obj" >/dev/null; then
    fail_case "immutable rule base object created" "create failed" "kubectl apply"; return 1
  fi
  poll_until 30 2 "stress-gen-imm-job created" _gen_exists jobs.kubeadp.io stress-gen-imm-job || { fail_case "stress-gen-imm-job created" "not found after 30s" "kubectl get"; return 1; }
  if out=$(kctl -n "$STRESS_NS" patch jobs.kubeadp.io stress-gen-imm-job --type merge -p '{"spec": {"project": "stress-agent-min-2"}}' 2>&1); then
    fail_case "immutable field patch rejected" "patch accepted: $out" "kubectl patch"; return 1
  fi
  if ! grep -qF -- 'project is immutable' <<<"$out"; then
    fail_case "immutable patch rejected with expected error" "got: $out (wanted: project is immutable)" "kubectl patch"; return 1
  fi
  assert_eq "ok" "ok" "immutable rule verified live: project is immutable"
}

# CRD Job CEL rule: model is required: a job names its model
case_crds_139_job_cel_model_is_required_a_job_names() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule model is required: a job names its model" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: model is required: a job names its model" 'model is required: a job names its model' || return 1
}

# CRD Job CEL rule: text is required when type is Text
case_crds_140_job_cel_text_is_required_when_type_is() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule text is required when type is Text" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Text"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: text is required when type is Text" 'text is required when type is Text' || return 1
}

# CRD Job CEL rule: configMap is required when type is ConfigMap
case_crds_141_job_cel_configmap_is_required_when_typ() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule configMap is required when type is ConfigMap" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "ConfigMap"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: configMap is required when type is ConfigMap" 'configMap is required when type is ConfigMap' || return 1
}

# CRD Job CEL rule: git is required when type is Git
case_crds_142_job_cel_git_is_required_when_type_is_g() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule git is required when type is Git" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Git"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: git is required when type is Git" 'git is required when type is Git' || return 1
}

# CRD Job CEL rule: url is required when type is URL
case_crds_143_job_cel_url_is_required_when_type_is_u() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule url is required when type is URL" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "URL"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: url is required when type is URL" 'url is required when type is URL' || return 1
}

# CRD Job CEL rule: skill is required when type is Skill
case_crds_144_job_cel_skill_is_required_when_type_is() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule skill is required when type is Skill" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Skill"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: skill is required when type is Skill" 'skill is required when type is Skill' || return 1
}

# CRD Job CEL rule: mountPath is required for Git context type
case_crds_145_job_cel_mountpath_is_required_for_git() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule mountPath is required for Git context type" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "contexts": [{"name": "gen-ctx", "type": "Git", "git": {"repository": "https://example.com/gen/repo.git"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: mountPath is required for Git context type" 'mountPath is required for Git context type' || return 1
}

# CRD Job CEL rule: env can only be set when secretRef.key is specified
case_crds_146_job_cel_env_can_only_be_set_when_secre() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule env can only be set when secretRef.key is specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "credentials": [{"name": "gen-cred", "secretRef": {"name": "gen-secret"}, "env": "GEN_VAR"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: env can only be set when secretRef.key is specified" 'env can only be set when secretRef.key is specified' || return 1
}

# CRD Job CEL rule: exactly one of configMapKeyRef or non-empty text must be specified
case_crds_147_job_cel_exactly_one_of_configmapkeyref() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule exactly one of configMapKeyRef or non-empty text must be specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "fromPatch": {"text": "gen text", "configMapKeyRef": {"name": "gen-cm", "key": "gen-key"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: exactly one of configMapKeyRef or non-empty text must be specified" 'exactly one of configMapKeyRef or non-empty text must be specified' || return 1
}

# CRD Job CEL rule: paths must be absolute and must not be /, /proc, /dev or contain ..
case_crds_148_job_cel_paths_must_be_absolute_and_mus() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule paths must be absolute and must not be /, /proc, /dev or contain .." || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "sandbox": true, "grants": {"roPaths": ["/gen-ok", "/proc"]}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: paths must be absolute and must not be /, /proc, /dev or contain .." 'paths must be absolute and must not be /, /proc, /dev or contain ..' || return 1
}

# CRD Job CEL rule: paths must be absolute and must not be /, /proc, /dev or contain ..
case_crds_149_job_cel_paths_must_be_absolute_and_mus_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule paths must be absolute and must not be /, /proc, /dev or contain .." || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "sandbox": true, "grants": {"rwPaths": ["/gen-ok", "/proc"]}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: paths must be absolute and must not be /, /proc, /dev or contain .." 'paths must be absolute and must not be /, /proc, /dev or contain ..' || return 1
}

# CRD Job CEL rule: git source is required
case_crds_150_job_cel_git_source_is_required() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule git source is required" || return 1
  _gen_apply $STRESS_NS '{"spec": {"agentRef": {"name": "stress-agent-min"}, "project": "stress-agent-min", "model": "mock/mock-model", "skills": [{"name": "gen-skill"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: git source is required" 'git source is required' || return 1
}

# CRD KubeadpConfig enum field spec.agentDefaults.engine: all values valid, bogus value rejected
case_crds_151_kubeadpconfig_enum_agentdefaults_engine() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply - '{"spec": {"agentDefaults": {"engine": "opencode"}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "enum value opencode accepted" || return 1
  _gen_apply - '{"spec": {"agentDefaults": {"engine": "antigravity"}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "enum value antigravity accepted" || return 1
  _gen_apply - '{"spec": {"agentDefaults": {"engine": "claude-code"}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "enum value claude-code accepted" || return 1
  _gen_apply - '{"spec": {"agentDefaults": {"engine": "NotAValue"}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD KubeadpConfig enum field spec.systemImage.imagePullPolicy: all values valid, bogus value rejected
case_crds_152_kubeadpconfig_enum_systemimage_imagepullpolicy() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply - '{"spec": {"systemImage": {"image": "registry.example.com/gen/sys:1", "imagePullPolicy": "Always"}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "enum value Always accepted" || return 1
  _gen_apply - '{"spec": {"systemImage": {"image": "registry.example.com/gen/sys:1", "imagePullPolicy": "Never"}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "enum value Never accepted" || return 1
  _gen_apply - '{"spec": {"systemImage": {"image": "registry.example.com/gen/sys:1", "imagePullPolicy": "IfNotPresent"}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "enum value IfNotPresent accepted" || return 1
  _gen_apply - '{"spec": {"systemImage": {"image": "registry.example.com/gen/sys:1", "imagePullPolicy": "NotAValue"}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD KubeadpConfig duration field spec.agentDefaults.podSpec.extraVolumes[].projected.sources[].serviceAccountToken.expirationSeconds valid/invalid
case_crds_153_kubeadpconfig_dur_agentdefaults_podspec_extravol() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply - '{"spec": {"agentDefaults": {"podSpec": {"extraVolumes": [{"name": "gen-vol", "projected": {"sources": [{"serviceAccountToken": {"path": "token", "expirationSeconds": 3600}}]}}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "duration field spec.agentDefaults.podSpec.extraVolumes[].projected.sources[].serviceAccountToken.expirationSeconds accepts valid value" || return 1
  _gen_apply - '{"spec": {"agentDefaults": {"podSpec": {"extraVolumes": [{"name": "gen-vol", "projected": {"sources": [{"serviceAccountToken": {"path": "token", "expirationSeconds": "forever"}}]}}]}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_reject "duration field spec.agentDefaults.podSpec.extraVolumes[].projected.sources[].serviceAccountToken.expirationSeconds rejects invalid value" expirationSeconds || return 1
}

# CRD KubeadpConfig duration field spec.agentDefaults.podSpec.lifecycle.postStart.sleep valid/invalid
case_crds_154_kubeadpconfig_dur_agentdefaults_podspec_lifecycl() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply - '{"spec": {"agentDefaults": {"podSpec": {"lifecycle": {"postStart": {"sleep": {"seconds": 5}}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "duration field spec.agentDefaults.podSpec.lifecycle.postStart.sleep accepts valid value" || return 1
  _gen_apply - '{"spec": {"agentDefaults": {"podSpec": {"lifecycle": {"postStart": {"sleep": {"seconds": "forever"}}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_reject "duration field spec.agentDefaults.podSpec.lifecycle.postStart.sleep rejects invalid value" sleep || return 1
}

# CRD KubeadpConfig duration field spec.agentDefaults.podSpec.lifecycle.preStop.sleep valid/invalid
case_crds_155_kubeadpconfig_dur_agentdefaults_podspec_lifecycl_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply - '{"spec": {"agentDefaults": {"podSpec": {"lifecycle": {"preStop": {"sleep": {"seconds": 5}}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "duration field spec.agentDefaults.podSpec.lifecycle.preStop.sleep accepts valid value" || return 1
  _gen_apply - '{"spec": {"agentDefaults": {"podSpec": {"lifecycle": {"preStop": {"sleep": {"seconds": "forever"}}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_reject "duration field spec.agentDefaults.podSpec.lifecycle.preStop.sleep rejects invalid value" sleep || return 1
}

# CRD KubeadpConfig duration field spec.cleanup.ttlSecondsAfterFinished valid/invalid
case_crds_156_kubeadpconfig_dur_cleanup_ttlsecondsafterfinishe() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply - '{"spec": {"cleanup": {"ttlSecondsAfterFinished": 86400}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "duration field spec.cleanup.ttlSecondsAfterFinished accepts valid value" || return 1
  _gen_apply - '{"spec": {"cleanup": {"ttlSecondsAfterFinished": "forever"}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_reject "duration field spec.cleanup.ttlSecondsAfterFinished rejects invalid value" ttlSecondsAfterFinished || return 1
}

# CRD KubeadpConfig duration field spec.workerDefaults.a2a.inboxTtlSecs valid/invalid
case_crds_157_kubeadpconfig_dur_workerdefaults_a2a_inboxttlsec() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply - '{"spec": {"workerDefaults": {"a2a": {"inboxTtlSecs": 600}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "duration field spec.workerDefaults.a2a.inboxTtlSecs accepts valid value" || return 1
  _gen_apply - '{"spec": {"workerDefaults": {"a2a": {"inboxTtlSecs": "forever"}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_reject "duration field spec.workerDefaults.a2a.inboxTtlSecs rejects invalid value" inboxTtlSecs || return 1
}

# CRD KubeadpConfig duration field spec.workerDefaults.maxRuntime valid/invalid
case_crds_158_kubeadpconfig_dur_workerdefaults_maxruntime() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply - '{"spec": {"workerDefaults": {"maxRuntime": "30m"}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "duration field spec.workerDefaults.maxRuntime accepts valid value" || return 1
  _gen_apply - '{"spec": {"workerDefaults": {"maxRuntime": 42}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_reject "duration field spec.workerDefaults.maxRuntime rejects invalid value" maxRuntime || return 1
}

# CRD KubeadpConfig CEL rule: KubeadpConfig must be named 'cluster'
case_crds_159_kubeadpconfig_cel_kubeadpconfig_must_be_named_cl() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply - '{"spec": {}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "valid base accepted for rule KubeadpConfig must be named 'cluster'" || return 1
  _gen_apply - '{"spec": {}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "not-cluster"}}'
  _gen_reject "CEL rule violated: KubeadpConfig must be named 'cluster'" 'KubeadpConfig must be named '"'"'cluster'"'"'' || return 1
}

# CRD KubeadpConfig CEL rule: either configMapRef or secretRef must be specified
case_crds_160_kubeadpconfig_cel_either_configmapref_or_secretr() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply - '{"spec": {}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "valid base accepted for rule either configMapRef or secretRef must be specified" || return 1
  _gen_apply - '{"spec": {"agentDefaults": {"caBundle": {}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_reject "CEL rule violated: either configMapRef or secretRef must be specified" 'either configMapRef or secretRef must be specified' || return 1
}

# CRD KubeadpConfig CEL rule: only one of configMapRef or secretRef can be specified
case_crds_161_kubeadpconfig_cel_only_one_of_configmapref_or_se() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply - '{"spec": {}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "valid base accepted for rule only one of configMapRef or secretRef can be specified" || return 1
  _gen_apply - '{"spec": {"agentDefaults": {"caBundle": {"configMapRef": {"name": "gen-a"}, "secretRef": {"name": "gen-b"}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_reject "CEL rule violated: only one of configMapRef or secretRef can be specified" 'only one of configMapRef or secretRef can be specified' || return 1
}

# CRD KubeadpConfig CEL rule: keepTokens must be smaller than thresholdTokens
case_crds_162_kubeadpconfig_cel_keeptokens_must_be_smaller_tha() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply - '{"spec": {}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "valid base accepted for rule keepTokens must be smaller than thresholdTokens" || return 1
  _gen_apply - '{"spec": {"agentDefaults": {"compaction": {"keepTokens": 2000, "thresholdTokens": 1000}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_reject "CEL rule violated: keepTokens must be smaller than thresholdTokens" 'keepTokens must be smaller than thresholdTokens' || return 1
}

# CRD KubeadpConfig CEL rule: endpoint is required when enabled is true
case_crds_163_kubeadpconfig_cel_endpoint_is_required_when_enab() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply - '{"spec": {}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "valid base accepted for rule endpoint is required when enabled is true" || return 1
  _gen_apply - '{"spec": {"observability": {"openTelemetry": {"enabled": true}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_reject "CEL rule violated: endpoint is required when enabled is true" 'endpoint is required when enabled is true' || return 1
}

# CRD KubeadpConfig CEL rule: either a non-empty value or valueFrom.secretKeyRef must be specified
case_crds_164_kubeadpconfig_cel_either_a_non_empty_value_or_va() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply - '{"spec": {}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "valid base accepted for rule either a non-empty value or valueFrom.secretKeyRef must be specified" || return 1
  _gen_apply - '{"spec": {"observability": {"openTelemetry": {"headers": {"Gen-Foo": {}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_reject "CEL rule violated: either a non-empty value or valueFrom.secretKeyRef must be specified" 'either a non-empty value or valueFrom.secretKeyRef must be specified' || return 1
}

# CRD KubeadpConfig CEL rule: exactly one of value or secretKeyRef must be specified
case_crds_165_kubeadpconfig_cel_exactly_one_of_value_or_secret() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply - '{"spec": {}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "valid base accepted for rule exactly one of value or secretKeyRef must be specified" || return 1
  _gen_apply - '{"spec": {"workerDefaults": {"proxy": {"http": {"value": "http://gen-proxy:3128", "secretKeyRef": {"name": "gen-secret", "key": "gen-key"}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_reject "CEL rule violated: exactly one of value or secretKeyRef must be specified" 'exactly one of value or secretKeyRef must be specified' || return 1
}

# CRD KubeadpConfig CEL rule: exactly one of value or secretKeyRef must be specified
case_crds_166_kubeadpconfig_cel_exactly_one_of_value_or_secret_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply - '{"spec": {}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "valid base accepted for rule exactly one of value or secretKeyRef must be specified" || return 1
  _gen_apply - '{"spec": {"workerDefaults": {"proxy": {"https": {"value": "http://gen-proxy:3128", "secretKeyRef": {"name": "gen-secret", "key": "gen-key"}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_reject "CEL rule violated: exactly one of value or secretKeyRef must be specified" 'exactly one of value or secretKeyRef must be specified' || return 1
}

# CRD KubeadpConfig CEL rule: exactly one of value or secretKeyRef must be specified
case_crds_167_kubeadpconfig_cel_exactly_one_of_value_or_secret_3() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply - '{"spec": {}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_ok "valid base accepted for rule exactly one of value or secretKeyRef must be specified" || return 1
  _gen_apply - '{"spec": {"workerDefaults": {"proxy": {"noProxy": {"value": "http://gen-proxy:3128", "secretKeyRef": {"name": "gen-secret", "key": "gen-key"}}}}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "KubeadpConfig", "metadata": {"name": "cluster"}}'
  _gen_reject "CEL rule violated: exactly one of value or secretKeyRef must be specified" 'exactly one of value or secretKeyRef must be specified' || return 1
}

# CRD Project enum field spec.contexts[].git.sync.policy: all values valid, bogus value rejected
case_crds_168_project_enum_contexts_git_sync_policy() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "contexts": [{"name": "gen-ctx", "type": "Git", "mountPath": "gen-ctx", "git": {"repository": "https://example.com/gen/repo.git", "sync": {"policy": "HotReload"}}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value HotReload accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "contexts": [{"name": "gen-ctx", "type": "Git", "mountPath": "gen-ctx", "git": {"repository": "https://example.com/gen/repo.git", "sync": {"policy": "Rollout"}}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Rollout accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "contexts": [{"name": "gen-ctx", "type": "Git", "mountPath": "gen-ctx", "git": {"repository": "https://example.com/gen/repo.git", "sync": {"policy": "NotAValue"}}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD Project enum field spec.contexts[].type: all values valid, bogus value rejected
case_crds_169_project_enum_contexts_type() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "contexts": [{"name": "gen-ctx", "type": "Text", "text": "gen text"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Text accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "contexts": [{"name": "gen-ctx", "type": "ConfigMap", "configMap": {"name": "gen-cm"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value ConfigMap accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "contexts": [{"name": "gen-ctx", "type": "Git", "mountPath": "gen-ctx", "git": {"repository": "https://example.com/gen/repo.git"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Git accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "contexts": [{"name": "gen-ctx", "type": "Runtime"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Runtime accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "contexts": [{"name": "gen-ctx", "type": "URL", "url": {"source": "https://example.com/gen/doc"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value URL accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "contexts": [{"name": "gen-ctx", "type": "Skill", "skill": {"repository": "https://example.com/gen/repo.git"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Skill accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "contexts": [{"name": "gen-ctx", "type": "NotAValue"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD Project enum field spec.externalSecrets[].storeRef.kind: all values valid, bogus value rejected
case_crds_170_project_enum_externalsecrets_storeref_kind() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "externalSecrets": [{"name": "gen-es", "storeRef": {"name": "gen-store", "kind": "SecretStore"}, "data": [{"key": "gen/key", "secretKey": "gen-key"}]}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value SecretStore accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "externalSecrets": [{"name": "gen-es", "storeRef": {"name": "gen-store", "kind": "ClusterSecretStore"}, "data": [{"key": "gen/key", "secretKey": "gen-key"}]}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value ClusterSecretStore accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "externalSecrets": [{"name": "gen-es", "storeRef": {"name": "gen-store", "kind": "NotAValue"}, "data": [{"key": "gen/key", "secretKey": "gen-key"}]}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD Project enum field spec.plugins[].target: all values valid, bogus value rejected
case_crds_171_project_enum_plugins_target() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "plugins": [{"name": "gen-plugin", "target": "server"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value server accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "plugins": [{"name": "gen-plugin", "target": "tui"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value tui accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "plugins": [{"name": "gen-plugin", "target": "NotAValue"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD Project enum field spec.repos[].git.sync.policy: all values valid, bogus value rejected
case_crds_172_project_enum_repos_git_sync_policy() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "repos": [{"name": "gen-repo", "git": {"repository": "https://example.com/gen/repo.git", "sync": {"policy": "HotReload"}}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value HotReload accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "repos": [{"name": "gen-repo", "git": {"repository": "https://example.com/gen/repo.git", "sync": {"policy": "Rollout"}}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_ok "enum value Rollout accepted" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "repos": [{"name": "gen-repo", "git": {"repository": "https://example.com/gen/repo.git", "sync": {"policy": "NotAValue"}}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-enum"}}'
  _gen_reject "enum value NotAValue rejected" NotAValue || return 1
}

# CRD Project CEL rule: text is required when type is Text
case_crds_173_project_cel_text_is_required_when_type_is() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule text is required when type is Text" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "contexts": [{"name": "gen-ctx", "type": "Text"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: text is required when type is Text" 'text is required when type is Text' || return 1
}

# CRD Project CEL rule: configMap is required when type is ConfigMap
case_crds_174_project_cel_configmap_is_required_when_typ() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule configMap is required when type is ConfigMap" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "contexts": [{"name": "gen-ctx", "type": "ConfigMap"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: configMap is required when type is ConfigMap" 'configMap is required when type is ConfigMap' || return 1
}

# CRD Project CEL rule: git is required when type is Git
case_crds_175_project_cel_git_is_required_when_type_is_g() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule git is required when type is Git" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "contexts": [{"name": "gen-ctx", "type": "Git"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: git is required when type is Git" 'git is required when type is Git' || return 1
}

# CRD Project CEL rule: url is required when type is URL
case_crds_176_project_cel_url_is_required_when_type_is_u() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule url is required when type is URL" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "contexts": [{"name": "gen-ctx", "type": "URL"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: url is required when type is URL" 'url is required when type is URL' || return 1
}

# CRD Project CEL rule: skill is required when type is Skill
case_crds_177_project_cel_skill_is_required_when_type_is() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule skill is required when type is Skill" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "contexts": [{"name": "gen-ctx", "type": "Skill"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: skill is required when type is Skill" 'skill is required when type is Skill' || return 1
}

# CRD Project CEL rule: mountPath is required for Git context type
case_crds_178_project_cel_mountpath_is_required_for_git() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule mountPath is required for Git context type" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "contexts": [{"name": "gen-ctx", "type": "Git", "git": {"repository": "https://example.com/gen/repo.git"}}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: mountPath is required for Git context type" 'mountPath is required for Git context type' || return 1
}

# CRD Project CEL rule: env can only be set when secretRef.key is specified
case_crds_179_project_cel_env_can_only_be_set_when_secre() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule env can only be set when secretRef.key is specified" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "credentials": [{"name": "gen-cred", "secretRef": {"name": "gen-secret"}, "env": "GEN_VAR"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: env can only be set when secretRef.key is specified" 'env can only be set when secretRef.key is specified' || return 1
}

# CRD Project CEL rule: at least one of data or dataFrom is required
case_crds_180_project_cel_at_least_one_of_data_or_datafr() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule at least one of data or dataFrom is required" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "externalSecrets": [{"name": "gen-es", "storeRef": {"name": "gen-store"}, "data": [], "dataFrom": []}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: at least one of data or dataFrom is required" 'at least one of data or dataFrom is required' || return 1
}

# CRD Project CEL rule: paths must be absolute and must not be /, /proc, /dev or contain ..
case_crds_181_project_cel_paths_must_be_absolute_and_mus() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule paths must be absolute and must not be /, /proc, /dev or contain .." || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "grants": {"roPaths": ["/gen-ok", "/proc"]}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: paths must be absolute and must not be /, /proc, /dev or contain .." 'paths must be absolute and must not be /, /proc, /dev or contain ..' || return 1
}

# CRD Project CEL rule: paths must be absolute and must not be /, /proc, /dev or contain ..
case_crds_182_project_cel_paths_must_be_absolute_and_mus_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule paths must be absolute and must not be /, /proc, /dev or contain .." || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "grants": {"rwPaths": ["/gen-ok", "/proc"]}}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: paths must be absolute and must not be /, /proc, /dev or contain .." 'paths must be absolute and must not be /, /proc, /dev or contain ..' || return 1
}

# CRD Project CEL rule: git source is required
case_crds_183_project_cel_git_source_is_required() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project"}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_ok "valid base accepted for rule git source is required" || return 1
  _gen_apply $STRESS_NS '{"spec": {"displayName": "Stress Gen Project", "skills": [{"name": "gen-skill"}]}, "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project", "metadata": {"namespace": "${STRESS_NS}", "name": "gen-cel"}}'
  _gen_reject "CEL rule violated: git source is required" 'git source is required' || return 1
}

