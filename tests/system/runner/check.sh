#!/usr/bin/env bash
# check.sh <case prefix>...: what a new or changed journey has to pass before it is delivered:
# the lint rules and the self-proof (each case fails against an empty product). Whether a case
# works is shown by its run on the test cluster only.
set -uo pipefail
cd "$(dirname "$0")/../../.." || exit 2
[ $# -gt 0 ] || { echo "usage: check.sh <case prefix>..." >&2; exit 2; }
only=(); for c in "$@"; do only+=(--only "$c-"); done
out=$(mktemp -d); trap 'rm -rf "${out:?}"' EXIT
rc=0
step() { local n=$1; shift; if "$@" > "$out/log" 2>&1; then echo "CHECK $n PASS"; else echo "CHECK $n FAIL"; grep -E "R[0-9]-|\\[(FAIL|ERROR|PASS)" "$out/log" | head -20; rc=1; fi; }
step lint python3 tests/system/runner/lint.py "$@"
step rules python3 -m unittest discover -s tests/system/runner -p 'test_*.py'
step self-proof python3 tests/system/runner/run.py --self-proof --no-plan --report-dir "$out/proof" "${only[@]}"
exit $rc
