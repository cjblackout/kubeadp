#!/usr/bin/env bash
# Area O: Features matrix (GET /api/v1/features reflects config)

# GET /api/v1/features returns expected feature flags for current config
case_features_01_get_features() {
  rest_call admin GET "/api/v1/features"
  assert_http_status "200" "GET /api/v1/features" || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    assert_jq "$REST_BODY" '.features != null' "features object present" || return 1
  fi
}

# GET /api/v1/features?agent=stress-worker returns worker-specific capabilities
case_features_02_worker_capabilities() {
  rest_call admin GET "/api/v1/features?namespace=${STRESS_NS}&agent=stress-worker"
  assert_http_status "200" "GET /api/v1/features for worker" || return 1
}

# Effective features: Team scope reflects the Team CR (a2a toggled off)
case_features_03_team_scope() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s teams.kubeadp.io stress-team-feats "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Team
metadata:
  name: stress-team-feats
  namespace: ${STRESS_NS}
spec:
  displayName: Stress Features Team
  a2a:
    enabled: false
EOF
  rest_call admin GET "/api/v1/features?namespace=${STRESS_NS}&kind=Team&name=stress-team-feats"
  assert_http_status "200" "GET /api/v1/features team scope" || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    assert_jq "$REST_BODY" '.features["team.a2a"].enabled == false' "team.a2a disabled by CR" || return 1
  fi
}

# Effective features: Agent scope for a ready worker in a Team exposes job/auth, not sessions
case_features_04_agent_scope() {
  require_agent_ready "stress-worker" || return $?
  local orig_team
  orig_team="$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-worker -o jsonpath='{.spec.teamRef.name}' 2>/dev/null || true)"
  [[ -z "$orig_team" ]] && orig_team="stress-agents"
  cleanup_init
  trap cleanup_run RETURN
  # LIFO order: restore stress-worker's teamRef FIRST so TeamReconciler removes the finalizer,
  # then delete stress-team-feats2 with a bounded timeout.
  cleanup_register "kctl -n '${STRESS_NS}' delete teams.kubeadp.io stress-team-feats2 --ignore-not-found --timeout=30s >/dev/null 2>&1 || true"
  cleanup_register "kctl -n '${STRESS_NS}' patch agents.kubeadp.io stress-worker --type=merge -p '{\"spec\":{\"teamRef\":{\"name\":\"${orig_team}\"}}}' >/dev/null 2>&1 || true"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Team
metadata:
  name: stress-team-feats2
  namespace: ${STRESS_NS}
spec:
  displayName: Stress Features Team 2
EOF
  kctl -n "$STRESS_NS" patch agents.kubeadp.io stress-worker --type=merge -p '{"spec":{"teamRef":{"name":"stress-team-feats2"}}}' >/dev/null
  rest_call admin GET "/api/v1/features?namespace=${STRESS_NS}&kind=Agent&name=stress-worker"
  assert_http_status "200" "GET /api/v1/features agent scope" || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    assert_jq "$REST_BODY" '.features["agent.createJob"].enabled == true' "agent.createJob for ready worker in a Team" || return 1
    assert_jq "$REST_BODY" '.features["agent.auth"].enabled == true' "agent.auth for worker" || return 1
    assert_jq "$REST_BODY" '.features["agent.createSession"].enabled == true' "agent.createSession for an agent that hosts both" || return 1

    cleanup_k8s agents.kubeadp.io stress-feat-jobs "$STRESS_NS"
    kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF || return 1
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-feat-jobs
  namespace: ${STRESS_NS}
spec:
  hosts: [jobs]
  suspend: true
  workspaceDir: /workspace
  teamRef: { name: ${orig_team} }
  projects: [{ name: stress-worker }]
EOF
    rest_call admin GET "/api/v1/features?namespace=${STRESS_NS}&kind=Agent&name=stress-feat-jobs"
    assert_http_status "200" "GET /api/v1/features of an agent for jobs" || return 1
    assert_jq "$REST_BODY" '.features["agent.createSession"].enabled == false' "agent.createSession off for an agent that hosts only jobs" || return 1
  fi
}
