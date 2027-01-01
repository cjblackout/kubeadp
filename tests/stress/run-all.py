#!/usr/bin/env python3
"""run-all.py — one command to list and start every stress-test case.

The stress test is everything that runs against a deployed system. It is
being unified into this directory; until every old case is moved, the
existing suites are started through small adapters:

  bash     tests/stress/run.sh cases (the oldest suite, case_* functions)
  journey  tests/system journeys (run.py; the base harness, J-ids)
  console  Playwright dashboard suites, only with --console
           (tests/system/ui spec tests and tests/ui section tests)
  e2e      e2e/ ginkgo It() cases (Go, needs the e2e Kind cluster)

One selection (--only, --area, --kind, --engine, --console), one report
(summary + report.json + junit.xml) with one line per case whatever its
origin, and the surface counting: the bash suite's surfaces-covered.json
is turned into per-case covered records of its PASSING cases, and the
console suite's surface records (written by its Playwright fixture into
SURFACE_RECORD_DIR) are flattened into the frame's surfaces dir — the
coverage gate counts both.

While the old suites still own their set-up, each adapter keeps its own
namespace/log-in (bash: kubeadp-stress via run.sh; journeys: its runner;
e2e: the Kind cluster). Unifying set-up under this command lands with the
move of the cases themselves — see tests/stress/MOVED.md.

Standard library only. Offline (no cluster): --list and --dry-run work;
everything else needs the deployed product.

Usage:
  run-all.py --list
  run-all.py [--kind bash,journey] [--only SUB]... [--area A]... [--engine E]
             [--console] [--report-dir D] [--dry-run]
"""

from __future__ import annotations

import argparse
import json
import os
import re
import subprocess
import sys
import time
import xml.sax.saxutils as sax
from glob import glob
from pathlib import Path

REPO = Path(__file__).resolve().parents[2]
STRESS = Path(__file__).resolve().parent
RUN_SH = STRESS / "run.sh"
SYSTEM_RUNNER = REPO / "tests" / "system" / "runner"
CONSOLE_A = REPO / "tests" / "system" / "ui"
CONSOLE_B = REPO / "tests" / "ui"
E2E = REPO / "e2e"

KINDS = ("bash", "journey", "console", "e2e")
ENGINES = ("antigravity", "claude-code", "opencode")

# tests/stress/lib/assert.sh call names — the static check count for MOVED
# rows and the --list check column.
BASH_ASSERTS = (
    "assert_eq",
    "assert_ne",
    "assert_contains",
    "assert_not_contains",
    "assert_http_status",
    "assert_http_in",
    "assert_jq",
    "fail_case",
)


class Row(dict):
    """One case line, whatever its origin."""

    def __init__(self, id, kind, area, title, engine=""):
        super().__init__(
            id=id, kind=kind, area=area, title=title, engine=engine,
            status="pending", ms=0, msg="",
        )


# --------------------------------------------------------------------------
# enumeration adapters
# --------------------------------------------------------------------------

def list_bash():
    """case_* functions of tests/stress/run.sh (--list is offline-safe)."""
    out = subprocess.run(
        ["bash", str(RUN_SH), "--list"],
        capture_output=True, text=True, check=True,
    ).stdout
    rows = []
    for line in out.splitlines():
        # run.sh --list prints '%-54s %s' (optionally with [xfail:KA-n])
        m = re.match(r"^(case_[a-z0-9_]+)\s+(?:\[xfail:[A-Za-z0-9-]+\]\s*)?(.*)$", line)
        if not m:
            continue  # stray log lines from sourcing the cases
        cid, desc = m.group(1), m.group(2)
        rows.append(Row(cid, "bash", cid.split("_")[1], desc))
    if not rows:
        raise SystemExit("error: bash suite enumeration found no cases")
    return rows


def list_journeys():
    """J-cases of tests/system via the runner's own discovery."""
    sys.path.insert(0, str(SYSTEM_RUNNER))
    import run as system_run  # noqa: PLC0415 (path set above)

    modules = system_run.load_journeys()
    rows = []
    for mod in modules:
        for case in getattr(mod, "CASES", []):
            for engine in getattr(case, "engines", ENGINES):
                rows.append(Row(case.case_id, "journey", case.journey.lower(),
                                case.title, engine))
    if not rows:
        raise SystemExit("error: journey enumeration found no cases")
    return rows


def _playwright_tests(path):
    """[(title, checks)] of a Playwright spec file, statically."""
    lines = path.read_text().splitlines()
    starts = []
    for i, line in enumerate(lines):
        m = re.match(r"\s*test\(\s*['\"]([^'\"]+)['\"]", line)
        if m:
            starts.append((i, m.group(1)))
    tests = []
    for n, (i, title) in enumerate(starts):
        end = starts[n + 1][0] if n + 1 < len(starts) else len(lines)
        body = "\n".join(lines[i:end])
        tests.append((title, body.count("expect(")))
    return tests


def list_console():
    """Playwright rows: tests/system/ui spec tests + tests/ui sections."""
    rows = []
    for spec in sorted((CONSOLE_A / "tests").glob("*.spec.js")):
        stem = spec.stem
        area = stem.split("-", 1)[0] if re.match(r"\d", stem) else stem
        tests = _playwright_tests(spec)
        if not tests:
            rows.append(Row("ui-a/" + stem, "console", area, stem))
        for title, checks in tests:
            rid = "ui-a/%s/%s" % (stem, re.sub(r"[^A-Za-z0-9._-]+", "_", title)[:60])
            rows.append(Row(rid, "console", area,
                            "%s: %s (%d checks)" % (stem, title, checks)))
    for section in sorted((CONSOLE_B / "src" / "sections").glob("*.js")):
        body = section.read_text()
        checks = body.count("expect(") + len(re.findall(r"\bh\.\w+\(", body))
        rid = "ui-b/" + section.stem
        rows.append(Row(rid, "console", section.stem,
                        "%s (%d checks)" % (section.stem, checks)))
    if not rows:
        raise SystemExit("error: console enumeration found no cases")
    return rows


def list_e2e():
    """ginkgo Describe/It cases of e2e/*_test.go, statically."""
    rows = []
    for path in sorted(E2E.glob("*_test.go")):
        lines = path.read_text().splitlines()
        describe = ""
        label = path.stem.replace("_test", "")
        its = []  # (line_no, title)
        for i, line in enumerate(lines):
            m = re.search(r'Describe\(\s*"([^"]+)"', line)
            if m:
                describe = m.group(1)
                lm = re.search(r"Label\(Label(\w+)\)", line)
                if lm:
                    label = lm.group(1).lower()
            for m in re.finditer(r'It\(\s*"([^"]+)"', line):
                its.append((i, m.group(1)))
        for n, (i, title) in enumerate(its):
            end = its[n + 1][0] if n + 1 < len(its) else len(lines)
            body = "\n".join(lines[i:end])
            checks = body.count("Expect(")
            rid = "e2e/%s/%s" % (label, re.sub(r"[^A-Za-z0-9._-]+", "_", title)[:60])
            rows.append(Row(rid, "e2e", label,
                            "%s: %s (%d checks)" % (describe, title, checks)))
    if not rows:
        raise SystemExit("error: e2e enumeration found no cases")
    return rows


LISTERS = {
    "bash": list_bash,
    "journey": list_journeys,
    "console": list_console,
    "e2e": list_e2e,
}


# --------------------------------------------------------------------------
# run adapters
# --------------------------------------------------------------------------

def run_bash(selected, report_dir, dry):
    """One run.sh invocation for all selected bash cases (one set-up)."""
    out_dir = report_dir / "bash"
    ids = sorted({r["id"] for r in selected})
    cmd = ["bash", str(RUN_SH), "--only", ",".join(ids),
           "--report-dir", str(out_dir), "--json", "--junit"]
    results = {}
    if dry:
        print("dry-run:", " ".join(cmd))
    else:
        out_dir.mkdir(parents=True, exist_ok=True)
        proc = subprocess.run(cmd, cwd=str(REPO))
        report = out_dir / "report.json"
        if report.exists():
            data = json.loads(report.read_text())
            for r in data.get("results", []):
                results[r["id"]] = r
    covered_from_bash(out_dir / "surfaces-covered.json", report_dir, dry,
                      {cid for cid, r in results.items()
                       if r.get("status") == "pass"})
    for row in selected:
        r = results.get(row["id"])
        if r is None:
            if not dry:
                row["status"], row["msg"] = "error", "no result in bash report.json"
            continue
        row["status"] = r.get("status", "error")
        row["ms"] = r.get("ms", 0)
        row["msg"] = (r.get("msg") or "")[:300]


def covered_from_bash(surfaces_file, report_dir, dry, passed_ids):
    """Convert the bash suite's surfaces-covered.json into per-case records.

    Shape in:  {kind: {surface_id: [case_ids]}} (tests/lib/surface.sh).
    Shape out: one {case, engine, mode, covered} record per PASSING case in
    the frame's surfaces dir. A point counts only for a case that passed,
    so the coverage gate counts these in its covered column.
    """
    if dry or not surfaces_file.exists():
        return
    data = json.loads(surfaces_file.read_text())
    per_case = {}
    for kind, surfaces in (data or {}).items():
        for sid, cids in (surfaces or {}).items():
            for cid in cids or []:
                if cid in passed_ids:
                    per_case.setdefault(cid, {}).setdefault(kind, []).append(sid)
    out = report_dir / "surfaces"
    out.mkdir(parents=True, exist_ok=True)
    for cid, covered in sorted(per_case.items()):
        rec = {"case": cid, "engine": "bash", "mode": "real", "covered": covered}
        (out / ("%s.bash.json" % cid)).write_text(json.dumps(rec, indent=1))


def run_journeys(selected, report_dir, engines, dry):
    out_dir = report_dir / "journeys"
    ids = sorted({r["id"] for r in selected})
    cmd = ["python3", str(SYSTEM_RUNNER / "run.py"), "--report-dir", str(out_dir)]
    for cid in ids:
        cmd += ["--only", cid]
    if engines:
        cmd += ["--engines", ",".join(engines)]
    results = {}
    if dry:
        print("dry-run:", " ".join(cmd))
    else:
        out_dir.mkdir(parents=True, exist_ok=True)
        subprocess.run(cmd, cwd=str(REPO))
        reports = sorted(out_dir.glob("system-*.json"))
        if not reports:
            for row in selected:
                row["status"], row["msg"] = "error", "journeys produced no report"
            return
        data = json.loads(reports[-1].read_text())
        for r in data.get("results", []):
            results[(r["case"], r["engine"])] = r
    for row in selected:
        r = results.get((row["id"], row["engine"]))
        if r is None:
            if not dry:
                row["status"], row["msg"] = "error", "no result in journeys report"
            continue
        row["status"] = r.get("status", "error")
        row["ms"] = r.get("duration", 0)
        row["msg"] = ("; ".join(r.get("failures") or [r.get("error") or ""]) or "")[:300]


def run_console(selected, report_dir, dry):
    """Playwright suites; need node + a served dashboard (real mode only)."""
    specs = {r["id"] for r in selected}
    targets = []
    if any(i.startswith("ui-a/") for i in specs):
        targets.append(CONSOLE_A)
    if any(i.startswith("ui-b/") for i in specs):
        targets.append(CONSOLE_B)
    for base in targets:
        out = report_dir / ("console-" + base.name)
        cmd = ["npx", "playwright", "test", "--reporter=json"]
        if dry:
            print("dry-run:", "cd", base, "&&", " ".join(cmd))
            continue
        out.mkdir(parents=True, exist_ok=True)
        # The console suite's Playwright fixture writes one surface record
        # per PASSING test into SURFACE_RECORD_DIR/console/; the frame then
        # flattens them into its surfaces dir (the gate globs that dir).
        env = {**os.environ,
               "SURFACE_RECORD_DIR": str(out),
               "SURFACE_MODE": "real"}
        proc = subprocess.run(cmd, cwd=str(base), env=env,
                              capture_output=True, text=True)
        surfaces = report_dir / "surfaces"
        surfaces.mkdir(parents=True, exist_ok=True)
        for rec in sorted((out / "console").glob("*.json")) \
                if (out / "console").exists() else []:
            (surfaces / ("console-" + rec.name)).write_bytes(rec.read_bytes())
        parse_playwright(proc.stdout, selected)
    for row in selected:
        if row["status"] == "pending":
            row["status"], row["msg"] = "error", "no Playwright result"


def parse_playwright(stdout, selected):
    """Map Playwright's JSON reporter output onto the frame rows."""
    try:
        data = json.loads(stdout)
    except json.JSONDecodeError:
        return
    for suite in data.get("suites", []):
        walk = [suite]
        while walk:
            s = walk.pop()
            walk.extend(s.get("suites", []))
            for spec in s.get("specs", []):
                title = spec.get("title", "")
                for r in selected:
                    if r["title"].endswith(title) or r["id"].endswith(
                            re.sub(r"[^A-Za-z0-9._-]+", "_", title)[:60]):
                        ok = all(x.get("status") == "expected"
                                 for x in spec.get("tests", []))
                        r["status"] = "pass" if ok else "fail"
                        r["msg"] = title


def run_e2e(selected, report_dir, dry):
    """go test ./e2e with a ginkgo focus per selection (Kind cluster only)."""
    focus = "|".join(sorted({r["id"].split("/")[-1].replace("_", " ")
                             for r in selected}))[:800]
    out = report_dir / "e2e"
    cmd = ["go", "test", "./e2e/", "-run", "TestE2E", "-ginkgo.focus", focus,
           "-ginkgo.json-report", str(out / "ginkgo.json")]
    if dry:
        print("dry-run:", " ".join(cmd))
        return
    out.mkdir(parents=True, exist_ok=True)
    subprocess.run(cmd, cwd=str(REPO))
    gj = out / "ginkgo.json"
    if gj.exists():
        data = json.loads(gj.read_text())
        for spec in data.get("Specs", []):
            text = " ".join(spec.get("ContainerHierarchyTexts", [])) + " " + \
                spec.get("LeafNodeText", "")
            state = (spec.get("State") or "").lower()
            for r in selected:
                key = r["id"].split("/")[-1].replace("_", " ")
                if key[:40] and key[:40] in text:
                    r["status"] = "pass" if state == "passed" else state or "fail"
    for row in selected:
        if row["status"] == "pending":
            row["status"], row["msg"] = "error", "no ginkgo result"


# --------------------------------------------------------------------------
# reports
# --------------------------------------------------------------------------

FAIL_STATUSES = {"fail", "error", "xpass"}


def write_reports(rows, report_dir, mode_label):
    report_dir.mkdir(parents=True, exist_ok=True)
    by_kind, by_area = {}, {}
    for r in rows:
        by_kind.setdefault(r["kind"], {}).setdefault(r["status"], 0)
        by_kind[r["kind"]][r["status"]] += 1
        key = (r["kind"], r["area"])
        by_area.setdefault(key, {}).setdefault(r["status"], 0)
        by_area[key][r["status"]] += 1
    summary = {
        "mode": mode_label,
        "total": len(rows),
        "byKind": {k: dict(v) for k, v in sorted(by_kind.items())},
    }
    (report_dir / "report.json").write_text(json.dumps(
        {"summary": summary, "byArea": {"%s/%s" % k: dict(v)
                                        for k, v in sorted(by_area.items())},
         "results": [dict(r) for r in rows]}, indent=1))
    _write_junit(rows, report_dir / "junit.xml")
    lines = ["run-all %s — %d cases" % (mode_label, len(rows)), ""]
    lines.append("%-10s %5s %5s %5s %5s %5s %5s" %
                 ("KIND", "TOTAL", "PASS", "FAIL", "ERROR", "XFAIL", "SKIP"))
    for kind, counts in sorted(by_kind.items()):
        lines.append("%-10s %5d %5d %5d %5d %5d %5d" % (
            kind, sum(counts.values()), counts.get("pass", 0),
            counts.get("fail", 0), counts.get("error", 0),
            counts.get("xfail", 0), counts.get("skip", 0)))
    text = "\n".join(lines)
    (report_dir / "summary.txt").write_text(text + "\n")
    print(text)
    print("reports:", report_dir / "report.json", report_dir / "junit.xml")
    failed = sum(1 for r in rows if r["status"] in FAIL_STATUSES)
    return 1 if failed else 0


def _write_junit(rows, path):
    out = ['<?xml version="1.0" encoding="UTF-8"?>', "<testsuites>"]
    by_kind = {}
    for r in rows:
        by_kind.setdefault(r["kind"], []).append(r)
    for kind, rs in sorted(by_kind.items()):
        fails = sum(1 for r in rs if r["status"] in FAIL_STATUSES)
        out.append('  <testsuite name=%s tests="%d" failures="%d">'
                   % (sax.quoteattr(kind), len(rs), fails))
        for r in rs:
            out.append('    <testcase classname=%s name=%s time="%.3f">'
                       % (sax.quoteattr("%s/%s" % (kind, r["area"])),
                          sax.quoteattr(r["id"]), r["ms"] / 1000.0))
            if r["status"] in FAIL_STATUSES:
                out.append("      <failure>%s</failure>"
                           % sax.escape("%s: %s" % (r["status"], r["msg"])))
            elif r["status"] in ("skip", "xfail"):
                out.append("      <skipped/>")
            out.append("    </testcase>")
        out.append("  </testsuite>")
    out.append("</testsuites>")
    path.write_text("\n".join(out))


# --------------------------------------------------------------------------
# main
# --------------------------------------------------------------------------

def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--list", action="store_true",
                    help="enumerate all cases and exit")
    ap.add_argument("--only", action="append", default=[],
                    help="substring filter on the case id (repeatable, comma-sep)")
    ap.add_argument("--area", action="append", default=[],
                    help="exact area filter (repeatable)")
    ap.add_argument("--kind", action="append", default=[],
                    help="suite kind: %s (repeatable)" % ",".join(KINDS))
    ap.add_argument("--engine", action="append", default=[],
                    help="journey engine filter (repeatable)")
    ap.add_argument("--console", action="store_true",
                    help="include the Playwright console suites (need node)")
    ap.add_argument("--report-dir", default=str(STRESS / "reports" /
                                                 ("run-all-%s" % time.strftime("%Y%m%d-%H%M%S"))))
    ap.add_argument("--dry-run", action="store_true",
                    help="print the adapter commands instead of running")
    args = ap.parse_args(argv)

    kinds = [k for a in args.kind for k in a.split(",")] or list(KINDS)
    for k in kinds:
        if k not in KINDS:
            raise SystemExit("error: unknown kind %r (use %s)" % (k, ",".join(KINDS)))
    if "console" in kinds and not args.console:
        kinds.remove("console")  # console cases run only on request
    if not kinds:
        raise SystemExit("error: nothing to run (console needs --console)")

    rows = []
    for kind in kinds:
        rows.extend(LISTERS[kind]())
    if args.only:
        subs = [s for a in args.only for s in a.split(",") if s]
        rows = [r for r in rows if any(s in r["id"] for s in subs)]
    if args.area:
        areas = {a for grp in args.area for a in grp.split(",") if a}
        rows = [r for r in rows if r["area"] in areas]
    if args.engine:
        engines = {e for grp in args.engine for e in grp.split(",") if e}
        rows = [r for r in rows if r["kind"] != "journey" or r["engine"] in engines]
    if not rows:
        raise SystemExit("error: selection matches no case")

    if args.list:
        for r in rows:
            print("%-8s %-58s %-12s %-12s %s"
                  % (r["kind"], r["id"], r["area"], r["engine"], r["title"]))
        print("\n%d cases (kinds: %s)" % (len(rows), ",".join(sorted(kinds))))
        return 0

    report_dir = Path(args.report_dir)
    report_dir.mkdir(parents=True, exist_ok=True)
    for kind in kinds:
        sel = [r for r in rows if r["kind"] == kind]
        if not sel:
            continue
        if kind == "bash":
            run_bash(sel, report_dir, args.dry_run)
        elif kind == "journey":
            run_journeys(sel, report_dir, args.engine or None, args.dry_run)
        elif kind == "console":
            run_console(sel, report_dir, args.dry_run)
        elif kind == "e2e":
            run_e2e(sel, report_dir, args.dry_run)
    return write_reports(rows, report_dir, "dry-run" if args.dry_run else "run")


if __name__ == "__main__":
    sys.exit(main())
