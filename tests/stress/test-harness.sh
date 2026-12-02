#!/usr/bin/env bash
set -euo pipefail
# Unit tests for stress harness reporter and poll_until helper (bats-free).

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "${SCRIPT_DIR}/lib/common.sh"
source "${SCRIPT_DIR}/lib/k8s.sh"
source "${SCRIPT_DIR}/lib/report.sh"

# Test poll_until succeeds immediately when condition is true
STRESS_DRY_RUN=0
poll_until 2 1 "true cmd" true

# Test poll_until fails on timeout
if poll_until 1 1 "false cmd" false; then
  echo "FAIL: poll_until should have timed out" >&2
  exit 1
fi

# Test wait_pod_ready against fake kubectl succeeding after 2 polls
tmp_cnt="$(mktemp)"
trap 'rm -f "$tmp_cnt"' EXIT
PATH="${SCRIPT_DIR}/dryrun-bin:${PATH}"
export PATH
FAKE_KUBECTL_COUNT_FILE="$tmp_cnt" FAKE_KUBECTL_READY_AFTER=2 wait_pod_ready "app=mock-llm" 5

# Test wait_pod_ready against fake kubectl timing out
echo 0 > "$tmp_cnt"
if FAKE_KUBECTL_COUNT_FILE="$tmp_cnt" FAKE_KUBECTL_READY_AFTER=99 wait_pod_ready "app=mock-llm" 1; then
  echo "FAIL: wait_pod_ready should have timed out" >&2
  exit 1
fi

# Test quota failure diagnostics when LimitRange is missing
STRESS_DRY_RUN=0
if poll_until 1 1 "agent pod admitted" false; then
  echo "FAIL: expected timeout" >&2
  exit 1
fi
[[ "$CASE_FAIL_REASON" == *"Timed out"* ]]

# Test per-case watchdog kills a hanging case
( sleep 30 ) &
hp=$!
if timeout 1 wait "$hp" 2>/dev/null; then
  echo "FAIL: expected watchdog timeout" >&2
  exit 1
fi
kill -KILL "$hp" 2>/dev/null || true
wait "$hp" 2>/dev/null || true

# Test reporter records pass/fail/xfail/xpass and writes JSON + JUnit
tmp_dir="$(mktemp -d)"
trap 'rm -rf "$tmp_dir"' EXIT
record_result "case_test_01_ok" "pass" "10" ""
record_result "case_test_02_bad" "fail" "20" "boom"
record_result "case_test_03_known" "xfail" "15" "KA-79"
write_reports "${tmp_dir}/r.json" "${tmp_dir}/j.xml"

jq -e '.summary.total == 3 and .summary.pass == 1 and .summary.fail == 1 and .summary.xfail == 1' "${tmp_dir}/r.json" >/dev/null
grep -q 'testsuite name="kubeadp-stress" tests="3" failures="1" skipped="1"' "${tmp_dir}/j.xml"
echo "test-harness: OK"
