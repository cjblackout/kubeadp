#!/usr/bin/env bash
# Shared CRD validation assertion helpers for kubeadp bash test cases.

# crd_expect_reject <description> <ns_args> <extra_args> <manifest>
crd_expect_reject() {
  local desc="$1" ns_args="$2" extra_args="$3" manifest="$4"
  # shellcheck disable=SC2086
  if kubectl $ns_args apply $extra_args -f - >/dev/null 2>&1 <<< "$manifest"; then
    if declare -F fail_case >/dev/null 2>&1; then
      fail_case "CRD rejected: ${desc}" "accepted" "$desc"
    else
      echo "FAIL: CRD rejected: ${desc} (got: accepted)" >&2
    fi
    return 1
  fi
  return 0
}
