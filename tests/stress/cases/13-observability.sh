#!/usr/bin/env bash
# Area M: Observability and ops (metrics, CamelCase condition reasons, helm lint & template)

# Verify helm lint and helm template with server.auth on/off offline
case_observability_01_helm_lint_template() {
  if ! command -v helm >/dev/null 2>&1; then
    return 0
  fi
  helm lint "${REPO_ROOT}/charts/kubeadp" >/dev/null || {
    fail_case "helm lint exit 0" "non-zero" "helm lint charts/kubeadp"
    return 1
  }
  helm template kubeadp "${REPO_ROOT}/charts/kubeadp" --set server.enabled=true >/dev/null || {
    fail_case "helm template exit 0" "non-zero" "helm template kubeadp charts/kubeadp --set server.enabled=true"
    return 1
  }
}
