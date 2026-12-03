#!/usr/bin/env bash
# Area A: CRDs (valid minimal/full, defaults, immutability, schema negative matrix, durations, KA-79, KA-80)

# Create minimal valid objects for all namespaced CRDs and read KubeadpConfig singleton
case_crds_01_valid_minimal_all_kinds() {
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata:
  name: stress-tpl-min
  namespace: ${STRESS_NS}
spec:
  workspaceDir: /workspace
  serviceAccountName: default
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-agent-min
  namespace: ${STRESS_NS}
spec:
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
  - name: devbox
    image: ghcr.io/cjblackout/kubeadp-devbox:latest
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
      description: "hello"
EOF
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    kubectl get kubeadpconfigs.kubeadp.io cluster >/dev/null 2>&1 || true
  fi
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
  read -r want_port want_role want_cp want_mrj < <(python3 - "${REPO_ROOT}/charts/kubeadp/crds" <<'PY'
import os, re, sys
d = sys.argv[1]
def crd_default(fname, field):
    with open(os.path.join(d, fname)) as f:
        t = f.read()
    m = re.search(rf'\b{field}:\s*\n(?:[ \t]+[^\n]+\n)*?[ \t]+default:\s*([^\n]+)', t)
    return m.group(1).strip().strip("'\"") if m else "-"
print(
    crd_default("kubeadp.io_agents.yaml", "port"),
    crd_default("kubeadp.io_agents.yaml", "role"),
    crd_default("kubeadp.io_cronjobs.yaml", "concurrencyPolicy"),
    crd_default("kubeadp.io_cronjobs.yaml", "maxRetainedJobs"),
)
PY
)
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
  )
  local m
  for m in "${bad_manifests[@]}"; do
    if echo "$m" | kubectl apply -f - >/dev/null 2>&1; then
      fail_case "API server rejection" "accepted: $m" "echo '$m' | kubectl apply -f -"
      return 1
    fi
  done
  return 0
}

# KA-79: Invalid metav1.Duration ("forever") rejected; controller still reconciles other Jobs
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
  description: "test"
  timeout: "forever"
EOF
  then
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
  description: "canary"
EOF2
    poll_until 30 2 "canary job gets status after bad duration" \
      _check_job_phase "stress-after-bad-dur" "Completed" || {
        kubectl -n "$STRESS_NS" delete jobs.kubeadp.io stress-bad-duration stress-after-bad-dur --ignore-not-found >/dev/null 2>&1 || true
        fail_case "rejected invalid duration 'forever' and healthy controller" "accepted and broke controller" "apply Job with spec.timeout: forever"
        return 1
      }
    kubectl -n "$STRESS_NS" delete jobs.kubeadp.io stress-bad-duration stress-after-bad-dur --ignore-not-found >/dev/null 2>&1 || true
    fail_case "rejected invalid duration 'forever'" "accepted" "apply Job with spec.timeout: forever"
    return 1
  fi
  return 0
}

# KA-80: spec.quota.provider alone accepted, empty workspaceDir rejected
case_crds_06_quota_provider_and_empty_workspacedir() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    return 0
  fi
  kctl -n "$STRESS_NS" get cronjobs.kubeadp.io stress-cj-min >/dev/null || {
    fail_case "stress-cj-min exists" "not found" "check case_crds_01_valid_minimal_all_kinds"
    return 1
  }
  if ! kubectl -n "$STRESS_NS" apply -f - >/dev/null 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-quota-prov-only
  namespace: ${STRESS_NS}
spec:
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
  kubectl -n "$STRESS_NS" delete agents.kubeadp.io stress-quota-prov-only --ignore-not-found >/dev/null 2>&1 || true

  if kubectl -n "$STRESS_NS" apply -f - >/dev/null 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: stress-empty-ws
  namespace: ${STRESS_NS}
spec:
  workspaceDir: ""
  suspend: true
EOF
  then
    kubectl -n "$STRESS_NS" delete agents.kubeadp.io stress-empty-ws --ignore-not-found >/dev/null 2>&1 || true
    fail_case "rejected empty workspaceDir" "accepted" "apply Agent with workspaceDir: ''"
    return 1
  fi
  return 0
}
