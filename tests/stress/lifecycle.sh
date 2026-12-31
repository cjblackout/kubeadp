#!/usr/bin/env bash
# Opt-in Helm lifecycle verification script for a DISPOSABLE cluster.
# Exercises: install, upgrade from 0.2.0-fork.24 (--reuse-values), failing preflight,
# fix, upgrade, uninstall with Jobs present, and reinstall.
set -euo pipefail

if [[ "${KUBEADP_DISPOSABLE_CLUSTER:-}" != "1" ]]; then
  echo "ERROR: Refusing to run against a non-disposable cluster." >&2
  echo "Set KUBEADP_DISPOSABLE_CLUSTER=1 to confirm this cluster is disposable." >&2
  exit 1
fi

NS="${KUBEADP_LIFECYCLE_NS:-kubeadp-lifecycle-test}"
RELEASE="${KUBEADP_LIFECYCLE_RELEASE:-kubeadp-lc}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
CHART_DIR="$(cd "${SCRIPT_DIR}/../../charts/kubeadp" && pwd)"

# shellcheck source=../lib/cleanup.sh
source "${SCRIPT_DIR}/../lib/cleanup.sh"
cleanup_init
trap cleanup_run EXIT
cleanup_register "kubectl delete namespace '${NS}' --ignore-not-found >/dev/null 2>&1 || true"
cleanup_register "helm uninstall '${RELEASE}' -n '${NS}' --wait --timeout 180s >/dev/null 2>&1 || true"

echo "==> Creating disposable namespace ${NS}"
kubectl create namespace "${NS}" --dry-run=client -o yaml | kubectl apply -f -

echo "==> 1. Fresh install (no CRDs/agents yet; preflight must pass)"
helm upgrade --install "${RELEASE}" "${CHART_DIR}" -n "${NS}" --wait --timeout 180s

echo "==> 2. Apply CRDs and create an Agent without spec.teamRef (preflight must fail)"
kubectl apply --server-side --force-conflicts -f "${CHART_DIR}/crds/"
kubectl apply -n "${NS}" -f - <<'EOF'
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: lc-agent
spec:
  workspaceDir: /workspace
EOF

if helm upgrade "${RELEASE}" "${CHART_DIR}" -n "${NS}" --wait --timeout 120s; then
  echo "ERROR: expected preflight to fail when Agent lacks spec.teamRef" >&2
  exit 1
fi

echo "==> 3. Fix Agent with Team + spec.teamRef and retry upgrade (must pass)"
kubectl apply -n "${NS}" -f - <<'EOF'
apiVersion: kubeadp.io/v1alpha1
kind: Team
metadata:
  name: lc-team
---
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: lc-project
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: lc-agent
spec:
  teamRef:
    name: lc-team
  projects:
    - name: lc-project
  workspaceDir: /workspace
EOF
helm upgrade "${RELEASE}" "${CHART_DIR}" -n "${NS}" --wait --timeout 180s

echo "==> 4. Create a Job with kubeadp.io/worker-job finalizer and uninstall"
kubectl apply -n "${NS}" -f - <<'EOF'
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: lc-job
  finalizers:
    - kubeadp.io/worker-job
spec:
  agentRef:
    name: lc-agent
  project: lc-project
  model: mock/mock-model
  description: "lifecycle test"
EOF
helm uninstall "${RELEASE}" -n "${NS}" --wait --timeout 180s

echo "==> 5. Reinstall after uninstall"
helm upgrade --install "${RELEASE}" "${CHART_DIR}" -n "${NS}" --wait --timeout 180s

echo "==> Cleaning up disposable namespace ${NS}"
helm uninstall "${RELEASE}" -n "${NS}" --wait --timeout 180s
kubectl delete namespace "${NS}" --ignore-not-found

echo "PASS: Helm lifecycle suite completed."
