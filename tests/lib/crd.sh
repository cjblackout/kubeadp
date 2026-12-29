#!/usr/bin/env bash
# Shared CRD validation assertion helpers for kubeadp bash test cases.

# crd_expect_reject <description> <ns_args> <extra_args> <manifest> [expected_text]
# Expects `kubectl apply` to be rejected. With expected_text, the rejection
# output must also contain it (a rejection for any other reason fails the case).
crd_expect_reject() {
  local desc="$1" ns_args="$2" extra_args="$3" manifest="$4" expected="${5:-}"
  local out rc=0
  # shellcheck disable=SC2086
  out="$(kubectl $ns_args apply $extra_args -f - 2>&1 <<< "$manifest")" || rc=$?
  if [[ "$rc" -eq 0 ]]; then
    if declare -F fail_case >/dev/null 2>&1; then
      fail_case "CRD rejected: ${desc}" "accepted" "$desc"
    else
      echo "FAIL: CRD rejected: ${desc} (got: accepted)" >&2
    fi
    return 1
  fi
  if [[ -n "$expected" ]] && ! grep -qF -- "$expected" <<< "$out"; then
    if declare -F fail_case >/dev/null 2>&1; then
      fail_case "CRD rejected for ${desc} (${expected})" "rejected for another reason: ${out}" "$desc"
    else
      echo "FAIL: CRD rejected for ${desc} (${expected}); got: ${out}" >&2
    fi
    return 1
  fi
  return 0
}
