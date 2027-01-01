#!/usr/bin/env python3
"""The complete list of what the stress test covers and has to cover.

    python3 tests/system/catalogue.py            # totals per kind
    python3 tests/system/catalogue.py --write F  # every entry as a TSV file
    python3 tests/system/catalogue.py --state DIR ... [--strict] [--open]

Two parts: points (what has to be proven; one universe, one place --
coverage.py builds it from the product sources, the console source, the
command line source and model/scenario_lines.py) and tests (every case that
exists in any suite). The state of a point comes from the records of real
runs, see coverage.py.

The --state mode prints the ONE table of the whole universe: the points
and the present tests, each counted once, in four states:

  passed      a point: a passing real run proved it (the bar of
              coverage.py); a test: its latest run passed
  failed      a point: a present case proves it, but the latest run of it
              did not pass; a test: its latest run failed
  never run   a point: no present case proves it; a test: no run report
  open        a point: applied (carried and stored, the effect not shown
              by a passing run) or excepted (a documented reason)

The folders given are read for the records and reports of tests/system
(surfaces/*.json and system-*.json; self-proof runs do not count), the
report.json of tests/stress, the Playwright results.json of tests/system/ui
and tests/ui and the junit XML of e2e. The cases that only carry
points (the scenarios J606, the worlds J19-W) are no tests of their own. The total is the one
number; --strict exits 1 while anything is not passed, --open lists every
not-passed point and every failed test with its reason.
"""
from __future__ import annotations

import argparse
import json
import re
import sys
import xml.etree.ElementTree as ET
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
for p in ("tests/system", "tests/coverage", "tests/system/model"):
    sys.path.insert(0, str(ROOT / p))


def points() -> dict[str, list[str]]:
    """Every point to prove, by kind label (coverage.py is the one place)."""
    import contextlib
    import io

    # Loading the product sources prints notes; the catalogue is data.
    with contextlib.redirect_stdout(io.StringIO()), \
            contextlib.redirect_stderr(io.StringIO()):
        import coverage as c
        u = c.universe()
    return {label: list(u[kind]) for _k, kind, label in c.KINDS}


def journeys() -> list[str]:
    """Every case of the journeys with each engine it runs on."""
    sys.path.insert(0, str(ROOT / "tests/system/runner"))
    import run
    return ["%s %s: %s" % (c.case_id, e, c.title) for m in run.load_journeys()
            for c in m.CASES for e in c.engines]


def tests() -> dict[str, list[str]]:
    def grep(glob: str, rx: str) -> list[str]:
        return ["%s: %s" % (f.relative_to(ROOT).as_posix(), next(g for g in m.groups() if g))
                for f in sorted(ROOT.glob(glob))
                for m in re.finditer(rx, f.read_text(), re.M)]
    return {
        "journeys (tests/system/journeys)": journeys(),
        "bash cases (tests/stress)": grep("tests/stress/cases/*.sh", r"^(case_\w+)\(\)"),
        "console, real cluster (tests/system/ui)": grep("tests/system/ui/tests/*.js", r"^\s*test\(\s*[\"'`]([^\"'`]+)"),
        "console, visual (tests/ui)": [f.stem for f in sorted((ROOT / "tests/ui/src/sections").glob("*.js"))],
        "e2e": grep("e2e/*.go", r"\bIt\(\"([^\"]+)"),
    }


# --state: the one table of points and present tests.


def _journey_ids() -> dict[tuple[str, str], str]:
    """(case id, engine) -> the id of that test row."""
    sys.path.insert(0, str(ROOT / "tests/system/runner"))
    import run
    ids = {}
    for m in run.load_journeys():
        for c in m.CASES:
            # A scenario and a world only carry points; counted as points.
            if c.case_id.startswith(("J606-", "J19-W")):
                continue
            for e in c.engines:
                ids[(c.case_id, e)] = "%s %s: %s" % (c.case_id, e, c.title)
    return ids


def _system_runs(paths: list[Path]) -> dict[tuple[str, str], tuple[str, str]]:
    """The latest run of each (case, engine): (status, mode).

    Reads the run reports system-<mode>-<stamp>.json; self-proof runs are
    the fault-injected stub and never count. The latest stamp wins."""
    latest: dict[tuple[str, str], tuple[str, str, str]] = {}
    for f in sorted(f for p in paths for f in p.rglob("system-*.json")):
        if "self-proof" in f.name:
            continue
        m = re.match(r"system-(.+)-(\d{8}-\d{6})\.json", f.name)
        mode, ts = (m.group(1), m.group(2)) if m else ("", "")
        for r in json.loads(f.read_text()).get("results", []):
            key = (r.get("case"), r.get("engine"))
            if not key[0] or key[1] is None:
                continue
            if key not in latest or ts >= latest[key][0]:
                latest[key] = (ts, r.get("status") or "error", mode)
    return {k: (v[1], v[2]) for k, v in latest.items()}


def _stress_runs(paths: list[Path]) -> dict[str, tuple[str, str]]:
    """case id -> (state, reason) from the tests/stress report.json."""
    st: dict[str, tuple[str, str]] = {}
    for p in paths:
        f = p / "report.json"
        if not f.exists():
            continue
        for c in json.loads(f.read_text()).get("cases", []):
            cid, s = c.get("id"), c.get("status")
            msg = (c.get("message") or "").strip()
            if s in ("pass", "xpass"):
                st[cid] = ("passed", "")
            elif s == "xfail":
                st[cid] = ("failed", "xfail (known defect) %s" % msg)
            elif s == "skip":
                st[cid] = ("never run", "skipped %s" % msg)
            else:
                st[cid] = ("failed", msg)
    return st


def _pw_specs(data: dict) -> dict[str, list[dict]]:
    """file -> specs of a Playwright results.json (nested describes included)."""
    acc: dict[str, list[dict]] = {}

    def rec(suite: dict, file: str) -> None:
        for sp in suite.get("specs", []):
            acc.setdefault(file, []).append(sp)
        for sub in suite.get("suites", []):
            rec(sub, file)

    for s in data.get("suites", []):
        rec(s, s.get("file") or s.get("title") or "")
    return acc


def _playwright_runs(paths: list[Path]) -> dict[str, tuple[str, str]]:
    """test id -> (state, reason) from the Playwright results.json files.

    A results.json is assigned to the suite whose file set it matches:
    the console tests by spec file, the visual tests by section name."""
    real_files = {}
    for e in tests()["console, real cluster (tests/system/ui)"]:
        f = e.split(": ", 1)[0]
        real_files[Path(f).name] = f
    visual = set(tests()["console, visual (tests/ui)"])
    st: dict[str, tuple[str, str]] = {}
    for p in paths:
        f = p / "results.json"
        if not f.exists():
            continue
        for file, specs in _pw_specs(json.loads(f.read_text())).items():
            base = Path(file).name
            if base in real_files:
                for sp in specs:
                    st["%s: %s" % (real_files[base], sp.get("title"))] = (
                        "passed" if sp.get("ok") else "failed", "")
            elif Path(base).stem in visual:
                ok = [bool(sp.get("ok")) for sp in specs]
                if ok and all(ok):
                    st[Path(base).stem] = ("passed", "")
                elif ok:
                    st[Path(base).stem] = ("failed",
                                           "%d of %d spec(s) failed"
                                           % (sum(1 for o in ok if not o), len(ok)))
    return st


def _junit_runs(paths: list[Path]) -> dict[str, tuple[str, str]]:
    """testcase name -> (state, reason) from junit XML files."""
    st: dict[str, tuple[str, str]] = {}
    for p in paths:
        for f in sorted(p.glob("*.xml")):
            try:
                root = ET.parse(f).getroot()
            except ET.ParseError:
                continue
            for tc in root.iter("testcase"):
                bad = tc.find("failure")
                if bad is None:
                    bad = tc.find("error")
                if tc.find("skipped") is not None:
                    st[tc.get("name") or ""] = ("never run", "skipped")
                elif bad is not None:
                    st[tc.get("name") or ""] = ("failed",
                                                bad.get("message") or "")
                else:
                    st[tc.get("name") or ""] = ("passed", "")
    return st


def state(folders: list[str], exceptions: str,
          strict: bool, open_list: bool) -> int:
    import contextlib
    import io

    with contextlib.redirect_stdout(io.StringIO()), \
            contextlib.redirect_stderr(io.StringIO()):
        import coverage as c
        uni = c.universe()

    paths = [Path(f) for f in folders]
    missing = [str(p) for p in paths if not p.exists()]
    if missing:
        print("error: no such folder: %s" % ", ".join(missing))
        return 1

    # No second way to count: the universe has no duplicate point.
    for _k, kind, label in c.KINDS:
        s = uni.get(kind, [])
        if len(set(s)) != len(s):
            print("error: duplicate point in %s" % label)
            return 1

    covered, applied, _used, _usage, counted, _sk = c.load_records(paths, "real")
    # Self-proof runs are the fault-injected stub: they count nowhere.
    rep_files = sorted(f for p in paths for f in p.rglob("system-*.json")
                       if "self-proof" not in f.name)
    _passed, failed = c.load_reports(rep_files)
    exc = c.load_exceptions(exceptions)
    for kind, table in exc.items():
        for surface in (table or {}):
            if surface not in uni.get(kind, ()):
                print("error: unknown excepted point %s %s" % (kind, surface))
                return 1
    if counted == 0:
        print("warning: no real-mode records found in %s" % ", ".join(folders))

    # The points: the bar is a passing REAL run (coverage.py's).
    rows: list[tuple[str, int, int, int, int, int]] = []
    open_points: list[tuple[str, str, str]] = []
    failed_tests: list[tuple[str, str, str]] = []
    ids_seen: dict[str, str] = {}
    n_pts = n_ppt = n_pfail = n_pnorun = n_popen = 0

    def check_id(tid: str, label: str) -> None:
        if tid in ids_seen:
            raise SystemExit("error: test id counted twice: %r (%s and %s)"
                             % (tid, ids_seen[tid], label))
        ids_seen[tid] = label

    for _k, kind, label in c.KINDS:
        surfaces = uni.get(kind, [])
        npass = nfail = nnorun = nopn = 0
        for s in surfaces:
            if c.covered_of(kind, s, covered.get(kind, set())):
                npass += 1
                continue
            if (exc.get(kind) or {}).get(s):
                nopn += 1
                open_points.append((label, s, "excepted: %s" % exc[kind][s]))
            elif s in failed.get(kind, {}):
                nfail += 1
                cases = sorted("%s/%s" % cc for cc in failed[kind][s])
                open_points.append((label, s, "not passed: %s" % ", ".join(cases)))
            elif c.covered_of(kind, s, applied.get(kind, set())):
                nopn += 1
                open_points.append((label, s, "applied"))
            else:
                nnorun += 1
                open_points.append((label, s, "no case"))
        rows.append(("point %s" % label, len(surfaces), npass, nfail,
                     nnorun, nopn))
        n_pts += len(surfaces)
        n_ppt += npass
        n_pfail += nfail
        n_pnorun += nnorun
        n_popen += nopn

    # The present tests, one row per suite, each test counted once.
    jids = _journey_ids()
    jstate = _system_runs(paths)
    sstate = _stress_runs(paths)
    pwstate = _playwright_runs(paths)
    jstate2 = _junit_runs(paths)
    all_tests = tests()

    def test_row(label: str, ids: list[str],
                 lookup: dict[str, tuple[str, str]]) -> None:
        n = npass = nfail = nnorun = 0
        for tid in ids:
            check_id(tid, label)
            st, reason = lookup.get(tid, ("never run", ""))
            n += 1
            if st == "passed":
                npass += 1
            elif st == "failed":
                nfail += 1
                failed_tests.append((label, tid, reason))
            else:
                nnorun += 1
        rows.append(("test %s" % label, n, npass, nfail, nnorun, 0))

    jlookup = {tid: (("passed" if st == "pass" else "failed"), "run %s" % md)
               for (cid, eng), (st, md) in jstate.items()
               for tid in [jids.get((cid, eng))] if tid}
    test_row("journeys (tests/system/journeys)", list(jids.values()), jlookup)
    test_row("bash cases (tests/stress)",
             all_tests["bash cases (tests/stress)"],
             {tid: sstate.get(tid.split(": ", 1)[1], ("never run", ""))
              for tid in all_tests["bash cases (tests/stress)"]})
    test_row("console, real cluster (tests/system/ui)",
             all_tests["console, real cluster (tests/system/ui)"],
             {tid: pwstate.get(tid, ("never run", ""))
              for tid in all_tests["console, real cluster (tests/system/ui)"]})
    test_row("console, visual (tests/ui)",
             all_tests["console, visual (tests/ui)"],
             {tid: pwstate.get(tid, ("never run", ""))
              for tid in all_tests["console, visual (tests/ui)"]})
    e2e = all_tests["e2e"]
    test_row("e2e", e2e,
             {tid: jstate2.get(tid.split(": ", 1)[1], ("never run", ""))
              for tid in e2e})

    trows = rows[len(c.KINDS):]
    total = n_pts + sum(r[1] for r in trows)
    passed = n_ppt + sum(r[2] for r in trows)
    failed_n = n_pfail + sum(r[3] for r in trows)
    norun = n_pnorun + sum(r[4] for r in trows)
    opn = n_popen + sum(r[5] for r in trows)

    print("one table: points and present tests "
          "(point bar: a passing real run; %d record file(s))" % counted)
    print("%-52s %7s %7s %7s %10s %7s"
          % ("part", "total", "passed", "failed", "never run", "open"))
    for label, t_, p_, f_, r_, o_ in rows:
        print("%-52s %7d %7d %7d %10d %7d" % (label, t_, p_, f_, r_, o_))
    print("%-52s %7d %7d %7d %10d %7d"
          % ("TOTAL", total, passed, failed_n, norun, opn))
    print("passed: %d of %d (%.2f%%)" % (passed, total,
                                         100.0 * passed / total if total else 0.0))

    if open_list:
        for label, s, reason in open_points:
            print("OPEN %s %s [%s]" % (label, s, reason))
        for label, tid, reason in failed_tests:
            print("FAILED %s %s%s" % (label, tid,
                                      (": " + reason) if reason else ""))

    if strict and passed != total:
        print("state: OPEN (%d of %d not passed)" % (total - passed, total))
        return 1
    print("state: COMPLETE" if passed == total else "state: open")
    return 0


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--write")
    ap.add_argument("--state", nargs="+", metavar="DIR",
                    help="the record and report folders: the one table of "
                         "points and present tests with their state")
    ap.add_argument("--strict", action="store_true",
                    help="with --state: exit 1 while anything is not passed")
    ap.add_argument("--open", action="store_true",
                    help="with --state: list the not-passed points and the "
                         "failed tests with their reason")
    a = ap.parse_args()
    if a.state:
        import coverage as c
        return state(a.state, c.DEFAULT_EXCEPTIONS, a.strict, a.open)
    parts = (("point", points()), ("test", tests()))
    for name, part in parts:
        print("%ss" % name)
        for k, v in part.items():
            print("  %-42s %6d" % (k, len(v)))
        print("  %-42s %6d" % ("total", sum(map(len, part.values()))))
    if a.write:
        with open(a.write, "w") as f:
            f.write("part\tkind\tentry\n")
            for name, part in parts:
                for k, v in part.items():
                    f.writelines("%s\t%s\t%s\n" % (name, k, " ".join(e.split())) for e in v)
    return 0


if __name__ == "__main__":
    sys.exit(main())
