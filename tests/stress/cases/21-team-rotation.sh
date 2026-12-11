#!/usr/bin/env bash
# Area 21: Peer group credential rotation via kubeadp.io/rotate-group-token

case_team_rotation_01_rotate_group_token() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi

  local group="stress-rot-group"
  local secret="kubeadp-group-${group}"
  local orch="stress-rot-orch"
  local worker="stress-rot-worker"

  ensure_team "$group"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${orch}
  namespace: ${STRESS_NS}
spec:
  role: orchestrator
  teamRef:
    name: ${group}
  workspaceDir: /workspace
  suspend: true
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${worker}
  namespace: ${STRESS_NS}
spec:
  role: worker
  teamRef:
    name: ${group}
  workspaceDir: /workspace
  suspend: true
EOF

  local rc=0
  poll_until 30 2 "group secret ${secret} created" \
    bash -c "kubectl -n '$STRESS_NS' get secret '$secret' >/dev/null 2>&1" || rc=1

  poll_until 30 2 "members have initial tokenEpoch" \
    bash -c "[[ -n \"\$(kubectl -n '$STRESS_NS' get agents.kubeadp.io '$orch' -o jsonpath='{.status.team.tokenEpoch}' 2>/dev/null)\" && -n \"\$(kubectl -n '$STRESS_NS' get agents.kubeadp.io '$worker' -o jsonpath='{.status.team.tokenEpoch}' 2>/dev/null)\" ]]" || rc=1

  if [[ "$rc" == "0" ]]; then
    local tok_before jkey_before orch_ep_before worker_ep_before
    tok_before=$(kubectl -n "$STRESS_NS" get secret "$secret" -o jsonpath='{.data.api-token}' 2>/dev/null || true)
    jkey_before=$(kubectl -n "$STRESS_NS" get secret "$secret" -o jsonpath='{.data.jobset-root-key}' 2>/dev/null || true)
    orch_ep_before=$(kubectl -n "$STRESS_NS" get agents.kubeadp.io "$orch" -o jsonpath='{.status.team.tokenEpoch}' 2>/dev/null || true)
    worker_ep_before=$(kubectl -n "$STRESS_NS" get agents.kubeadp.io "$worker" -o jsonpath='{.status.team.tokenEpoch}' 2>/dev/null || true)

    kctl -n "$STRESS_NS" annotate agents.kubeadp.io "$orch" kubeadp.io/rotate-group-token=stress-nonce-1 --overwrite >/dev/null

    poll_until 30 2 "group api-token rotated and tokenEpoch updated" \
      bash -c "
        tok=\$(kubectl -n '$STRESS_NS' get secret '$secret' -o jsonpath='{.data.api-token}' 2>/dev/null || true)
        jkey=\$(kubectl -n '$STRESS_NS' get secret '$secret' -o jsonpath='{.data.jobset-root-key}' 2>/dev/null || true)
        oep=\$(kubectl -n '$STRESS_NS' get agents.kubeadp.io '$orch' -o jsonpath='{.status.team.tokenEpoch}' 2>/dev/null || true)
        wep=\$(kubectl -n '$STRESS_NS' get agents.kubeadp.io '$worker' -o jsonpath='{.status.team.tokenEpoch}' 2>/dev/null || true)
        [[ -n \"\$tok\" && \"\$tok\" != '$tok_before' && \"\$jkey\" == '$jkey_before' && \"\$oep\" != '$orch_ep_before' && \"\$wep\" != '$worker_ep_before' ]]
      " || rc=1
  fi

  kctl -n "$STRESS_NS" delete agents.kubeadp.io "$orch" "$worker" --ignore-not-found >/dev/null 2>&1 || true
  kctl -n "$STRESS_NS" delete secret "$secret" --ignore-not-found >/dev/null 2>&1 || true
  return "$rc"
}
