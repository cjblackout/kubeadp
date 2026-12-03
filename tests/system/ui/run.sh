#!/usr/bin/env bash
# run.sh — runner for the J1 dashboard suite.
#
# Modes:
#   ./run.sh --self-proof
#       Starts stub/server.js (the fault target) on a local port, points the
#       suite at it, and runs a single project. The proof passes ONLY if
#       every test fails against the stub: zero passes, zero skips, at least
#       one test actually ran. If any test passes, self-proof fails.
#
#   ./run.sh            (real mode)
#       Requires BASE_URL, TOKEN, KUBADP_SERVER_URL, FIXTURE_FILE. Runs the
#       suite against the real server. If J1_RESTORE_CMD is set, all four
#       projects (desktop/mobile x light/dark) run, with the restore hook
#       re-establishing the J1 fixture before each project. If it is unset,
#       only the desktop-light project runs (the actions spec kills j1-job,
#       which other projects would need) and the restore spec enforces
#       RUN_SINGLE_PROJECT=1.
#
#   --cluster
#       For the in-cluster Job: defaults BASE_URL to KUBADP_SERVER_URL
#       (browser and server share the cluster network) and FIXTURE_FILE to
#       /work/fixture/j1.json.

set -euo pipefail

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$DIR"

SELF_PROOF=0
CLUSTER=0
for arg in "$@"; do
  case "$arg" in
    --self-proof) SELF_PROOF=1 ;;
    --cluster) CLUSTER=1 ;;
    -h|--help)
      sed -n '2,20p' "$0"
      exit 0
      ;;
    *)
      echo "unknown flag: $arg" >&2
      exit 2
      ;;
  esac
done

# node >= 18 for the fetch-based REST client
NODE_MAJOR="$(node -p 'process.versions.node.split(".")[0]')"
if [ "$NODE_MAJOR" -lt 18 ]; then
  echo "node >= 18 required (found $(node -p 'process.versions.node'))" >&2
  exit 2
fi

# 1. lint always runs first; a lint failure never runs the tests
bash lint.sh

# 2. dependencies
if [ ! -d node_modules/@playwright/test ]; then
  echo "installing test dependencies (npm ci)..."
  npm ci --no-audit --no-fund
fi
if [ ! -x node_modules/.bin/playwright ]; then
  echo "playwright binary missing after npm ci" >&2
  exit 2
fi

# in-cluster: derive browser-facing URL + fixture path
if [ "$CLUSTER" -eq 1 ]; then
  : "${KUBADP_SERVER_URL:?--cluster requires KUBADP_SERVER_URL}"
  : "${FIXTURE_FILE:=/work/fixture/j1.json}"
  export FIXTURE_FILE
  : "${BASE_URL:=$KUBADP_SERVER_URL}"
  export BASE_URL
fi

STUB_PID=""
cleanup() {
  # a dying stub must not mask the suite's own exit code
  set +e
  if [ -n "$STUB_PID" ]; then
    kill "$STUB_PID" 2>/dev/null
    wait "$STUB_PID" 2>/dev/null
  fi
}
trap cleanup EXIT

if [ "$SELF_PROOF" -eq 1 ]; then
  # ---- self-proof: every test must FAIL against the stub -------------------
  mkdir -p "$DIR/test-results"
  PORT="$(node -e 'const n=require("net");const s=n.createServer();s.listen(0,"127.0.0.1",()=>{console.log(s.address().port);s.close();})')"
  STUB_PID="$(
    STUB_PORT="$PORT" nohup node stub/server.js >"$DIR/test-results/stub.log" 2>&1 &
    echo $!
  )"

  # readiness via node fetch (no curl dependency)
  ready=0
  for _ in $(seq 1 30); do
    if node -e "fetch('http://127.0.0.1:$PORT/healthz').then(r=>process.exit(r.ok?0:1)).catch(()=>process.exit(1))"; then
      ready=1
      break
    fi
    sleep 0.5
  done
  if [ "$ready" -ne 1 ]; then
    echo "stub did not become ready on port $PORT" >&2
    exit 2
  fi

  export BASE_URL="http://127.0.0.1:$PORT"
  export KUBADP_SERVER_URL="http://127.0.0.1:$PORT"
  export SELF_PROOF=1
  export TOKEN="stub-token"
  export TEST_NAMESPACE="kubeadp-ui-test"
  unset FIXTURE_FILE J1_RESTORE_CMD RUN_SINGLE_PROJECT 2>/dev/null

  echo "== self-proof: running suite against stub on $BASE_URL (single project)"
  # playwright exits non-zero when tests fail, which is the EXPECTED outcome
  rc=0
  node_modules/.bin/playwright test --project=desktop-light --reporter=list,json || rc=$?

  # the JSON reporter writes test-results/results.json; a small node script
  # distills the stats into test-results/selfproof.txt (always exit 0 — the
  # verdict is in the file, decided by the case statement below)
  node -e '
    const fs = require("fs");
    let out;
    try {
      const r = JSON.parse(fs.readFileSync("test-results/results.json", "utf8"));
      const s = r.stats || {};
      const expected = s.expected || 0;
      const unexpected = s.unexpected || 0;
      const skipped = s.skipped || 0;
      const flaky = s.flaky || 0;
      const ran = expected + unexpected;
      if (ran < 1) out = "NO TESTS RAN";
      else if (expected !== 0 || skipped !== 0 || flaky !== 0)
        out = `SELF-PROOF BROKEN: ${expected} passed, ${skipped} skipped, ${flaky} flaky (all ${ran} tests must fail against the stub)`;
      else out = `self-proof holds: ${unexpected}/${ran} tests failed against the stub, 0 passed, 0 skipped`;
    } catch (e) {
      out = "unreadable results.json: " + e.message;
    }
    fs.writeFileSync("test-results/selfproof.txt", out + "\n");
  '
  verdict="$(cat test-results/selfproof.txt)"
  echo "$verdict"
  case "$verdict" in
    self-proof\ holds*)
      echo "== self-proof PASSED: no case passed against the fault target"
      exit 0
      ;;
    NO\ TESTS\ RAN*)
      echo "== self-proof FAILED: no test ran" >&2
      exit 3
      ;;
    *)
      echo "== self-proof FAILED (a case passed, skipped, or results are unreadable)" >&2
      exit 1
      ;;
  esac
fi

# ---- real mode -------------------------------------------------------------
: "${BASE_URL:?real mode requires BASE_URL (browser-facing server URL)}"
: "${TOKEN:?real mode requires TOKEN (bearer token of the runner ServiceAccount)}"
: "${KUBADP_SERVER_URL:?real mode requires KUBADP_SERVER_URL (API base for the REST client)}"
: "${FIXTURE_FILE:?real mode requires FIXTURE_FILE (path to the J1 fixture manifest)}"
: "${TEST_NAMESPACE:=kubeadp-ui-test}"
export TEST_NAMESPACE

PROJECTS=""
if [ -z "${J1_RESTORE_CMD:-}" ]; then
  # No restore hook: the actions spec (05) kills j1-job, so only one project
  # can run. 00-restore enforces RUN_SINGLE_PROJECT=1 in this mode.
  echo "J1_RESTORE_CMD not set: restricting to the desktop-light project"
  export RUN_SINGLE_PROJECT=1
  PROJECTS="--project=desktop-light"
else
  export J1_RESTORE_CMD
fi

echo "== real mode: running against $BASE_URL (server $KUBADP_SERVER_URL)"
rc=0
node_modules/.bin/playwright test $PROJECTS --reporter=list,json || rc=$?

# surface a one-line summary from the JSON reporter
node -e '
  const fs = require("fs");
  try {
    const s = JSON.parse(fs.readFileSync("test-results/results.json", "utf8")).stats || {};
    console.log(`summary: ${s.expected || 0} passed, ${s.unexpected || 0} failed, ${s.skipped || 0} skipped, ${s.flaky || 0} flaky`);
  } catch (e) { /* no results file */ }
'

exit $rc
