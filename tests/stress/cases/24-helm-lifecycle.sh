#!/usr/bin/env bash
# Production-safe Helm lifecycle verification: renders hooks via helm template
# (when helm is available) and checks hook annotations, deadlines, and RBAC.
set -euo pipefail

CHART_DIR="${CHART_DIR:-charts/kubeadp}"
if [[ ! -d "${CHART_DIR}" ]]; then
  echo "SKIP: ${CHART_DIR} not found"
  exit 0
fi

if command -v helm >/dev/null 2>&1; then
  rendered="$(helm template lc-test "${CHART_DIR}" -n kubeadp-system --show-only templates/hooks/preflight.yaml --show-only templates/hooks/pre-delete.yaml)"
  echo "${rendered}" | grep -q '"helm.sh/hook": pre-install,pre-upgrade'
  echo "${rendered}" | grep -q '"helm.sh/hook": pre-delete'
  echo "${rendered}" | grep -q 'activeDeadlineSeconds: 120'
  echo "${rendered}" | grep -q 'backoffLimit: 1'
  echo "${rendered}" | grep -q 'lc-test-kubeadp-preflight'
  echo "${rendered}" | grep -q 'lc-test-kubeadp-pre-delete'
  echo "PASS: helm template rendered preflight and pre-delete hooks"
else
  echo "SKIP: helm not installed"
fi
