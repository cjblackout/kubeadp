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
#  6. the stub must keep its fault anchors (spot check)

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
  --include='*.js' --include='*.yaml' tests 2>/dev/null; then
  note "found a skip/known-defect marker (not allowed in the current release)"
fi

# (f) non-strict equality in suite code (== / != outside of === / !==)
if grep -rnE '[^=!<>]==[^=]|[^!]!=[^=]' --include='*.js' lib pages tests \
    | grep -vE '===|!==|// ' ; then
  note "found non-strict equality (== / !=) in suite code"
fi

# 4b. a test asks only for fixtures that exist ------------------------------
if ! node - <<'JS'
const fs = require('fs');
const known = new Set(['page', 'context', 'browser', 'request', 'browserName']);
for (const m of fs.readFileSync('tests/fixtures.js', 'utf8').matchAll(/^  (\w+): (?:async|\[)/gm)) known.add(m[1]);
let bad = 0;
for (const f of fs.readdirSync('tests').filter((n) => n.endsWith('.spec.js'))) {
  const text = fs.readFileSync(`tests/${f}`, 'utf8');
  for (const m of text.matchAll(/^\s*test(?:\.\w+)?\([^]*?async \(\{([^}]*)\}/gm)) {
    for (const name of m[1].split(',').map((n) => n.split(':')[0].trim()).filter(Boolean)) {
      if (!known.has(name)) { console.log(`${f}: unknown fixture ${name}`); bad = 1; }
    }
  }
}
process.exit(bad);
JS
then
  note "a test asks for a fixture that does not exist"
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

# 6b. the SPA <script> the stub actually serves must parse -------------------
# A regex literal like /^\/sessions\/.../ written inside the SPA_HTML template
# literal loses its backslashes at serve time (\/ is a template escape), which
# ships a <script> that fails to parse and DIEs every case in setup. The served
# output is what matters, so start the stub, fetch /, extract the <script> body
# and node --check it. (Extracting the raw source would miss this: node --check
# of the file passes, the served text does not.)
stub_port=$((19000 + RANDOM % 500))
stub_pid=''
serve_log="${TMPDIR:-/tmp}/stub-lint-$$.log"
served_script="${TMPDIR:-/tmp}/stub-lint-$$.js"
cleanup_stub() {
  if [ -n "$stub_pid" ]; then
    kill "$stub_pid" 2>/dev/null || true
  fi
  rm -f "$serve_log" "$served_script"
}
trap cleanup_stub EXIT INT TERM
STUB_PORT="$stub_port" STUB_HOST=127.0.0.1 node stub/server.js >"$serve_log" 2>&1 &
stub_pid=$!
up=0
for _ in $(seq 1 40); do
  if node -e "require('http').get('http://127.0.0.1:$stub_port/healthz',function(r){process.exit(r.statusCode===200?0:1)}).on('error',function(){process.exit(1)})" 2>/dev/null; then
    up=1
    break
  fi
  sleep 0.25
done
if [ "$up" -ne 1 ]; then
  note "stub did not become ready for the served-<script> lint (see $serve_log)"
else
  if node -e "
    var http = require('http');
    var fs = require('fs');
    http.get('http://127.0.0.1:$stub_port/', function (res) {
      var d = '';
      res.on('data', function (c) { d += c; });
      res.on('end', function () {
        var m = d.match(/<script>([\s\S]*?)<\/script>/);
        if (!m) process.exit(3);
        fs.writeFileSync(process.argv[1], m[1]);
        process.exit(0);
      });
    }).on('error', function () { process.exit(2); });
  " "$served_script"; then
    if node --check "$served_script" 2>/dev/null; then
      ok "served SPA <script> parses"
    else
      note "stub serves a <script> that fails node --check (template-escape bug?)"
    fi
  else
    note "could not fetch the stub page for the served-<script> lint"
  fi
fi
kill "$stub_pid" 2>/dev/null || true
stub_pid=''
trap - EXIT INT TERM

if [ "$fail" -ne 0 ]; then
  echo "lint FAILED"
  exit 1
fi
echo "lint OK"
