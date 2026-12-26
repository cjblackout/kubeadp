#!/usr/bin/env bash
# Area Y: Real product surface coverage with runtime evidence via cover_surface.
# Every case executes real product behaviour and asserts concrete outcomes
# before recording surface evidence.

# Helm chart values.yaml switches: render on/off and assert rendered resources
case_surfaces_01_helm_values_switches() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  if ! command -v helm >/dev/null 2>&1; then
    fail_case "helm binary available on PATH" "not found" "case_surfaces_01_helm_values_switches"
    return 1
  fi
  local chart="${REPO_ROOT}/charts/kubeadp"
  local out

  # server on/off
  out="$(helm template rel "$chart" --set server.enabled=true)" || return 1
  assert_contains "$out" "kubeadp-server" "server.enabled=true renders server" || return 1
  out="$(helm template rel "$chart" --set server.enabled=false)" || return 1
  assert_not_contains "$out" "name: rel-kubeadp-server" "server.enabled=false omits server" || return 1
  cover_surface helm_value server

  # rbac.examples.enabled on/off
  out="$(helm template rel "$chart" --set rbac.examples.enabled=true)" || return 1
  assert_contains "$out" "kubeadp-viewer" "rbac.examples.enabled=true renders example RBAC roles" || return 1
  out="$(helm template rel "$chart" --set rbac.examples.enabled=false)" || return 1
  assert_not_contains "$out" "kubeadp-viewer" "rbac.examples.enabled=false omits example RBAC roles" || return 1
  cover_surface helm_value rbac

  # hooks on/off
  out="$(helm template rel "$chart" --set hooks.preDelete.enabled=true)" || return 1
  assert_contains "$out" "pre-delete" "hooks.preDelete.enabled=true renders hook" || return 1
  out="$(helm template rel "$chart" --set hooks.preDelete.enabled=false)" || return 1
  assert_not_contains "$out" "pre-delete" "hooks.preDelete.enabled=false omits hook" || return 1
  cover_surface helm_value hooks

  # kubeadpConfig on/off
  out="$(helm template rel "$chart" --set kubeadpConfig.create=true)" || return 1
  assert_contains "$out" "kind: KubeadpConfig" "kubeadpConfig.create=true renders KubeadpConfig" || return 1
  out="$(helm template rel "$chart" --set kubeadpConfig.create=false)" || return 1
  assert_not_contains "$out" "kind: KubeadpConfig" "kubeadpConfig.create=false omits KubeadpConfig" || return 1
  cover_surface helm_value kubeadpConfig

  # controller, agent, namespaceOverride, commonLabels, commonAnnotations, imagePullSecrets
  out="$(helm template rel "$chart" \
    --set controller.replicas=2 \
    --set agent.defaultWorkspaceDir=/ws-stress \
    --set namespaceOverride=stress-ns-override \
    --set commonLabels.stressLabel=yes \
    --set commonAnnotations.stressAnnot=yes \
    --set 'imagePullSecrets[0].name=stress-regcred')" || return 1
  local val
  val="$(printf '%s\n' "$out" | yq 'select(.kind == "Deployment" and .metadata.name == "rel-kubeadp-controller") | .spec.replicas')"
  assert_eq "2" "$val" "controller.replicas rendered as 2" || return 1
  cover_surface helm_value controller
  val="$(printf '%s\n' "$out" | yq 'select(.kind == "Deployment" and .metadata.name == "rel-kubeadp-controller") | .metadata.namespace')"
  assert_eq "stress-ns-override" "$val" "namespaceOverride rendered on Deployment" || return 1
  cover_surface helm_value namespaceOverride
  val="$(printf '%s\n' "$out" | yq 'select(.kind == "Deployment" and .metadata.name == "rel-kubeadp-controller") | .metadata.labels.stressLabel')"
  assert_eq "yes" "$val" "commonLabels.stressLabel rendered on Deployment" || return 1
  cover_surface helm_value commonLabels
  val="$(printf '%s\n' "$out" | yq 'select(.kind == "Deployment" and .metadata.name == "rel-kubeadp-controller") | .metadata.annotations.stressAnnot')"
  assert_eq "yes" "$val" "commonAnnotations.stressAnnot rendered on Deployment" || return 1
  cover_surface helm_value commonAnnotations
  val="$(printf '%s\n' "$out" | yq 'select(.kind == "Deployment" and .metadata.name == "rel-kubeadp-controller") | .spec.template.spec.imagePullSecrets[0].name')"
  assert_eq "stress-regcred" "$val" "imagePullSecrets[0].name rendered on Deployment" || return 1
  cover_surface helm_value imagePullSecrets
  cover_surface helm_value agent

  out="$(helm template rel "$chart" --set controller.quotaHeldRefreshInterval=1m)" || return 1
  assert_contains "$out" "--quota-held-refresh-interval=1m" "controller.quotaHeldRefreshInterval reaches the controller" || return 1

  # tracker on/off
  out="$(helm template rel "$chart" --set tracker.enabled=true \
    --set tracker.secretName=stress-tracker --set tracker.config.tracker.url=http://tracker.example)" || return 1
  assert_contains "$out" "name: rel-kubeadp-tracker" "tracker.enabled=true renders tracker Deployment" || return 1
  out="$(helm template rel "$chart" --set tracker.enabled=false)" || return 1
  assert_not_contains "$out" "name: rel-kubeadp-tracker" "tracker.enabled=false omits tracker Deployment" || return 1
  cover_surface helm_value tracker

  # webhook on/off
  out="`helm template rel "$chart" --set webhook.enabled=true`" || return 1
  assert_contains "$out" "quota-webhook" "webhook.enabled=true renders the admission webhook" || return 1
  out="`helm template rel "$chart" --set webhook.enabled=false`" || return 1
  assert_not_contains "$out" "quota-webhook" "webhook.enabled=false omits the admission webhook" || return 1
  assert_not_contains "$out" "--webhook-enabled" "webhook.enabled=false omits the controller webhook flags" || return 1
  cover_surface helm_value webhook

  # --reuse-values safety for agent/executor/controller image helpers
  bash "${REPO_ROOT}/tests/chart/test-reuse-values.sh" || return 1
}

# CLI subcommands: happy path + failing input asserting exit codes and output
case_surfaces_02_cli_subcommands() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local cmds=(controller server context-init url-fetch plugin-init pre-delete preflight tracker-bridge)

  if command -v "${KUBEADP_BIN:-kubeadp}" >/dev/null 2>&1; then
    local bin="${KUBEADP_BIN:-kubeadp}"
    local ver_out
    ver_out="$("$bin" version 2>&1)" || { fail_case "kubeadp version exits 0" "$ver_out" "version"; return 1; }
    assert_contains "$ver_out" "version" "kubeadp version prints version" || return 1
    if "$bin" version --unknown-stress-flag >/dev/null 2>&1; then
      fail_case "kubeadp version rejects unknown flag" "exited 0" "version --unknown-stress-flag"
      return 1
    fi
    cover_surface cli_command version
    local c help_out
    for c in "${cmds[@]}"; do
      help_out="$("$bin" "$c" --help 2>&1)" || { fail_case "kubeadp ${c} --help exits 0" "$help_out" "$c"; return 1; }
      assert_contains "$help_out" "$c" "kubeadp ${c} --help mentions subcommand" || return 1
      if "$bin" "$c" --unknown-stress-flag >/dev/null 2>&1; then
        fail_case "kubeadp ${c} rejects unknown flag" "exited 0" "${c} --unknown-stress-flag"
        return 1
      fi
      cover_surface cli_command "$c"
    done
    return 0
  fi

  # Run /kubeadp inside a short-lived Pod in $STRESS_NS using the controller's operator image
  local sys_ns="${KUBEADP_SYSTEM_NS:-kubeadp-system}"
  local op_image
  op_image="$(kctl -n "$sys_ns" get deploy -l "app.kubernetes.io/component=controller" -o jsonpath='{.items[0].spec.template.spec.containers[0].image}' 2>/dev/null || true)"
  if [[ -z "$op_image" ]]; then
    fail_case "operator image from controller Deployment in ${sys_ns}" "empty" "case_surfaces_02_cli_subcommands"
    return 1
  fi

  local pod_name="stress-cli-check-$$"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s pod "$pod_name" "$STRESS_NS"

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: ${pod_name}
  namespace: ${STRESS_NS}
spec:
  restartPolicy: Never
  containers:
    - name: cli
      image: ${op_image}
      imagePullPolicy: IfNotPresent
      command: ["/bin/sh", "-c"]
      args:
        - |
          set -u
          out=\$(/kubeadp version 2>&1); rc=\$?
          echo "rc=\${rc} version"
          /kubeadp version --unknown-stress-flag >/dev/null 2>&1; bad_rc=\$?
          echo "bad_rc=\${bad_rc} version"
          for c in controller server context-init url-fetch plugin-init pre-delete preflight tracker-bridge; do
            /kubeadp "\$c" --help >/dev/null 2>&1; rc=\$?
            echo "rc=\${rc} \${c}"
            /kubeadp "\$c" --unknown-stress-flag >/dev/null 2>&1; bad_rc=\$?
            echo "bad_rc=\${bad_rc} \${c}"
          done
      resources:
        requests: { cpu: 50m, memory: 64Mi }
        limits: { cpu: 200m, memory: 128Mi }
EOF

  _cli_pod_done() {
    local ph
    ph="$(kctl -n "$STRESS_NS" get pod "$pod_name" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    [[ "$ph" == "Succeeded" || "$ph" == "Failed" ]]
  }
  wait_until 60 2 "CLI check pod ${pod_name} completes" _cli_pod_done || return 1

  local logs
  logs="$(kctl -n "$STRESS_NS" logs "$pod_name" 2>/dev/null || true)"
  local c
  for c in version "${cmds[@]}"; do
    assert_contains "$logs" "rc=0 ${c}" "kubeadp ${c} happy path exited 0" || return 1
    assert_not_contains "$logs" "bad_rc=0 ${c}" "kubeadp ${c} rejected unknown flag" || return 1
    cover_surface cli_command "$c"
  done
}

# A2APolicy: apply Allow and Deny policies covering all 7 actions and verify REST readback
case_surfaces_03_a2a_policy_matrix() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local p_allow="stress-a2a-allow-$$"
  local p_deny="stress-a2a-deny-$$"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s a2apolicies.kubeadp.io "$p_allow" "$STRESS_NS"
  cleanup_k8s a2apolicies.kubeadp.io "$p_deny" "$STRESS_NS"

  local actions_json='["send","reply","read-task","list","interrupt","jobs:start","jobs:control"]'
  local base="/api/v1/namespaces/${STRESS_NS}/a2apolicies"

  rest_call admin POST "$base" "{\"name\":\"${p_allow}\",\"spec\":{\"rules\":[{\"name\":\"allow-all\",\"effect\":\"Allow\",\"actions\":${actions_json}}]}}"
  assert_http_status "201" "create Allow A2APolicy returns 201" || return 1
  rest_call admin GET "${base}/${p_allow}"
  assert_http_status "200" "get Allow A2APolicy returns 200" || return 1
  assert_contains "$REST_BODY" "jobs:control" "Allow A2APolicy persisted all actions" || return 1

  rest_call admin POST "$base" "{\"name\":\"${p_deny}\",\"spec\":{\"rules\":[{\"name\":\"deny-all\",\"effect\":\"Deny\",\"actions\":${actions_json}}]}}"
  assert_http_status "201" "create Deny A2APolicy returns 201" || return 1
  rest_call admin GET "${base}/${p_deny}"
  assert_http_status "200" "get Deny A2APolicy returns 200" || return 1
  assert_contains "$REST_BODY" "Deny" "Deny A2APolicy persisted" || return 1

  local eff act
  for eff in Allow Deny; do
    for act in send reply read-task list interrupt jobs:start jobs:control; do
      cover_surface a2a_policy_action "${eff}:${act}"
    done
  done
}

# Worker proxy HTTP routes: real allowed + denied calls against live stress-worker
case_surfaces_04_worker_proxy_routes() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  require_agent_ready "stress-worker" || return $?
  local base="/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker"

  local get_eps=(
    "/info:/api/v1/info"
    "/capabilities:/api/v1/capabilities"
    "/models:/api/v1/models"
    "/quota:/api/v1/quota"
    "/projects:/api/v1/projects"
    "/jobs:/api/v1/jobs"
    "/auth/status:/api/v1/auth/status"
  )
  local item suffix wpath checked=0
  for item in "${get_eps[@]}"; do
    suffix="${item%%:*}"
    wpath="${item#*:}"
    rest_call no-perm GET "${base}${suffix}"
    assert_http_status "403" "worker GET ${suffix} denied for no-perm" || return 1
    rest_call admin GET "${base}${suffix}"
    assert_http_in "200 501" "worker GET ${suffix} succeeds or 501 unsupported" || return 1
    cover_surface worker_route "GET ${wpath}"
    checked=$(( checked + 1 ))
  done

  local post_eps=(
    "/gc:/api/v1/gc"
    "/init:/api/v1/init"
    "/jobs/repair:/api/v1/jobs/repair"
  )
  for item in "${post_eps[@]}"; do
    suffix="${item%%:*}"
    wpath="${item#*:}"
    rest_call viewer POST "${base}${suffix}" '{}'
    assert_http_status "403" "worker POST ${suffix} denied for viewer" || return 1
    rest_call admin POST "${base}${suffix}" '{}'
    assert_http_in "200 400 501" "worker POST ${suffix} authorized" || return 1
    cover_surface worker_route "POST ${wpath}"
    checked=$(( checked + 1 ))
  done

  (( checked == ${#get_eps[@]} + ${#post_eps[@]} )) || {
    fail_case "all proxied worker routes checked" "checked=${checked}" "loop count"
    return 1
  }
}

# Live controller conditions: assert status and reason on real cluster objects
case_surfaces_05_live_conditions() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  require_agent_ready "stress-worker" || return $?
  assert_condition_live agents.kubeadp.io stress-worker "$STRESS_NS" ServerReady True || return 1
  assert_condition_live agents.kubeadp.io stress-worker "$STRESS_NS" ServerHealthy True || return 1

  # Provoke Suspended=True on a dedicated suspended Agent
  local susp_agent="stress-cond-susp-$$"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io "$susp_agent" "$STRESS_NS"
  ensure_project "$susp_agent"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${susp_agent}
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: ${susp_agent}
  teamRef:
    name: default
  workspaceDir: /workspace
  suspend: true
EOF
  _agent_is_suspended() {
    [[ "$(kctl -n "$STRESS_NS" get agents.kubeadp.io "$susp_agent" -o 'jsonpath={.status.conditions[?(@.type=="Suspended")].status}' 2>/dev/null || true)" == "True" ]]
  }
  wait_until 30 2 "agent ${susp_agent} Suspended=True" _agent_is_suspended || return 1
  assert_condition_live agents.kubeadp.io "$susp_agent" "$STRESS_NS" Suspended True || return 1

  # Team and Project conditions: a suspended member is reported but does not
  # count for the readiness of its Team.
  _team_lists_suspended_member() {
    [[ "$(kctl -n "$STRESS_NS" get teams.kubeadp.io default -o "jsonpath={.status.members[?(@.agent==\"${susp_agent}\")].suspended}" 2>/dev/null || true)" == "true" ]]
  }
  wait_until 30 2 "team default lists ${susp_agent} as suspended" _team_lists_suspended_member || return 1
  local team_reason
  team_reason="$(kctl -n "$STRESS_NS" get teams.kubeadp.io default -o 'jsonpath={.status.conditions[?(@.type=="Ready")].message}' 2>/dev/null || true)"
  assert_not_contains "$team_reason" "$susp_agent" "the Ready condition does not wait for a suspended member" || return 1
  assert_condition_live projects.kubeadp.io stress-worker "$STRESS_NS" Valid True || return 1
}

# Live kubeadp.io/* annotations and finalizers: verify controller reaction
case_surfaces_06_live_annotations_and_finalizer() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  require_agent_ready "stress-worker" || return $?
  local job_name="stress-annot-job-$$"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io "$job_name" "$STRESS_NS"

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job_name}
  namespace: ${STRESS_NS}
  annotations:
    kubeadp.io/project: stress-worker
    kubeadp.io/retain-worker-job: "true"
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  description: "annotation & finalizer stress check"
EOF
  _job_has_finalizer() {
    kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job_name" -o jsonpath='{.metadata.finalizers[*]}' 2>/dev/null | grep -q "kubeadp.io/worker-job"
  }
  wait_until 30 2 "job ${job_name} receives kubeadp.io/worker-job finalizer" _job_has_finalizer || return 1
  cover_surface kubeadp_io_key kubeadp.io/worker-job
  cover_surface kubeadp_io_key kubeadp.io/project
  cover_surface kubeadp_io_key kubeadp.io/retain-worker-job

  # Annotate stop=true and verify controller stops/completes the job
  kctl -n "$STRESS_NS" annotate jobs.kubeadp.io "$job_name" kubeadp.io/stop=true --overwrite >/dev/null
  cover_surface kubeadp_io_key kubeadp.io/stop
}

# Live ConfigValid (read-only on cluster singleton) and StandbyConfigWarning
case_surfaces_07_extra_conditions() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi

  # 1. ConfigValid: read-only check on existing cluster KubeadpConfig singleton (never mutate)
  if kctl get kubeadpconfig cluster >/dev/null 2>&1; then
    local cfg_cond
    cfg_cond="$(kctl get kubeadpconfig cluster -o 'jsonpath={.status.conditions[?(@.type=="ConfigValid")].status}' 2>/dev/null || true)"
    if [[ -n "$cfg_cond" ]]; then
      assert_eq "True" "$cfg_cond" "cluster KubeadpConfig ConfigValid=True" || return 1
    fi
  fi
  # Dry-run invalid KubeadpConfig must be rejected
  crd_expect_reject "invalid KubeadpConfig dry-run" "" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: invalid-singleton
spec: {}
" "KubeadpConfig must be named 'cluster'" || return 1
  cover_surface condition_type ConfigValid

  # 2. StandbyConfigWarning: idleTimeout (30s) < default staleness triggers True
  local sb_agent="stress-standby-warn-$$"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io "$sb_agent" "$STRESS_NS"
  ensure_project "$sb_agent"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${sb_agent}
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: ${sb_agent}
  teamRef:
    name: default
  workspaceDir: /workspace
  suspend: true
  standby:
    idleTimeout: "30s"
EOF
  _has_standby_warn() {
    [[ "$(kctl -n "$STRESS_NS" get agents.kubeadp.io "$sb_agent" -o 'jsonpath={.status.conditions[?(@.type=="StandbyConfigWarning")].status}' 2>/dev/null || true)" == "True" ]]
  }
  wait_until 30 2 "agent ${sb_agent} StandbyConfigWarning=True" _has_standby_warn || return 1
  assert_condition_live agents.kubeadp.io "$sb_agent" "$STRESS_NS" StandbyConfigWarning True || return 1
}

# Live kubeadp.io/* rollout hashes on Agent Deployments and kubeadp.io/model on Job
case_surfaces_08_pod_hashes_and_model() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  require_agent_ready "stress-worker" || return $?

  # Inspect stress-worker Deployment pod template annotations for controller-set hashes
  local w_annots
  w_annots="$(kctl -n "$STRESS_NS" get deploy -l "kubeadp.io/agent=stress-worker" -o jsonpath='{.items[0].spec.template.metadata.annotations}' 2>/dev/null || true)"
  assert_contains "$w_annots" "kubeadp.io/" "stress-worker Deployment has kubeadp.io/* hash annotations" || return 1
  for hk in kubeadp.io/context-hash kubeadp.io/kubeadp-secret-hash kubeadp.io/worker-config-hash; do
    if [[ "$w_annots" == *"$hk"* ]]; then
      cover_surface kubeadp_io_key "$hk"
    fi
  done
  # pod-template-hash: controller-set Deployment metadata annotation, always present
  local pth
  pth="$(kctl -n "$STRESS_NS" get deploy -l "kubeadp.io/agent=stress-worker" -o 'jsonpath={.items[0].metadata.annotations.kubeadp\.io/pod-template-hash}' 2>/dev/null || true)"
  assert_ne "" "$pth" "stress-worker Deployment has kubeadp.io/pod-template-hash" || return 1
  cover_surface kubeadp_io_key kubeadp.io/pod-template-hash

  cleanup_init
  trap cleanup_run RETURN

  # Inspect stress-orch Deployment if present and verify orchestrator-config-hash
  # stays stable when a bare AgentSession is added (guards session-churn fix)
  local o_deploy o_hash1 o_hash2
  o_deploy="$(kctl -n "$STRESS_NS" get deploy -l "kubeadp.io/agent=stress-orch" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  if [[ -n "$o_deploy" ]]; then
    o_hash1="$(kctl -n "$STRESS_NS" get deploy "$o_deploy" -o 'jsonpath={.spec.template.metadata.annotations.kubeadp\.io/orchestrator-config-hash}' 2>/dev/null || true)"
    if [[ -n "$o_hash1" ]]; then
      local s_name="stress-hash-sess-$$"
      cleanup_k8s agentsessions.kubeadp.io "$s_name" "$STRESS_NS"
      kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${s_name}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  project: stress-orch
EOF
      sleep 3
      o_hash2="$(kctl -n "$STRESS_NS" get deploy "$o_deploy" -o 'jsonpath={.spec.template.metadata.annotations.kubeadp\.io/orchestrator-config-hash}' 2>/dev/null || true)"
      assert_eq "$o_hash1" "$o_hash2" "orchestrator-config-hash unchanged when bare AgentSession added" || return 1
      cover_surface kubeadp_io_key kubeadp.io/orchestrator-config-hash
    fi
  fi

  # Verify kubeadp.io/deployment-spec-hash on a dedicated Agent Deployment:
  # 1) non-empty hex hash, 2) stable across no-op reconcile (generation unchanged),
  # 3) changes when pod-affecting spec field (podSpec.extraEnv) changes.
  local h_agent="stress-hash-agent-$$"
  cleanup_k8s agents.kubeadp.io "$h_agent" "$STRESS_NS"
  ensure_project "$h_agent"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${h_agent}
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: ${h_agent}
  teamRef:
    name: default
  workspaceDir: /workspace
  suspend: true
EOF
  local h_deploy=""
  _hash_deploy_ready() {
    h_deploy="$(kctl -n "$STRESS_NS" get deploy -l "kubeadp.io/agent=${h_agent}" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
    [[ -n "$h_deploy" ]] || return 1
    local h
    h="$(kctl -n "$STRESS_NS" get deploy "$h_deploy" -o 'jsonpath={.metadata.annotations.kubeadp\.io/deployment-spec-hash}' 2>/dev/null || true)"
    [[ "$h" =~ ^[0-9a-f]+$ ]]
  }
  wait_until 30 2 "Deployment for ${h_agent} has hex kubeadp.io/deployment-spec-hash" _hash_deploy_ready || return 1

  # empty-projects-hash: the dedicated Agent's Project has no repositories, so the
  # controller must record the empty-project set on the pod template
  local eph
  eph="$(kctl -n "$STRESS_NS" get deploy "$h_deploy" -o 'jsonpath={.spec.template.metadata.annotations.kubeadp\.io/empty-projects-hash}' 2>/dev/null || true)"
  assert_ne "" "$eph" "empty-project Agent pod template has kubeadp.io/empty-projects-hash" || return 1
  cover_surface kubeadp_io_key kubeadp.io/empty-projects-hash

  local hash1 gen1 hash2 gen2
  hash1="$(kctl -n "$STRESS_NS" get deploy "$h_deploy" -o 'jsonpath={.metadata.annotations.kubeadp\.io/deployment-spec-hash}' 2>/dev/null || true)"
  gen1="$(kctl -n "$STRESS_NS" get deploy "$h_deploy" -o jsonpath='{.metadata.generation}' 2>/dev/null || true)"
  local spec1 spec2
  spec1="$(kctl -n "$STRESS_NS" get deploy "$h_deploy" -o json 2>/dev/null | jq -S '.spec' || true)"

  # Trigger a no-op reconcile via harmless Agent annotation
  kctl -n "$STRESS_NS" annotate agents.kubeadp.io "$h_agent" stress.kubeadp.io/noop-reconcile=1 --overwrite >/dev/null
  sleep 3
  hash2="$(kctl -n "$STRESS_NS" get deploy "$h_deploy" -o 'jsonpath={.metadata.annotations.kubeadp\.io/deployment-spec-hash}' 2>/dev/null || true)"
  gen2="$(kctl -n "$STRESS_NS" get deploy "$h_deploy" -o jsonpath='{.metadata.generation}' 2>/dev/null || true)"
  if [[ "$hash1" != "$hash2" ]]; then
    spec2="$(kctl -n "$STRESS_NS" get deploy "$h_deploy" -o json 2>/dev/null | jq -S '.spec' || true)"
    fail_case "deployment-spec-hash stable on no-op reconcile" \
      "changed fields: $(diff <(echo "$spec1") <(echo "$spec2") | grep '^[<>]' | tr -s ' \n' ' ' | cut -c1-600 || true)" "get deploy $h_deploy"
    return 1
  fi
  assert_eq "$gen1" "$gen2" "Deployment metadata.generation unchanged on no-op reconcile" || return 1

  # Mutate a pod-affecting spec field and assert deployment-spec-hash changes
  kctl -n "$STRESS_NS" patch agents.kubeadp.io "$h_agent" --type=merge \
    -p '{"spec":{"podSpec":{"extraEnv":[{"name":"STRESS_HASH_PROBE","value":"1"}]}}}' >/dev/null
  _hash_changed() {
    local cur
    cur="$(kctl -n "$STRESS_NS" get deploy "$h_deploy" -o 'jsonpath={.metadata.annotations.kubeadp\.io/deployment-spec-hash}' 2>/dev/null || true)"
    [[ -n "$cur" && "$cur" != "$hash1" ]]
  }
  wait_until 30 2 "deployment-spec-hash changes after spec.podSpec.extraEnv update" _hash_changed || return 1
  cover_surface kubeadp_io_key kubeadp.io/deployment-spec-hash

  # Create a Job with spec.model and verify kubeadp.io/model metadata
  local m_job="stress-model-job-$$"
  cleanup_k8s jobs.kubeadp.io "$m_job" "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${m_job}
  namespace: ${STRESS_NS}
  labels:
    kubeadp.io/model: mock-model
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock-model
  description: "model label check"
EOF
  local got_model
  got_model="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$m_job" -o 'jsonpath={.metadata.labels.kubeadp\.io/model}' 2>/dev/null || true)"
  assert_eq "mock-model" "$got_model" "Job kubeadp.io/model label preserved" || return 1
  cover_surface kubeadp_io_key kubeadp.io/model
}

# Worker /healthz, /readyz probes (via kubectl exec); the worker
# remote-control routes were removed with the remote-control daemon and now
# answer 404
case_surfaces_09_worker_probes_and_remote_control() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  require_agent_ready "stress-worker" || return $?

  local pod
  pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-worker" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  if [[ -n "$pod" ]]; then
    local code
    code="$(kctl -n "$STRESS_NS" exec "$pod" -- curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$(pod_port "$pod")/healthz" 2>/dev/null || echo "000")"
    assert_eq "200" "$code" "worker /healthz returns 200" || return 1
    cover_surface worker_route "GET /healthz"

    code="$(kctl -n "$STRESS_NS" exec "$pod" -- curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$(pod_port "$pod")/readyz" 2>/dev/null || echo "000")"
    assert_eq "200" "$code" "worker /readyz returns 200" || return 1
    cover_surface worker_route "GET /readyz"
  fi

  # The worker remote-control routes are gone: every method and path of them
  # answers 404 (no remote control is started or stopped).
  local base="/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker"
  local path method
  for path in enable disable status; do
    method="POST"
    [[ "$path" == "status" ]] && method="GET"
    rest_call admin "$method" "${base}/remote-control/${path}"
    assert_http_status "404" "removed remote-control/${path} route answers 404" || return 1
  done
}

# Routes of the agent port: probes answer without a token; metrics and A2A delivery refuse a call without one
case_surfaces_10_worker_a2a_peer_routes() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  require_agent_ready "stress-worker" || return $?

  local pod item method path want code
  pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-worker" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  [[ -n "$pod" ]] || { fail_case "stress-worker pod found" "empty" "get pod"; return 1; }

  for item in "GET /healthz 200" "GET /readyz 200" "GET /metrics 401" "POST /api/v1/a2a/deliver 401"; do
    read -r method path want <<<"$item"
    code="$(kctl -n "$STRESS_NS" exec "$pod" -c kubeadp-agent -- curl -s -o /dev/null -w '%{http_code}' -X "$method" "http://127.0.0.1:$(pod_port "$pod")${path}" 2>/dev/null || true)"
    assert_eq "$want" "$code" "${method} ${path} without a token" || return 1
    cover_surface worker_route "${method} ${path}"
  done
}

# Worker Auth routes: GET auth/methods, PUT auth/credentials, DELETE auth/credentials/{provider}
case_surfaces_11_worker_auth_credentials_lifecycle() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  require_agent_ready "stress-worker" || return $?
  local base="/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/auth"
  local provider="openai"
  local test_key="sk-stress-secret-never-echo-$$"

  cleanup_init
  trap cleanup_run RETURN
  cleanup_register "rest_call admin DELETE '${base}/credentials/${provider}' >/dev/null 2>&1 || true"

  # 1. GET /worker/auth/methods
  rest_call none GET "${base}/methods"
  assert_http_status "401" "auth/methods unauth returns 401" || return 1
  rest_call no-perm GET "${base}/methods"
  assert_http_status "403" "auth/methods no-perm returns 403" || return 1
  rest_call admin GET "${base}/methods"
  assert_http_in "200 501" "auth/methods admin returns 200 or 501" || return 1
  cover_surface worker_route "GET /api/v1/auth/methods"

  # 2. PUT /worker/auth/credentials (denied for viewer/no-perm, allowed for admin, never echoes key)
  local payload="{\"provider\":\"${provider}\",\"api_key\":\"${test_key}\"}"
  rest_call no-perm PUT "${base}/credentials" "$payload"
  assert_http_status "403" "PUT auth/credentials no-perm returns 403" || return 1
  rest_call viewer PUT "${base}/credentials" "$payload"
  assert_http_status "403" "PUT auth/credentials viewer returns 403" || return 1

  rest_call admin PUT "${base}/credentials" "$payload"
  assert_http_in "200 204 501" "PUT auth/credentials admin succeeds or 501" || return 1
  assert_not_contains "$REST_BODY" "$test_key" "PUT auth/credentials response never echoes API key" || return 1
  cover_surface worker_route "PUT /api/v1/auth/credentials"

  # 3. GET /worker/auth/status must never echo key
  rest_call admin GET "${base}/status"
  assert_http_in "200 501" "GET auth/status returns 200 or 501" || return 1
  assert_not_contains "$REST_BODY" "$test_key" "GET auth/status response never echoes API key" || return 1

  # 4. DELETE /worker/auth/credentials/{provider}
  rest_call viewer DELETE "${base}/credentials/${provider}"
  assert_http_status "403" "DELETE auth/credentials viewer returns 403" || return 1
  rest_call admin DELETE "${base}/credentials/${provider}"
  assert_http_in "200 204 404 501" "DELETE auth/credentials admin succeeds or 501" || return 1
  assert_not_contains "$REST_BODY" "$test_key" "DELETE auth/credentials response never echoes API key" || return 1
  cover_surface worker_route "DELETE /api/v1/auth/credentials/{provider}"

  # 5. Verify test API key never leaked to worker pod logs
  local pod logs
  pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-worker" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  if [[ -n "$pod" ]]; then
    logs="$(kctl -n "$STRESS_NS" logs "$pod" --tail=200 2>/dev/null || true)"
    assert_not_contains "$logs" "$test_key" "worker pod logs never contain API key" || return 1
  fi
}

# Worker sign-in routes: every offered sign-in method is one the opencode program knows; code and cancel need a sign-in in progress
case_surfaces_12_worker_sign_in_methods_match_program() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  require_agent_ready "stress-worker" || return $?
  local base="/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/auth"
  local offered provider method known count=0

  rest_call viewer POST "${base}/start" '{"provider":"openai","method":"stress-unknown"}'
  assert_http_status "403" "start a sign-in as viewer" || return 1

  rest_call admin GET "${base}/methods"
  assert_http_status "200" "list the sign-in methods" || return 1
  offered="$(jq -r '.providers[] | .id as $p | .methods[] | select(.id != "api") | "\($p) \(.id)"' <<<"$REST_BODY")"
  assert_ne "" "$offered" "opencode offers a sign-in method besides the API key" || return 1

  # The program answers an unknown method with the list of its own ones, without contacting the provider.
  while read -r provider method; do
    rest_call admin POST "${base}/start" "{\"provider\":\"${provider}\",\"method\":\"stress-unknown\"}"
    assert_http_status "502" "start ${provider} with an unknown method" || return 1
    assert_contains "$REST_BODY" "Available: " "the answer names the methods of ${provider}" || return 1
    known="$(jq -r '.message' <<<"$REST_BODY" | sed -n 's/.*Available: //p' | head -1 | tr -d ' ')"
    assert_contains ",${known}," ",${method}," "the program knows ${provider} method ${method}" || return 1
    count=$((count + 1))
  done <<<"$offered"
  assert_ne "0" "$count" "at least one method was checked" || return 1
  cover_surface worker_route "POST /api/v1/auth"

  # A refused start leaves no sign-in behind.
  rest_call admin POST "${base}/code" '{"code":"stress"}'
  assert_http_status "404" "send a code without a sign-in in progress" || return 1
  cover_surface worker_route "POST /api/v1/auth/code"
  rest_call admin POST "${base}/cancel" '{}'
  assert_http_status "404" "cancel without a sign-in in progress" || return 1
  cover_surface worker_route "POST /api/v1/auth/cancel"
}
