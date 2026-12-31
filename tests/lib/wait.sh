#!/usr/bin/env bash
# Shared bounded polling helper for kubeadp bash test cases.
# Replaces fixed sleeps with deadline-bounded polling.

# wait_until <timeout_seconds> <interval_seconds> <description> <cmd...>
wait_until() {
  local timeout="$1" interval="$2" desc="$3"
  shift 3
  local deadline=$(( $(date +%s) + timeout ))
  while true; do
    if "$@"; then
      return 0
    fi
    if (( $(date +%s) >= deadline )); then
      echo "TIMEOUT (${timeout}s): ${desc}" >&2
      return 1
    fi
    sleep "$interval"
  done
}
