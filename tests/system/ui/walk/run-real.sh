#!/usr/bin/env bash
# run-real.sh — run the Step B console walk against a real cluster.
#
# This is the program the supervisor starts for KA-181 step B. Against a real
# cluster it:
#
#   1. stages the need-the-cluster fixture states through the API
#      (runner/ui_fixture.py: a running job, a failed job, a job with a diff, a
#      running session with a terminal, a suspended agent, a share link — each
#      made once),
#   2. mints the viewer / operator / admin ServiceAccount tokens from the
#      chart's example role rules (runner/truth.py::Cluster.role_token, the
#      `_j10_role_rules` rules the KA-181 brief refers to),
#   3. runs the Playwright walk (walk/walk.spec.js + walk/playwright.walk.config.js)
#      four shards side by side per role, so page x device x theme (desktop/
#      mobile light/dark projects) and page x role come from the same walk and
#      each shard stays under the 15-minute budget,
#   4. aggregates the WALKPOINT lines the walk emits into a coverage report
#      (points by control/page/state per device/theme/role).
#
# Destructive controls (delete / stop) run only in their own namespaces, which
# the fixture teardown removes on exit.
#
# Required env: KUBECONFIG, BASE_URL (console URL to walk), KUBEADP_API_BASE
#               (REST base), KUBEADP_API_TOKEN (to stage fixtures).
# Optional env: TEST_NAMESPACE, WALK_ROLES, WALK_WORKERS (1 shard per process),
#               WALK_TOLERATE_OPEN=1 to not fail while controls are OPEN. By
#               default every control without an effect-table entry is reported
#               OPEN by name and counted, and the exit code is 1 while >0 are
#               open (the rules: openness must not be hidden).
#
# Run:  tests/system/ui/walk/run-real.sh

set -euo pipefail

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
UI_DIR="$(cd "$DIR/.." && pwd)"        # tests/system/ui (has node_modules)
RUNNER_DIR="$(cd "$DIR/../runner" && pwd)"

: "${KUBECONFIG:?KUBECONFIG is required}"
: "${BASE_URL:?BASE_URL is required (the console URL to walk)}"
: "${KUBEADP_API_BASE:?KUBEADP_API_BASE is required (REST base)}"
: "${KUBEADP_API_TOKEN:?KUBEADP_API_TOKEN is required (to stage fixtures)}"

export TEST_NAMESPACE="${TEST_NAMESPACE:-kubeadp-ui-walk}"
export FIXTURE_FILE="${FIXTURE_FILE:-/tmp/walk-fixture-${TEST_NAMESPACE}.json}"
export KUBADP_SERVER_URL="${KUBADP_SERVER_URL:-$KUBEADP_API_BASE}"
REPORT_DIR="${REPORT_DIR:-$UI_DIR/test-results-walk-real}"
# Round-15: the viewer-refused proof is gated on the operator having located the
# same (id, route) in this run, so the operator shard MUST run before the viewer
# shard (it writes located-N.json that the viewer shard reads).
ROLES="${WALK_ROLES:-operator viewer admin}"

if [ ! -e "$UI_DIR/node_modules/@playwright/test" ]; then
  echo "error: @playwright/test not found under $UI_DIR/node_modules" >&2
  exit 1
fi
mkdir -p "$REPORT_DIR"
# Round-15 point 0: clear stale operator-located sets from any previous run so a
# viewer shard never seeds from a different run's operator walk.
rm -f "$REPORT_DIR"/located-*.json

cleanup() {
  set +e
  python3 "$RUNNER_DIR/ui_fixture.py" --namespace "$TEST_NAMESPACE" --teardown >/dev/null 2>&1
}
trap cleanup EXIT

# 1. Stage the need-the-cluster fixture states (once, for all roles/shards).
python3 "$RUNNER_DIR/ui_fixture.py" --namespace "$TEST_NAMESPACE" --output "$FIXTURE_FILE"

# 2. Mint a role ServiceAccount token from the chart's example role rules.
mint_token() { # $1=role
  local role="$1"
  python3 - "$role" "$TEST_NAMESPACE" "$RUNNER_DIR" <<'PY' 2>/dev/null | tail -1
import sys
role, ns, runner = sys.argv[1], sys.argv[2], sys.argv[3]
sys.path.insert(0, runner)
from truth import Cluster
print(Cluster().role_token(role, ns))
PY
}

# 3. Run the walk: 4 shards side by side, per role. Each shard process runs the
#    device x theme project matrix for its assigned routes; WALKPOINT lines are
#    collected to the report dir.
WALK_RC=0
: > "$REPORT_DIR/points.log"
for role in $ROLES; do
  echo "== role: $role"
  export TOKEN="$(mint_token "$role")"
  : > "$REPORT_DIR/points-${role}.log"
  PIDS=()
  for s in 1 2 3 4; do
    ( cd "$UI_DIR" && \
        SHARD="$s" ROLE="$role" ${WALK_TOLERATE_OPEN:+WALK_TOLERATE_OPEN=$WALK_TOLERATE_OPEN} npx playwright test \
        "walk/walk.spec.js" --config="walk/playwright.walk.config.js" \
        --workers="${WALK_WORKERS:-2}" \
        >>"$REPORT_DIR/points-${role}.log" 2>&1 ) &
    PIDS+=("$!")
  done
  for p in "${PIDS[@]}"; do wait "$p" || WALK_RC=1; done
  cat "$REPORT_DIR/points-${role}.log" >> "$REPORT_DIR/points.log"
done

# 4. Aggregate the WALKPOINT coverage report.
echo "== aggregate WALKPOINT coverage"
if command -v python3 >/dev/null 2>&1; then
  python3 - "$REPORT_DIR/points.log" "$REPORT_DIR/report.txt" <<'PY'
import json, sys
log, out = sys.argv[1], sys.argv[2]
points = {}
for line in open(log):
    line = line.strip()
    if not line.startswith("WALKPOINT "):
        continue
    try:
        r = json.loads(line[len("WALKPOINT "):])
    except Exception:
        continue
    key = (r.get("control"), r.get("route"), r.get("state"))
    points.setdefault(key, {"control": r.get("control"), "route": r.get("route"),
                            "state": r.get("state"), "kind": r.get("kind"), "n": 0})
    points[key]["n"] += 1
rows = sorted(points.values(), key=lambda r: (r["route"] or "", r["control"] or ""))
lines = ["WALKPOINT COVERAGE: %d distinct (route x control x state) points, %d total sightings" % (len(rows), sum(r["n"] for r in rows))]
for r in rows:
    lines.append("%s | %s | %s | %s | x%d" % (r["route"], r["control"], r["kind"], r["state"], r["n"]))
open(out, "w").write("\n".join(lines) + "\n")
print("RESULT: coverage written to %s (%d points)" % (out, len(rows)))
PY
  cat "$REPORT_DIR/report.txt"
else
  echo "RESULT: no python3 to aggregate; raw WALKPOINT lines in $REPORT_DIR/points.log"
fi

echo "walk done. report: $REPORT_DIR"
exit "$WALK_RC"
