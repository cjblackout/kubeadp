#!/usr/bin/env bash
# Shared LIFO cleanup stack for kubeadp bash test cases.
# Usage inside a case function:
#   cleanup_init
#   trap cleanup_run RETURN
#   cleanup_k8s agents.kubeadp.io my-agent "$STRESS_NS"

_KUBEADP_CLEANUP_STACK=()

cleanup_init() {
  _KUBEADP_CLEANUP_STACK=()
}

cleanup_register() {
  _KUBEADP_CLEANUP_STACK+=("$1")
}

cleanup_k8s() {
  local resource="$1" name="$2" ns="${3:-${STRESS_NS:-}}"
  if [[ -n "$ns" ]]; then
    cleanup_register "kubectl -n '${ns}' delete '${resource}' '${name}' --ignore-not-found >/dev/null 2>&1 || true"
  else
    cleanup_register "kubectl delete '${resource}' '${name}' --ignore-not-found >/dev/null 2>&1 || true"
  fi
}

cleanup_run() {
  local i
  for (( i=${#_KUBEADP_CLEANUP_STACK[@]}-1; i>=0; i-- )); do
    eval "${_KUBEADP_CLEANUP_STACK[$i]}" || true
  done
  _KUBEADP_CLEANUP_STACK=()
}
