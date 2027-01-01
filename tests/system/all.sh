#!/usr/bin/env bash
# all.sh — everything that runs on a deployed cluster, one command, one build.
#
#   tests/system/all.sh                run it (the current build)
#   tests/system/all.sh --list         the plan and the time estimate,
#                                      without running anything
#   tests/system/all.sh --since <b>    what must run again for build <b>
#   tests/system/all.sh --build <b>    run for build <b>
#   tests/system/all.sh --skip stress,console
#
# The suites, in order (each in its own namespace, so they cannot trip over
# each other's objects):
#   system   the journeys, the scenarios and the worlds -- the runner's
#            --lanes mode: one lane per engine in parallel, the
#            whole-cluster-changing journeys alone at the end, both
#            runtimes, and a case that already passed in this build's
#            report dir is not run again (that is what "this build" is).
#   stress   tests/stress/run.sh (its own namespace, its own preflight).
#   console  tests/system/ui/run-real.sh (in-cluster Playwright pod).
#
# Nothing is replaced: each suite runs through the runner that exists.
# Not on a deployed cluster, and therefore not here: e2e (Kind only) and
# the visual baselines of tests/ui (local server, part of the release gate).
#
# A suite that fails does not stop the night: the rest runs, and the
# exit code says which suite did not pass. A suite that cannot start
# (missing environment) is reported as skipped and the exit code is
# still non-zero: a night that is not complete has not passed.
set -u -o pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

LIST_ONLY=0
SKIP=""
BUILD="${KUBEADP_BUILD:-}"
REPORT_ROOT="${REPORT_ROOT:-${REPO_ROOT}/tests/system/reports}"

usage() {
  sed -n '2,20p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
  exit "${1:-0}"
}

while (( $# > 0 )); do
  case "$1" in
    --list) LIST_ONLY=1 ;;
    --build) BUILD="${2:?--build needs an id}"; shift ;;
    --since) BUILD="${2:?--since needs a build}"; LIST_ONLY=1; shift ;;
    --skip) SKIP="${2:?--skip needs suite names}"; shift ;;
    --report-root) REPORT_ROOT="${2:?--report-root needs a dir}"; shift ;;
    -h|--help) usage 0 ;;
    *) echo "unknown option: $1" >&2; usage 2 ;;
  esac
  shift
done

command -v kubectl >/dev/null 2>&1 || { echo "kubectl is required" >&2; exit 2; }

# The build under test: the env says it, else it is the deployed
# controller image (a name that is safe in a path).
if [[ -z "$BUILD" ]]; then
  image="$(kubectl -n kubeadp-system get deploy kubeadp-controller \
    -o jsonpath='{.spec.template.spec.containers[0].image}' 2>/dev/null || true)"
  if [[ -z "$image" ]]; then
    echo "refusing: no build given and no deployed controller to read one from" >&2
    echo "          (set KUBEADP_BUILD or --build <id>)" >&2
    exit 2
  fi
  BUILD="$(printf '%s' "$image" | tr '/:@' '---')"
fi

B="${REPORT_ROOT}/${BUILD}"
case ",$SKIP," in *",system,"*) SYS_SKIP=1;; *) SYS_SKIP=0;; esac
case ",$SKIP," in *",stress,"*) STR_SKIP=1;; *) STR_SKIP=0;; esac
case ",$SKIP," in *",console,"*) CON_SKIP=1;; *) CON_SKIP=0;; esac

# --- what already passed in this build's report dir ------------------------

system_passed() {
  # (case, engine) pairs that passed under $B/system (the same rule the
  # lane runner uses when it decides a case need not run again).
  python3 - "$B/system" <<'PY'
import json, os, sys
names = set()
root = sys.argv[1]
for dirpath, _d, filenames in os.walk(root):
    for fn in filenames:
        if not (fn.startswith("system-") and fn.endswith(".json")
                and "self-proof" not in fn):
            continue
        try:
            with open(os.path.join(dirpath, fn)) as f:
                data = json.load(f)
        except (OSError, ValueError):
            continue
        for r in data.get("results", []):
            if isinstance(r, dict) and r.get("status") == "pass" \
                    and r.get("case") and r.get("engine"):
                names.add((r["case"], r["engine"]))
print(len(names))
PY
}

system_total() {
  # The journey modules print product-source notes while loading; the
  # count is the last line.
  python3 - <<'PY' | tail -1
import os, sys
sys.path.insert(0, os.path.join(os.environ["REPO_ROOT"],
                                "tests", "system", "runner"))
import run
mods = run.load_journeys()
print(sum(len(c.engines) for m in mods for c in m.CASES))
PY
}

stress_passed() {
  python3 - "$B/stress/report.json" <<'PY'
import json, sys
try:
    with open(sys.argv[1]) as f:
        data = json.load(f)
except (OSError, ValueError):
    print(0)
    sys.exit(0)
ids = {c["id"] for c in data.get("cases", [])
       if c.get("status") in ("pass", "xpass")}
print(len(ids))
PY
}

stress_total() {
  python3 - "$REPO_ROOT/tests/stress/cases" <<'PY'
import glob, os, re, sys
n = 0
for path in glob.glob(os.path.join(sys.argv[1], "*.sh")):
    with open(path) as f:
        for line in f:
            if re.match(r"^case_[a-z0-9_]+\(\)\s*\{", line):
                n += 1
print(n)
PY
}

stress_unpassed() {
  # The ids that have not passed in this build, comma-separated, for the
  # runner's --only (a substring match: an id that is a prefix of another
  # may drag its longer neighbour in, and that is a re-run, not a skip).
  python3 - "$REPO_ROOT/tests/stress/cases" "$B/stress/report.json" <<'PY'
import glob, json, os, re, sys
cases_dir, report = sys.argv[1], sys.argv[2]
passed = set()
try:
    with open(report) as f:
        data = json.load(f)
    passed = {c["id"] for c in data.get("cases", [])
              if c.get("status") in ("pass", "xpass")}
except (OSError, ValueError):
    pass
all_ids = []
for path in sorted(glob.glob(os.path.join(cases_dir, "*.sh"))):
    with open(path) as f:
        for line in f:
            m = re.match(r"^(case_[a-z0-9_]+)\(\)\s*\{", line)
            if m:
                all_ids.append(m.group(1))
print(",".join(i for i in all_ids if i not in passed))
PY
}

console_ok() {
  python3 - "$B/console" <<'PY'
import glob, json, os, sys
ok = total = 0
for path in glob.glob(os.path.join(sys.argv[1], "test-results", "results.json")):
    try:
        with open(path) as f:
            data = json.load(f)
    except (OSError, ValueError):
        continue
    def walk(suites):
        global ok, total
        for s in suites:
            for spec in s.get("specs", []):
                total += 1
                ok += 1 if spec.get("ok") else 0
            walk(s.get("suites", []))
    walk(data.get("suites", []))
print("%d %d" % (ok, total))
PY
}

# --- the time plan ----------------------------------------------------------
# One complete run, in wall clock, estimated from the recorded durations:
# every build under the report root records its own (per case, per engine,
# per runtime; per stress case; per console spec), and the newest record
# of each unit wins (a real-mode record beats a fake one). The model is
# the runner's: three engine lanes in parallel (the quota of
# requests.cpu 6 is three lanes of two CPU), the whole-cluster-changing
# journeys alone at the end, the suites in order. A unit without a
# recorded duration counts as the recorded average; with no recordings
# at all, the plan says so instead of inventing a number.

time_plan() {
  python3 - "$REPORT_ROOT" "$B" "$REPO_ROOT" "${NIGHT_HOURS:-10}" <<'PY'
import contextlib
import glob
import io
import json
import os
import re
import sys

report_root, build_dir, repo_root, goal_hours = sys.argv[1:5]
goal_sec = float(goal_hours) * 3600
OVERHEAD = 300  # a suite that starts pays ~5 min (namespace, port-forward)


def fmt(sec):
    sec = int(round(sec))
    return "%dh%02dm" % (sec // 3600, (sec % 3600) // 60)


def walk_files(root, pred):
    out = []
    if not os.path.isdir(root):
        return out
    for dirpath, _d, filenames in os.walk(root):
        for fn in filenames:
            if pred(fn):
                out.append(os.path.join(dirpath, fn))
    return out


def load(path):
    try:
        with open(path) as f:
            return json.load(f)
    except (OSError, ValueError):
        return None


# --- system: the newest recorded duration per (case, engine, runtime) ------
best = {}
for path in walk_files(report_root,
                       lambda fn: fn.startswith("system-")
                       and fn.endswith(".json") and "self-proof" not in fn):
    m = re.search(r"system-([a-z-]+)-(\d{8}-\d{6})\.json$",
                  os.path.basename(path))
    prio, stamp = (1, m.group(2)) if m and m.group(1) == "real" \
        else (0, m.group(2) if m else "")
    data = load(path)
    if not data:
        continue
    for r in data.get("results", []):
        if not isinstance(r, dict) or not r.get("case") \
                or not r.get("engine"):
            continue
        case, runtime = r["case"], r.get("runtime") or "default"
        if case.endswith("/gvisor"):
            case, runtime = case[:-7], "gvisor"
        try:
            d = float(r.get("duration") or 0)
        except (TypeError, ValueError):
            continue
        key = (case, r["engine"], runtime)
        old = best.get(key)
        if old is None or (prio, stamp) >= (old[0], old[1]):
            best[key] = (prio, stamp, d)

sys.path.insert(0, os.path.join(repo_root, "tests", "system", "runner"))
import run as runner_mod
with contextlib.redirect_stdout(io.StringIO()) as _buf, \
        contextlib.redirect_stderr(_buf):
    mods = runner_mod.load_journeys()
units = []
for m in mods:
    jf = os.path.splitext(os.path.basename(m.__file__ or ""))[0]
    for c in m.CASES:
        for e in c.engines:
            units.append((jf, c.case_id, e, bool(getattr(c, "shared", False))))

passed = set()
for path in walk_files(os.path.join(build_dir, "system"),
                       lambda fn: fn.startswith("system-")
                       and fn.endswith(".json") and "self-proof" not in fn):
    data = load(path)
    if not data:
        continue
    for r in data.get("results", []):
        if isinstance(r, dict) and r.get("status") == "pass" \
                and r.get("case") and r.get("engine"):
            case, rt = r["case"], r.get("runtime") or "default"
            if case.endswith("/gvisor"):
                case, rt = case[:-7], "gvisor"
            passed.add((case, r["engine"], rt))

lane, alone, by_file, missing, counted, to_run = {}, 0.0, {}, 0, 0, 0
for jf, case, e, shared in units:
    for rt in ("default", "gvisor"):
        if (case, e, rt) in passed:
            continue
        to_run += 1
        d = best.get((case, e, rt), (None, None, None))[2]
        if d is None:
            missing += 1
        else:
            counted += 1
        if d is None:
            continue
        if shared:
            alone += d
        else:
            lane[e] = lane.get(e, 0.0) + d
        by_file[jf] = by_file.get(jf, 0.0) + d
if missing and counted:
    avg = sum(v[2] for v in best.values()) / len(best)
    for jf, case, e, shared in units:
        for rt in ("default", "gvisor"):
            if (case, e, rt) in passed:
                continue
            if best.get((case, e, rt), (None, None, None))[2] is None:
                if shared:
                    alone += avg
                else:
                    lane[e] = lane.get(e, 0.0) + avg
                by_file[jf] = by_file.get(jf, 0.0) + avg
wall_system = (max(lane.values()) if lane else 0.0) + alone

# --- stress: the newest recorded ms per case --------------------------------
def legacy(path):
    return [path] if os.path.exists(path) else []


str_best = {}
str_reports = sorted(
    walk_files(report_root,
               lambda fn: fn == "report.json")
    + legacy(os.path.join(repo_root, "tests", "stress", "reports",
                          "report.json")),
    key=os.path.getmtime)
for path in str_reports:
    data = load(path)
    if not data:
        continue
    for c in data.get("cases", []):
        if c.get("id") is not None and c.get("ms") is not None:
            str_best[c["id"]] = (c.get("area", "?"), float(c["ms"]))
str_ids = []
cases_dir = os.path.join(repo_root, "tests", "stress", "cases")
for path in sorted(glob.glob(os.path.join(cases_dir, "*.sh"))):
    with open(path) as f:
        for line in f:
            m2 = re.match(r"^(case_[a-z0-9_]+)\(\)\s*\{", line)
            if m2:
                str_ids.append(m2.group(1))
str_passed = set()
data = load(os.path.join(build_dir, "stress", "report.json"))
if data:
    str_passed = {c["id"] for c in data.get("cases", [])
                  if c.get("status") in ("pass", "xpass")}
est_stress, str_by_area = 0.0, {}
for i in str_ids:
    if i in str_passed:
        continue
    d = str_best.get(i)
    if d:
        est_stress += d[1] / 1000
        str_by_area[d[0]] = str_by_area.get(d[0], 0.0) + d[1] / 1000

# --- console: the newest recorded ms per spec -------------------------------
con_reports = sorted(
    walk_files(report_root, lambda fn: fn == "results.json")
    + ([os.path.join(repo_root, "tests", "system", "ui",
                     "test-results-real", "test-results", "results.json")]
       if os.path.exists(os.path.join(repo_root, "tests", "system", "ui",
                                      "test-results-real", "test-results",
                                      "results.json")) else []),
    key=os.path.getmtime)
con_best = {}
for path in con_reports:
    data = load(path)
    if not data:
        continue
    def walk(suites):
        for s in suites:
            for spec in s.get("specs", []):
                con_best[spec.get("title", "?")] = float(
                    spec.get("duration") or 0) / 1000
            walk(s.get("suites", []))
    walk(data.get("suites", []))
# No per-test resume: the whole suite runs, so the whole suite is estimated.
est_console = sum(con_best.values())
con_data = bool(con_best)

# --- the figure ---------------------------------------------------------------
total = 0.0
parts = []
# The system suite always estimates: even fully passed, the lane runner
# starts and pays its overhead.
total += wall_system + (OVERHEAD if units else 0)
for jf in sorted(by_file, key=lambda k: -by_file[k])[:3]:
    parts.append("system/%s %s" % (jf, fmt(by_file[jf])))
if any(i not in str_passed for i in str_ids):
    total += est_stress + OVERHEAD
for area in sorted(str_by_area, key=lambda k: -str_by_area[k])[:3]:
    parts.append("stress/%s %s" % (area, fmt(str_by_area[area])))
if con_data:
    total += est_console + OVERHEAD

if to_run == 0:
    sys_label = "0h00m (everything already passed in this build)"
elif counted:
    sys_label = fmt(wall_system)
else:
    sys_label = "no data yet (no recorded duration for what is to run)"
print("  time plan (recorded durations of every build under reports/):")
print("    system   %s (three engine lanes parallel, the whole-cluster"
      % sys_label)
print("             journeys alone at the end; both runtimes)")
if any(i not in str_passed for i in str_ids):
    print("    stress   %s (serial)" % (fmt(est_stress) if str_best
                                         else "no data yet"))
if con_data:
    print("    console  %s (the whole suite)" % fmt(est_console))
have = counted or str_best or con_data
if have:
    print("    total    %s  vs the %sh night: %s"
          % (fmt(total), int(goal_hours),
             "FITS with %s to spare" % fmt(goal_sec - total)
             if total <= goal_sec else "OVERRUNS by %s" % fmt(total - goal_sec)))
    if parts:
        print("    longest  " + ";  ".join(parts))
    if missing:
        print("    note     %d unit(s) without a recorded duration count as"
              % missing)
        print("             the average of the %d recorded" % len(best))
else:
    print("    total    no recorded durations yet: a run under reports/")
    print("             records one per case, engine and runtime, and this")
    print("             plan fills in; the goal is %sh at the quota" % goal_hours)
    print("             (requests.cpu 6 = three lanes of two CPU, 80 pods)")
PY
}

# --- the plan ---------------------------------------------------------------

plan_line() { # suite, total, passed, note, command
  printf '  %-8s total=%-6s passed=%-6s %s\n         %s\n' \
    "$1" "$2" "$3" "$4" "$5"
}

SYSTEM_CMD="python3 ${SCRIPT_DIR}/runner/run.py --lanes --runtime both --report-dir ${B}/system"
STRESS_CMD="bash ${REPO_ROOT}/tests/stress/run.sh --report-dir ${B}/stress"
CONSOLE_CMD="REPORT_DIR=${B}/console bash ${REPO_ROOT}/tests/system/ui/run-real.sh"

echo "all: build ${BUILD}"
echo "    reports ${B}/ (a suite sees only this build, so only what has not"
echo "    passed on it runs; --since <build> is this plan for that build)"
echo
if (( LIST_ONLY )); then
  t_sys="$(REPO_ROOT="$REPO_ROOT" system_total)"
  p_sys="$(system_passed)"
  plan_line system "$t_sys" "$p_sys" "both runtimes, lanes, alone at the end, resume" "$SYSTEM_CMD"
  if (( STR_SKIP == 0 )); then
    t_str="$(stress_total)"; p_str="$(stress_passed)"
    note="resume via --only (re-runs a prefix neighbour at most)"
    plan_line stress "$t_str" "$p_str" "$note" "$STRESS_CMD"
  fi
  if (( CON_SKIP == 0 )); then
    read -r p_con t_con <<<"$(console_ok)"
    plan_line console "${t_con:-0}" "${p_con:-0}" "no per-test resume: the whole suite" "$CONSOLE_CMD"
  fi
  echo
  time_plan
  echo
  echo "  not on a deployed cluster (not here): e2e (Kind only), the visual"
  echo "  baselines of tests/ui (local server, release gate)"
  exit 0
fi

# --- the run ----------------------------------------------------------------

mkdir -p "$B"
echo "all: run for build ${BUILD} (skip: ${SKIP:-none})"
time_plan
echo
failures=()

if (( SYS_SKIP == 0 )); then
  echo "=== system: journeys, scenarios, worlds (lanes, both runtimes)"
  if python3 "${SCRIPT_DIR}/runner/run.py" --lanes --runtime both \
      --report-dir "${B}/system" 2>&1 | tee "${B}/system.log"; then
    echo "system: OK"
  else
    rc=$?
    echo "system: rc=${rc} (see ${B}/system.log)"
    failures+=("system")
  fi
fi

if (( STR_SKIP == 0 )); then
  echo "=== stress: tests/stress"
  args=(--report-dir "${B}/stress")
  unpassed="$(stress_unpassed)"
  if [[ -n "$unpassed" ]]; then
    args+=(--only "$unpassed")
  else
    echo "stress: every case already passed in this build; not run again"
  fi
  if [[ -n "$unpassed" ]]; then
    if bash "${REPO_ROOT}/tests/stress/run.sh" "${args[@]}" 2>&1 | tee "${B}/stress.log"; then
      echo "stress: OK"
    else
      rc=$?
      echo "stress: rc=${rc} (see ${B}/stress.log)"
      failures+=("stress")
    fi
  fi
fi

if (( CON_SKIP == 0 )); then
  echo "=== console: tests/system/ui (in-cluster)"
  if [[ -z "${KUBEADP_API_BASE:-}" || -z "${KUBEADP_API_TOKEN:-}" || -z "${KUBEADP_AGENT_IMAGE:-}" ]]; then
    echo "console: SKIPPED: needs KUBEADP_API_BASE, KUBEADP_API_TOKEN and" \
         "KUBEADP_AGENT_IMAGE in the environment"
    failures+=("console:skipped")
  else
    if REPORT_DIR="${B}/console" bash "${REPO_ROOT}/tests/system/ui/run-real.sh" \
        2>&1 | tee "${B}/console.log"; then
      echo "console: OK"
    else
      rc=$?
      echo "console: rc=${rc} (see ${B}/console.log)"
      failures+=("console")
    fi
  fi
fi

echo
echo "all: build ${BUILD} done: ${failures:+FAILED: ${failures[*]}}${failures:-everything passed}"
if (( ${#failures[@]} > 0 )); then
  exit 1
fi
exit 0
