#!/usr/bin/env bash
# Area A: CRDs (valid minimal/full, defaults, immutability, schema negative matrix, durations)

# Create minimal valid objects for all namespaced CRDs and read KubeadpConfig singleton
case_crds_01_valid_minimal_all_kinds() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  ensure_project "stress-agent-min"
  local manifests
  manifests=$(cat <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata:
  name: stress-tpl-min
  namespace: ${STRESS_NS}
spec:
  workspaceDir: /workspace
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-agent-min
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: stress-agent-min
  teamRef:
    name: default
  workspaceDir: /workspace
  suspend: true
---
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-proj-min
  namespace: ${STRESS_NS}
spec:
  displayName: Stress Minimal
---
apiVersion: kubeadp.io/v1alpha1
kind: Registry
metadata:
  name: stress-reg-min
  namespace: ${STRESS_NS}
spec:
  images:
  - name: default-agent
    image: ghcr.io/cjblackout/kubeadp-agent:latest
---
apiVersion: kubeadp.io/v1alpha1
kind: CronJob
metadata:
  name: stress-cj-min
  namespace: ${STRESS_NS}
spec:
  schedule: "0 0 1 1 *"
  suspend: true
  jobTemplate:
    spec:
      agentRef:
        name: stress-agent-min
      project: stress-agent-min
      description: "hello"
EOF
)
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<<"$manifests" || {
    fail_case "apply minimal CRD objects" "kubectl apply non-zero exit" "kctl apply -f - (5 minimal manifests)"
    return 1
  }
  local obj
  for obj in \
    "agenttemplates.kubeadp.io stress-tpl-min" \
    "agents.kubeadp.io stress-agent-min" \
    "projects.kubeadp.io stress-proj-min" \
    "registries.kubeadp.io stress-reg-min" \
    "cronjobs.kubeadp.io stress-cj-min"; do
    kctl -n "$STRESS_NS" get $obj >/dev/null 2>&1 || {
      fail_case "created object exists ($obj)" "not found after apply" "kctl -n $STRESS_NS get $obj"
      return 1
    }
  done
}

# Verify CRD defaults from charts/kubeadp/crds/*.yaml are applied on Agent and CronJob
case_crds_02_defaults_applied() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  kctl -n "$STRESS_NS" get cronjobs.kubeadp.io stress-cj-min >/dev/null || {
    fail_case "stress-cj-min exists" "not found" "check case_crds_01_valid_minimal_all_kinds"
    return 1
  }
  local want_port want_role want_cp want_mrj
  _crd_default() {
    yq -r ".spec.versions[0].schema.openAPIV3Schema.properties.spec.properties.$2.default // \"-\"" "${REPO_ROOT}/charts/kubeadp/crds/$1"
  }
  want_port="$(_crd_default kubeadp.io_agents.yaml port)"
  want_role="$(_crd_default kubeadp.io_agents.yaml role)"
  want_cp="$(_crd_default kubeadp.io_cronjobs.yaml concurrencyPolicy)"
  want_mrj="$(_crd_default kubeadp.io_cronjobs.yaml maxRetainedJobs)"
  local port role cp mrj
  port="$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-agent-min -o jsonpath='{.spec.port}')"
  role="$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-agent-min -o jsonpath='{.spec.role}')"
  cp="$(kctl -n "$STRESS_NS" get cronjobs.kubeadp.io stress-cj-min -o jsonpath='{.spec.concurrencyPolicy}')"
  mrj="$(kctl -n "$STRESS_NS" get cronjobs.kubeadp.io stress-cj-min -o jsonpath='{.spec.maxRetainedJobs}')"
  [[ "$want_port" != "-" ]] && { assert_eq "$want_port" "$port" "Agent default port" || return 1; }
  [[ "$want_role" != "-" ]] && { assert_eq "$want_role" "$role" "Agent default role" || return 1; }
  [[ "$want_cp" != "-" ]]   && { assert_eq "$want_cp" "$cp" "CronJob default concurrencyPolicy" || return 1; }
  [[ "$want_mrj" != "-" ]]  && { assert_eq "$want_mrj" "$mrj" "CronJob default maxRetainedJobs" || return 1; }
  return 0
}

# Verify immutable fields (Agent.spec.role, Job.spec.attach) cannot be changed
case_crds_03_immutability() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    kctl -n "$STRESS_NS" patch agents.kubeadp.io stress-agent-min --type=merge -p '{"spec":{"role":"orchestrator"}}' || true
    return 0
  fi
  if kubectl -n "$STRESS_NS" patch agents.kubeadp.io stress-agent-min --type=merge -p '{"spec":{"role":"orchestrator"}}' >/dev/null 2>&1; then
    fail_case "rejected immutable role change" "accepted" "kubectl -n $STRESS_NS patch agents.kubeadp.io stress-agent-min --type=merge -p '{\"spec\":{\"role\":\"orchestrator\"}}'"
    return 1
  fi
  return 0
}

# Negative cases for enums, required fields, patterns, and CEL rules from CRD schemas
case_crds_04_schema_negative_matrix() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  kctl -n "$STRESS_NS" get cronjobs.kubeadp.io stress-cj-min >/dev/null || {
    fail_case "stress-cj-min exists" "not found" "check case_crds_01_valid_minimal_all_kinds"
    return 1
  }
  local bad_manifests=(
    '{"apiVersion":"kubeadp.io/v1alpha1","kind":"Agent","metadata":{"name":"stress-bad-role","namespace":"'"$STRESS_NS"'"},"spec":{"workspaceDir":"/workspace","role":"invalid-role"}}'
    '{"apiVersion":"kubeadp.io/v1alpha1","kind":"Job","metadata":{"name":"stress-bad-ref","namespace":"'"$STRESS_NS"'"},"spec":{"description":"hi"}}'
    '{"apiVersion":"kubeadp.io/v1alpha1","kind":"CronJob","metadata":{"name":"stress-bad-cp","namespace":"'"$STRESS_NS"'"},"spec":{"schedule":"* * * * *","concurrencyPolicy":"InvalidPolicy","jobTemplate":{"spec":{"agentRef":{"name":"stress-agent-min"},"description":"hi"}}}}'
    '{"apiVersion":"kubeadp.io/v1alpha1","kind":"Agent","metadata":{"name":"stress-bad-conc","namespace":"'"$STRESS_NS"'"},"spec":{"workspaceDir":"/workspace","maxConcurrentJobs":-1}}'
    '{"apiVersion":"kubeadp.io/v1alpha1","kind":"AgentTemplate","metadata":{"name":"stress-bad-conc-tpl","namespace":"'"$STRESS_NS"'"},"spec":{"workspaceDir":"/workspace","maxConcurrentJobs":-1}}'
  )
  local bad_expected=(
    'Unsupported value'
    'agentRef is required'
    'Unsupported value'
    'maxConcurrentJobs'
    'maxConcurrentJobs'
  )
  local m i
  for i in "${!bad_manifests[@]}"; do
    m="${bad_manifests[$i]}"
    crd_expect_reject "schema negative manifest ${i}" "" "" "$m" "${bad_expected[$i]}" || return 1
  done
  return 0
}

# Invalid metav1.Duration ("forever") rejected; controller still reconciles other Jobs
case_crds_05_invalid_duration() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  kctl -n "$STRESS_NS" get cronjobs.kubeadp.io stress-cj-min >/dev/null || {
    fail_case "stress-cj-min exists" "not found" "check case_crds_01_valid_minimal_all_kinds"
    return 1
  }
  if kubectl -n "$STRESS_NS" apply -f - >/dev/null 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-bad-duration
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-agent-min
  project: stress-agent-min
  description: "test"
  timeout: "forever"
EOF
  then
    cleanup_init
    trap cleanup_run RETURN
    cleanup_k8s jobs.kubeadp.io stress-bad-duration "$STRESS_NS"
    cleanup_k8s jobs.kubeadp.io stress-after-bad-dur "$STRESS_NS"
    # Buggy build accepted it: verify whether controller still reconciles a normal Job within 30s
    kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF2
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-after-bad-dur
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-agent-min
  project: stress-agent-min
  description: "canary"
EOF2
    poll_until 30 2 "canary job gets status after bad duration" \
      _check_job_phase "stress-after-bad-dur" "Completed" || {
        fail_case "rejected invalid duration 'forever' and healthy controller" "accepted and broke controller" "apply Job with spec.timeout: forever"
        return 1
      }
    fail_case "rejected invalid duration 'forever'" "accepted" "apply Job with spec.timeout: forever"
    return 1
  fi
  return 0
}

# spec.quota.provider alone accepted, empty workspaceDir rejected
case_crds_06_quota_provider_and_empty_workspacedir() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  kctl -n "$STRESS_NS" get cronjobs.kubeadp.io stress-cj-min >/dev/null || {
    fail_case "stress-cj-min exists" "not found" "check case_crds_01_valid_minimal_all_kinds"
    return 1
  }
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io stress-quota-prov-only "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io stress-empty-ws "$STRESS_NS"
  ensure_project "stress-quota-prov-only"
  if ! kubectl -n "$STRESS_NS" apply -f - >/dev/null 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-quota-prov-only
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: stress-quota-prov-only
  teamRef:
    name: default
  workspaceDir: /workspace
  suspend: true
  quota:
    provider:
      enforcement: Audit
EOF
  then
    fail_case "accepted spec.quota.provider alone" "rejected" "apply Agent with spec.quota.provider.enforcement=Audit"
    return 1
  fi

  crd_expect_reject "empty workspaceDir" "-n ${STRESS_NS}" "" "
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-empty-ws
  namespace: ${STRESS_NS}
spec:
  teamRef:
    name: default
  workspaceDir: \"\"
  suspend: true
" "workspaceDir" || return 1
  return 0
}

# Uses shared crd_expect_reject from tests/lib/crd.sh and cleanup_* from tests/lib/cleanup.sh.

# Negative CRD validation for A2APolicy (enum, required, CEL from/to)
case_crds_07_a2apolicy_negative() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local ns_args="-n ${STRESS_NS}"

  crd_expect_reject "A2APolicy invalid effect enum" "$ns_args" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: A2APolicy
metadata:
  name: stress-neg-a2a-effect
  namespace: ${STRESS_NS}
spec:
  rules:
    - name: r1
      effect: Permit
      actions: [send]
" "Unsupported value" || return 1

  crd_expect_reject "A2APolicy invalid action enum" "$ns_args" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: A2APolicy
metadata:
  name: stress-neg-a2a-action
  namespace: ${STRESS_NS}
spec:
  rules:
    - name: r1
      effect: Allow
      actions: [bogus-action]
" "Unsupported value" || return 1

  crd_expect_reject "A2APolicy empty from selector CEL" "$ns_args" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: A2APolicy
metadata:
  name: stress-neg-a2a-from
  namespace: ${STRESS_NS}
spec:
  rules:
    - name: r1
      effect: Allow
      from: {}
" "an A2A principal selector must match on at least one field" || return 1

  crd_expect_reject "A2APolicy missing required rules" "$ns_args" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: A2APolicy
metadata:
  name: stress-neg-a2a-req
  namespace: ${STRESS_NS}
spec: {}
" "Required value" || return 1
}

# Negative CRD validation for KubeadpConfig (all --dry-run=server so cluster singleton is untouched)
case_crds_08_kubeadpconfig_negative() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi

  crd_expect_reject "KubeadpConfig non-cluster name CEL" "" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: not-cluster
spec: {}
" "KubeadpConfig must be named 'cluster'" || return 1

  crd_expect_reject "KubeadpConfig invalid imagePullPolicy enum" "" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: cluster
spec:
  systemImage:
    imagePullPolicy: Sometimes
" "Unsupported value" || return 1

  crd_expect_reject "KubeadpConfig openTelemetry enabled without endpoint CEL" "" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: cluster
spec:
  observability:
    openTelemetry:
      enabled: true
" "endpoint is required when enabled is true" || return 1

  crd_expect_reject "KubeadpConfig sandbox roPaths traversal CEL" "" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: cluster
spec:
  workerDefaults:
    sandbox:
      roPaths:
        - ../etc
" "roPaths entries must be absolute paths without .." || return 1
}

# Negative CRD validation for Registry and Team (enum, required)
case_crds_09_registry_and_team_negative() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local ns_args="-n ${STRESS_NS}"

  crd_expect_reject "Registry invalid plugin target enum" "$ns_args" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: Registry
metadata:
  name: stress-neg-reg-target
  namespace: ${STRESS_NS}
spec:
  plugins:
    - name: p1
      plugin:
        name: pkg
        target: invalid-target
" "Unsupported value" || return 1

  crd_expect_reject "Registry missing required images[].image" "$ns_args" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: Registry
metadata:
  name: stress-neg-reg-img
  namespace: ${STRESS_NS}
spec:
  images:
    - name: img1
" "Required value" || return 1
}

# Negative CRD validation for Project and AgentSession (enum, CEL, immutability)
case_crds_10_project_and_agentsession_negative() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local ns_args="-n ${STRESS_NS}"

  crd_expect_reject "Project Git context without git/mountPath CEL" "$ns_args" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-neg-proj-git
  namespace: ${STRESS_NS}
spec:
  contexts:
    - type: Git
" "mountPath is required for Git context type" || return 1

  crd_expect_reject "Project invalid context type enum" "$ns_args" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-neg-proj-type
  namespace: ${STRESS_NS}
spec:
  contexts:
    - type: BogusType
" "Unsupported value" || return 1

  crd_expect_reject "Project credential env without secretRef.key CEL" "$ns_args" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: stress-neg-proj-cred
  namespace: ${STRESS_NS}
spec:
  credentials:
    - name: c1
      env: MY_SECRET
      secretRef:
        name: some-secret
" "env can only be set when secretRef.key is specified" || return 1

  crd_expect_reject "AgentSession 8-hex-char name CEL" "$ns_args" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: deadbeef
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  project: stress-orch
" "session names must not look like a job id (8 hex characters)" || return 1

  crd_expect_reject "AgentSession sandbox=false with grants CEL" "$ns_args" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: stress-neg-sess-grants
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  project: stress-orch
  sandbox: false
  grants:
    roPaths:
      - /opt/data
" "grants require sandbox=true" || return 1

  crd_expect_reject "AgentSession grants /proc path CEL" "$ns_args" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: stress-neg-sess-proc
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  project: stress-orch
  grants:
    roPaths:
      - /proc/self
" "paths must be absolute and must not be /, /proc, /dev or contain .." || return 1

  # Immutable spec.agentRef test on a live AgentSession object (cleaned up via shared cleanup stack)
  local immut_name="stress-immut-sess-$$"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agentsessions.kubeadp.io "$immut_name" "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${immut_name}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  project: stress-orch
EOF
  crd_expect_reject "AgentSession immutable spec.agentRef" "$ns_args" "" "
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${immut_name}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: other-orch
  project: other-orch
" "agentRef is immutable" || return 1
}

# Negative CRD validation: spec.config and spec.configRef are mutually exclusive on Agent and AgentTemplate
case_crds_11_config_and_configref_mutually_exclusive() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local ns_args="-n ${STRESS_NS}"

  crd_expect_reject "Agent both config and configRef CEL" "$ns_args" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-neg-agent-config-xor
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: stress-worker
  teamRef:
    name: default
  workspaceDir: /workspace
  suspend: true
  config:
    model: mock/mock-model
  configRef:
    configMapRef:
      name: some-config
" "spec.config and spec.configRef are mutually exclusive" || return 1

  crd_expect_reject "AgentTemplate both config and configRef CEL" "$ns_args" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata:
  name: stress-neg-tpl-config-xor
  namespace: ${STRESS_NS}
spec:
  workspaceDir: /workspace
  config:
    model: mock/mock-model
  configRef:
    configMapRef:
      name: some-config
" "spec.config and spec.configRef are mutually exclusive" || return 1
}

# Negative CRD validation: adding/removing Job.spec.agentRef or spec.attach on an existing Job is refused
case_crds_12_job_agentref_attach_transition() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local ns_args="-n ${STRESS_NS}"
  local job_name="stress-trans-$$"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io "$job_name" "$STRESS_NS"

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job_name}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  description: "transition test"
EOF

  crd_expect_reject "Job attach cannot be added on existing job" "$ns_args" "" "
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job_name}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  attach:
    jobId: some-worker-job
  description: "transition test"
" "attach cannot be added or removed on an existing job" || return 1

  crd_expect_reject "Job agentRef cannot be removed on existing job" "$ns_args" "" "
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job_name}
  namespace: ${STRESS_NS}
spec:
  project: stress-worker
  description: "transition test"
" "agentRef cannot be added or removed on an existing job" || return 1
}

# Quota minRemainingPercent: explicit 0 accepted, out-of-range values rejected
case_crds_13_quota_min_remaining_percent() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local ns_args="-n ${STRESS_NS}"

  crd_expect_reject "Agent minRemainingPercent above 100" "$ns_args" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-neg-quota-min-hi
  namespace: ${STRESS_NS}
spec:
  teamRef:
    name: default
  workspaceDir: /workspace
  suspend: true
  quota:
    provider:
      windows:
        fiveHour:
          minRemainingPercent: 150
" "minRemainingPercent" || return 1

  crd_expect_reject "Agent minRemainingPercent below 0" "$ns_args" "--dry-run=server" "
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-neg-quota-min-lo
  namespace: ${STRESS_NS}
spec:
  teamRef:
    name: default
  workspaceDir: /workspace
  suspend: true
  quota:
    provider:
      windows:
        weekly:
          minRemainingPercent: -5
" "minRemainingPercent" || return 1

  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io stress-quota-min-zero "$STRESS_NS"
  ensure_project "stress-quota-min-zero"
  if ! kubectl -n "$STRESS_NS" apply -f - >/dev/null 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-quota-min-zero
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: stress-quota-min-zero
  teamRef:
    name: default
  workspaceDir: /workspace
  suspend: true
  quota:
    provider:
      windows:
        fiveHour:
          minRemainingPercent: 0
EOF
  then
    fail_case "accepted explicit minRemainingPercent 0" "rejected" "apply Agent with quota.provider.windows.fiveHour.minRemainingPercent=0"
    return 1
  fi
}

# Removed Team fields (spec.suspend, spec.defaults [projects and quota], spec.a2a.maxMessageBytes,
# spec.a2a.rateLimit) are silently dropped by the structural schema.
case_crds_11_team_defaults_pruned() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s teams.kubeadp.io stress-team-defaults-prune "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Team
metadata:
  name: stress-team-defaults-prune
  namespace: ${STRESS_NS}
spec:
  displayName: Pruned Defaults Team
  suspend: true
  a2a:
    enabled: true
    maxMessageBytes: 1048576
    rateLimit:
      requestsPerMinute: 60
      burst: 10
  defaults:
    projects:
    - demo
    quota:
      fiveHour:
        minRemainingPercent: 20
        reservePercent: 5
EOF
  local name
  name="$(kctl -n "$STRESS_NS" get teams.kubeadp.io stress-team-defaults-prune -o jsonpath='{.metadata.name}' 2>/dev/null || echo "")"
  assert_eq "stress-team-defaults-prune" "$name" "Team with removed fields accepted" || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    assert_eq "true" \
      "$(kctl -n "$STRESS_NS" get teams.kubeadp.io stress-team-defaults-prune -o 'jsonpath={.spec.a2a.enabled}' 2>/dev/null || true)" \
      "a2a.enabled retained" || return 1
    assert_eq "" \
      "$(kctl -n "$STRESS_NS" get teams.kubeadp.io stress-team-defaults-prune -o 'jsonpath={.spec.suspend}' 2>/dev/null || true)" \
      "spec.suspend pruned" || return 1
    assert_eq "" \
      "$(kctl -n "$STRESS_NS" get teams.kubeadp.io stress-team-defaults-prune -o 'jsonpath={.spec.a2a.maxMessageBytes}' 2>/dev/null || true)" \
      "a2a.maxMessageBytes pruned" || return 1
    assert_eq "" \
      "$(kctl -n "$STRESS_NS" get teams.kubeadp.io stress-team-defaults-prune -o 'jsonpath={.spec.a2a.rateLimit}' 2>/dev/null || true)" \
      "a2a.rateLimit pruned" || return 1
    assert_eq "" \
      "$(kctl -n "$STRESS_NS" get teams.kubeadp.io stress-team-defaults-prune -o 'jsonpath={.spec.defaults}' 2>/dev/null || true)" \
      "spec.defaults pruned" || return 1
  fi
}

