#!/usr/bin/env bash
# lint.sh — static rules for the J1 dashboard suite. A violation fails the run.
#
# Enforced (mirrors the task rules):
#  1. syntax: node --check on every .js, bash -n on every .sh
#  2. no '|| true' (swallowed failures)
#  3. no pass-styles: status-code allowlists as success, length/emptiness as
#     success, expect(true), non-strict equality (==) in specs/libs/pages
#  4. no known-defect / skip markers in the current release
#  5. every spec must contain at least one truth comparison from lib/assert
#  6. the stub must keep its fault anchors (lint-matrix + spot check)
#  7. matrix.yaml coverage is hole-free (lint-matrix.js)

set -euo pipefail

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$DIR"

fail=0
note() { printf 'FAIL: %s\n' "$1"; fail=1; }
ok() { printf 'ok: %s\n' "$1"; }

# 1. syntax ---------------------------------------------------------------
while IFS= read -r -d '' f; do
  if node --check "$f" 2>/dev/null; then
    ok "syntax $f"
  else
    note "node --check failed: $f"
  fi
done < <(find . -name '*.js' -not -path './node_modules/*' -print0)

while IFS= read -r -d '' f; do
  if bash -n "$f" 2>/dev/null; then
    ok "syntax $f"
  else
    note "bash -n failed: $f"
  fi
done < <(find . -name '*.sh' -not -path './node_modules/*' -print0)

# 2-4. banned patterns -----------------------------------------------------
# (a) swallowed failures (lint.sh itself mentions the literal, so exclude it)
if grep -rnF '|| true' --include='*.js' --include='*.sh' . \
    --exclude-dir=node_modules --exclude=lint.sh; then
  note "found '|| true' (a swallowed failure)"
fi

# (b) pass-on-status-code allowlists: success decided by a 2xx class
#     (exact 401/404 checks in the page-base allow-list are legitimate)
if grep -rnE 'status(Code)?\s*(===|==)\s*2[0-9]{2}' \
  --include='*.js' tests lib pages 2>/dev/null; then
  note "found a status-code allowlist used as a pass condition"
fi

# (c) length/emptiness used as a PASS condition (expect on length, or
#     toBeGreaterThan(0) / toBeGreaterThanOrEqual(1) / toHaveLength(>0))
if grep -rnE 'toBeGreaterThan\(\s*0\s*\)|toBeGreaterThanOrEqual\(\s*1\s*\)|expect\([^)]*\.(length|size)\b' \
  --include='*.js' tests 2>/dev/null; then
  note "found a non-empty/length check used as a pass condition"
fi

# (d) expect(true) / trivial truth
if grep -rnE 'expect\(\s*(true|1)\s*\)' --include='*.js' tests 2>/dev/null; then
  note "found expect(true)/expect(1) (a vacuous assertion)"
fi

# (e) known-defect / skip markers in the current release
if grep -rniE 'test\.skip|test\.fixme|xdescribe|xtest|xfail|known[-_ ]?defect|FIXME|XXX' \
  --include='*.js' --include='*.yaml' tests matrix.yaml 2>/dev/null; then
  note "found a skip/known-defect marker (not allowed in the current release)"
fi

# (f) non-strict equality in suite code (== / != outside of === / !==)
if grep -rnE '[^=!<>]==[^=]|[^!]!=[^=]' --include='*.js' lib pages tests \
    | grep -vE '===|!==|// ' ; then
  note "found non-strict equality (== / !=) in suite code"
fi

# 5. every spec must make at least one truth comparison --------------------
for f in tests/*.spec.js; do
  if grep -qE 'equal\(|deepEqual\(|includes\(|notIncludes\(|match\(|expectRelativeTime\(' "$f"; then
    ok "truth-comparators $f"
  else
    note "spec without any truth comparison: $f"
  fi
done

# 6. stub fault anchors must still exist -----------------------------------
for anchor in \
  'No jobs found' \
  'No files found' \
  'No items reported.' \
  'Waiting for logs' \
  "'data-testid': 'job-worker-panel'" \
  "'data-testid': 'worker-job-lost-banner'" \
  "'aria-label': 'Tabs'" \
  'Kill Job' \
  'Retry with prompt' \
  'Commit changes' \
  'Delete untracked files' \
  'Send message to job' \
  'Delete Job' \
  'cm-content' \
  'STUB-EMPTY'
do
  if grep -qF "$anchor" stub/server.js; then
    ok "stub anchor: $anchor"
  else
    note "stub/server.js lost a fault anchor: $anchor"
  fi
done

# 7. coverage table ---------------------------------------------------------
node lint-matrix.js || note "matrix.yaml coverage check failed"

if [ "$fail" -ne 0 ]; then
  echo "lint FAILED"
  exit 1
fi
echo "lint OK"
