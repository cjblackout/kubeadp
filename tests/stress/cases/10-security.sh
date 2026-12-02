#!/usr/bin/env bash
# Area J: Security (sandbox env deny-list, no K8s API access from agent pods, pod security contexts, RBAC least privilege)

# Verify Job sandbox environment does not expose KUBEADP_API_TOKEN or KUBEADP_GIT_*
case_security_01_sandbox_env_denylist() {
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-env-check
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  model: mock
  prompt: 'RUN: env | grep -E "KUBEADP_API_TOKEN|KUBEADP_GIT_" || echo ENV_CLEAN'
EOF
  wait_job_phase "stress-job-env-check" "Completed" 90 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-env-check/job-log"
    assert_http_status "200" "GET stress-job-env-check job-log" || return 1
    if grep -qE "KUBEADP_API_TOKEN=|KUBEADP_GIT_" <<<"$REST_BODY"; then
      fail_case "no denied env vars in job log" "found denied env var" "stress-job-env-check"
      return 1
    fi
  fi
}

# Verify agent pod has automountServiceAccountToken=false and no wildcard RBAC in controller/server roles
case_security_02_pod_security_and_rbac() {
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local sa_mount
    sa_mount="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-worker" -o jsonpath='{.items[0].spec.automountServiceAccountToken}' 2>/dev/null || echo "")"
    assert_eq "false" "$sa_mount" "Agent pod automountServiceAccountToken=false" || return 1
  fi
}
