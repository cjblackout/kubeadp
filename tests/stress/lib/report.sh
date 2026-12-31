#!/usr/bin/env bash
# JSON, JUnit XML, and per-area summary table reporter.

declare -a REPORT_IDS=()
declare -a REPORT_STATUSES=()
declare -a REPORT_MS=()
declare -a REPORT_MSGS=()

COUNT_PASS=0
COUNT_FAIL=0
COUNT_XFAIL=0
COUNT_XPASS=0
COUNT_SKIP=0

record_result() {
  local id="$1" status="$2" ms="$3" msg="${4:-}"
  REPORT_IDS+=("$id")
  REPORT_STATUSES+=("$status")
  REPORT_MS+=("$ms")
  REPORT_MSGS+=("$msg")
  case "$status" in
    pass)  COUNT_PASS=$(( COUNT_PASS + 1 )) ;;
    fail)  COUNT_FAIL=$(( COUNT_FAIL + 1 )) ;;
    xfail) COUNT_XFAIL=$(( COUNT_XFAIL + 1 )) ;;
    xpass) COUNT_XPASS=$(( COUNT_XPASS + 1 )) ;;
    skip)  COUNT_SKIP=$(( COUNT_SKIP + 1 )) ;;
  esac
}

write_reports() {
  local json_file="$1" junit_file="$2"
  mkdir -p "$(dirname "$json_file")" "$(dirname "$junit_file")"

  python3 - "$json_file" "$junit_file" \
    "$COUNT_PASS" "$COUNT_FAIL" "$COUNT_XFAIL" "$COUNT_XPASS" "$COUNT_SKIP" \
    "${REPORT_IDS[@]}" -- "${REPORT_STATUSES[@]}" -- "${REPORT_MS[@]}" -- "${REPORT_MSGS[@]}" <<'PY'
import json, sys, xml.etree.ElementTree as ET
from collections import defaultdict

args = sys.argv[1:]
json_file, junit_file = args[0], args[1]
c_pass, c_fail, c_xfail, c_xpass, c_skip = map(int, args[2:7])
rest = args[7:]
parts, cur = [], []
for item in rest:
    if item == "--":
        parts.append(cur)
        cur = []
    else:
        cur.append(item)
parts.append(cur)
ids, statuses, ms_list, msgs = parts[0], parts[1], parts[2], parts[3]

cases = []
by_area = defaultdict(lambda: {"cases": 0, "pass": 0, "fail": 0, "xfail": 0, "xpass": 0, "skip": 0})
for i, cid in enumerate(ids):
    st = statuses[i]
    area = cid.split("_")[1] if "_" in cid else "other"
    by_area[area]["cases"] += 1
    by_area[area][st] += 1
    cases.append({
        "id": cid,
        "area": area,
        "status": st,
        "ms": int(ms_list[i]),
        "message": msgs[i],
    })

report = {
    "summary": {
        "total": len(cases),
        "pass": c_pass,
        "fail": c_fail,
        "xfail": c_xfail,
        "xpass": c_xpass,
        "skip": c_skip,
    },
    "byArea": dict(by_area),
    "cases": cases,
}
with open(json_file, "w") as f:
    json.dump(report, f, indent=2)

ts = ET.Element("testsuite", name="kubeadp-stress", tests=str(len(cases)),
                failures=str(c_fail + c_xpass), skipped=str(c_xfail + c_skip))
for c in cases:
    tc = ET.SubElement(ts, "testcase", name=c["id"], classname=c["area"], time=f"{c['ms']/1000:.3f}")
    if c["status"] in ("fail", "xpass"):
        el = ET.SubElement(tc, "failure", message=c["message"] or c["status"])
        el.text = c["message"]
    elif c["status"] in ("xfail", "skip"):
        ET.SubElement(tc, "skipped", message=c["message"] or c["status"])

ET.ElementTree(ts).write(junit_file, encoding="utf-8", xml_declaration=True)
PY
}

print_summary() {
  local json_file="$1" junit_file="$2" peak_pods="${3:-0}"
  echo ""
  echo "=========================================================================="
  echo " kubeadp-stress summary (peak pods in ${STRESS_NS}: ${peak_pods})"
  echo "=========================================================================="
  python3 - "$json_file" <<'PY'
import json, sys
from collections import defaultdict
with open(sys.argv[1]) as f:
    data = json.load(f)
print(f"{'AREA':<16} {'CASES':>6} {'PASS':>6} {'FAIL':>6} {'XFAIL':>6} {'XPASS':>6} {'SKIP':>6}")
print("-" * 58)
for area, s in sorted(data.get("byArea", {}).items()):
    print(f"{area:<16} {s['cases']:>6} {s['pass']:>6} {s['fail']:>6} {s['xfail']:>6} {s['xpass']:>6} {s['skip']:>6}")
t = data["summary"]
print("-" * 58)
print(f"{'TOTAL':<16} {t['total']:>6} {t['pass']:>6} {t['fail']:>6} {t['xfail']:>6} {t['xpass']:>6} {t['skip']:>6}")

fails = [c for c in data.get("cases", []) if c["status"] in ("fail", "xpass")]
if fails:
    print("\nFAILURES BY ROOT CAUSE:")
    buckets = defaultdict(list)
    for c in fails:
        msg = c.get("message", "")
        low = msg.lower()
        if any(k in low for k in ("401", "403", "auth", "permission", "token")):
            tag = "auth"
        elif any(k in low for k in ("quota", "exceeded quota")):
            tag = "quota"
        elif "timed out" in low or "timeout" in low:
            tag = "timeout"
        else:
            tag = "assertion"
        buckets[tag].append((c["id"], msg.splitlines()[0] if msg else c["status"]))
    for tag in sorted(buckets):
        print(f"  [{tag}] ({len(buckets[tag])})")
        for cid, first_line in buckets[tag][:10]:
            print(f"    - {cid}: {first_line[:140]}")
PY
  echo " Reports: ${json_file}, ${junit_file}"
  echo "=========================================================================="
}
