#!/usr/bin/env python3
"""gen-moved.py — regenerate tests/stress/MOVED.md.

MOVED.md is the working ledger of the stress-test unification: every old
case (bash case_* function, Playwright test, e2e ginkgo It) with its area,
what it checks, its check count, and the new case that replaces it. The
new-case column is filled exclusively from the `replaces=[...]` field of
the journey CaseSpec — never by hand. An old case is deleted only in the
commit that adds its proven replacement; the orchestrator compares this
list, so regenerate after every move.

The program fails (exit 1) when a `replaces` entry names an old case that
does not exist, or when an old case disappeared from the suites without a
replacement naming it.

`checks` counts what the case COMPARES, not the assert keywords: every
direct assert call counts 1, and a call of a shared helper counts the
assertions inside that helper (transitively), multiplied by the size of
the for-loop the call site sits in — a lost comparison stays visible.

The move order at the bottom proposes the portions: biggest areas first,
at most 40 old bash cases per portion, console/e2e after the bash areas
(they need node / the Kind cluster). Reorder deliberately — the numbers
here are a starting proposal, not a promise.

Usage: python3 tests/stress/gen-moved.py
"""

from __future__ import annotations

import re
import sys
from pathlib import Path

REPO = Path(__file__).resolve().parents[2]
STRESS = REPO / "tests" / "stress"
OUT = STRESS / "MOVED.md"
MAX_PER_PORTION = 40

BASH_ASSERTS = ("assert_eq", "assert_ne", "assert_contains",
                "assert_not_contains", "assert_http_status",
                "assert_http_in", "assert_jq", "fail_case")
ASSERT_RE = re.compile(r"\b(%s)\b" % "|".join(BASH_ASSERTS))
FUNC_RE = re.compile(r"^(?:function\s+)?([A-Za-z_][A-Za-z0-9_-]*)\s*\(\)\s*\{")
FOR_RE = re.compile(r'^\s*for\s+\w+\s+in\s+(.+?);?\s*do\b')
ARR_RE = re.compile(r'^(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)=\(\s*$')
TOKEN_RE = re.compile(r'"([^"]*)"|\'([^\']*)\'|([^\s"\'])+')


def _sh_functions(paths):
    """{name: [body lines]} from shell files (name() { ... } until ^})."""
    funcs = {}
    for path in paths:
        lines = path.read_text().splitlines()
        cur = None
        for line in lines:
            m = FUNC_RE.match(line)
            if m and cur is None:
                cur = (m.group(1), [])
                continue
            if cur is not None:
                if re.match(r"^\}", line):
                    funcs[cur[0]] = cur[1]
                    cur = None
                else:
                    cur[1].append(line)
    return funcs


def _array_size(body, var):
    """Element count of `VAR=( ... )` defined in body, else 0."""
    for i, line in enumerate(body):
        m = ARR_RE.match(line)
        if not m or m.group(1) != var:
            continue
        count = 0
        for l2 in body[i:]:
            content = re.sub(r"#.*$", "", l2)
            if l2 is not line:
                if re.match(r"^\)", l2):
                    break
                content = l2
            if ")" in content and l2 is not line:
                content = content[:content.index(")")]
            count += len([t for t in TOKEN_RE.finditer(content)
                          if (t.group(1) or t.group(2) or t.group(3))])
            if l2 is not line and re.match(r"^\)", l2):
                break
        return count
    return 0


def _loop_mult(body, idx, cache):
    """Multiplier of the for-loops that enclose body line idx."""
    mult = 1
    depth_start = None
    for i, line in enumerate(body):
        if i > idx and depth_start is None:
            break
        m = FOR_RE.match(line)
        if m:
            size = 0
            spec = m.group(1)
            am = re.search(r'\$\{!?(\w+)\[@\]\}', spec)
            if am:
                key = (id(body), am.group(1))
                if key not in cache:
                    cache[key] = _array_size(body, am.group(1))
                size = cache[key]
            else:
                inner = spec.strip()
                if inner.startswith("("):
                    inner = inner[1:inner.rindex(")")] if ")" in inner else inner[1:]
                size = len([t for t in TOKEN_RE.finditer(inner)
                            if (t.group(1) or t.group(2) or t.group(3))])
            if size <= 0:
                size = 1
            # find the matching done for this for
            j = i
            depth = 0
            end = len(body)
            while j < len(body):
                if FOR_RE.match(body[j]):
                    depth += 1
                elif re.match(r"^\s*done\b", body[j]):
                    depth -= 1
                    if depth == 0:
                        end = j
                        break
                j += 1
            if i <= idx <= end:
                mult *= size
    return mult


def _body_checks(body, funcs, visited, cache):
    """Assert comparisons in body: direct asserts + helper bodies (recursed),
    each weighted by the enclosing for-loop size."""
    total = 0
    for i, line in enumerate(body):
        clean = re.sub(r"#.*$", "", line)
        for m in ASSERT_RE.finditer(clean):
            total += _loop_mult(body, i, cache)
        for fm in re.finditer(r"\b([A-Za-z_][A-Za-z0-9_-]*)\b", clean):
            name = fm.group(1)
            if name in funcs and name not in visited and name not in BASH_ASSERTS:
                sub = funcs[name]
                if any(ASSERT_RE.search(re.sub(r"#.*$", "", l2)) or
                       any(n2 in funcs and n2 not in visited
                           for n2 in re.findall(r"\b([A-Za-z_][A-Za-z0-9_-]*)\b",
                                                re.sub(r"#.*$", "", l2)))
                       for l2 in sub):
                    total += _body_checks(sub, funcs, visited | {name}, cache)
    return total


def _checks(case_body, funcs, cache):
    return _body_checks(case_body, funcs, set(), cache)


def _journey_replacements():
    """{old case id: [new journey case ids]} from CaseSpec.replaces."""
    runner = REPO / "tests" / "system" / "runner"
    sys.path.insert(0, str(runner))
    try:
        import run  # noqa: PLC0415 (stdlib-only frame; lazy import)
        modules = run.load_journeys()
    finally:
        sys.path.pop(0)
    replace_map = {}
    for mod in modules:
        for cs in getattr(mod, "CASES", []):
            for old in getattr(cs, "replaces", []) or []:
                replace_map.setdefault(old, []).append(cs.case_id)
    return replace_map


def bash_cases(funcs):
    """[(cid, area, desc, checks)] from tests/stress/cases/*.sh."""
    rows = []
    for path in sorted((STRESS / "cases").glob("*.sh")):
        lines = path.read_text().splitlines()
        for i, line in enumerate(lines):
            m = re.match(r"^(case_[a-z0-9_]+)\(\)\s*\{", line)
            if not m:
                continue
            cid = m.group(1)
            desc = ""
            if i > 0 and lines[i - 1].lstrip().startswith("#"):
                desc = lines[i - 1].lstrip("# \t").strip()
            body = []
            for l2 in lines[i + 1:]:
                if re.match(r"^\}", l2):
                    break
                body.append(l2)
            rows.append((cid, cid.split("_")[1], desc, _checks(body, funcs, {})))
    return rows


def playwright_a():
    """[(id, area, desc, checks)] for tests/system/ui spec tests."""
    rows = []
    for spec in sorted((REPO / "tests" / "system" / "ui" / "tests").glob("*.spec.js")):
        stem = spec.stem
        area = stem.split("-", 1)[0] if re.match(r"\d", stem) else stem
        lines = spec.read_text().splitlines()
        starts = []
        for i, line in enumerate(lines):
            m = re.match(r"\s*test\(\s*['\"]([^'\"]+)['\"]", line)
            if m:
                starts.append((i, m.group(1)))
        if not starts:
            rows.append(("ui-a/" + stem, area, stem, 0))
            continue
        for n, (i, title) in enumerate(starts):
            end = starts[n + 1][0] if n + 1 < len(starts) else len(lines)
            body = "\n".join(lines[i:end])
            checks = body.count("expect(")
            rows.append(("ui-a/%s/%s" % (stem, title), area,
                         "%s: %s" % (stem, title), checks))
    return rows


def playwright_b():
    """[(id, area, desc, checks)] for tests/ui section tests."""
    rows = []
    for section in sorted((REPO / "tests" / "ui" / "src" / "sections").glob("*.js")):
        body = section.read_text()
        checks = body.count("expect(") + len(re.findall(r"\bh\.\w+\(", body))
        rows.append(("ui-b/" + section.stem, section.stem,
                     "section test %s" % section.stem, checks))
    return rows


def e2e_cases():
    """[(id, area, desc, checks)] for the ginkgo It() cases."""
    rows = []
    for path in sorted((REPO / "e2e").glob("*_test.go")):
        lines = path.read_text().splitlines()
        label = path.stem.replace("_test", "")
        its = []
        for i, line in enumerate(lines):
            m = re.search(r'Describe\(\s*"([^"]+)"', line)
            if m:
                lm = re.search(r"Label\(Label(\w+)\)", line)
                if lm:
                    label = lm.group(1).lower()
            for m in re.finditer(r'It\(\s*"([^"]+)"', line):
                its.append((i, m.group(1)))
        for n, (i, title) in enumerate(its):
            end = its[n + 1][0] if n + 1 < len(its) else len(lines)
            body = "\n".join(lines[i:end])
            checks = body.count("Expect(")
            rows.append(("e2e/%s/%s" % (label, title), label,
                         "%s: %s" % (path.stem, title), checks))
    return rows


def move_order(areas):
    """[[area,...]] — portions of at most MAX_PER_PORTION old cases."""
    portions, cur, size = [], [], 0
    for area, count in areas:
        if size and size + count > MAX_PER_PORTION:
            portions.append(cur)
            cur, size = [], 0
        cur.append(area)
        size += count
    if cur:
        portions.append(cur)
    return portions


def _previous_old_cases():
    """Old-case ids listed in the previously generated MOVED.md."""
    if not OUT.exists():
        return set()
    ids = set()
    for line in OUT.read_text().splitlines():
        m = re.match(r"^\| `([^`]+)`\s*\|", line)
        if m:
            ids.add(m.group(1))
    return ids


def main():
    sh_paths = (list((STRESS / "cases").glob("*.sh"))
                + list((STRESS / "lib").glob("*.sh"))
                + list((REPO / "tests" / "lib").glob("*.sh")))
    funcs = _sh_functions(sh_paths)
    bash = bash_cases(funcs)
    ui_a = playwright_a()
    ui_b = playwright_b()
    e2e = e2e_cases()
    if not bash or not e2e:
        sys.exit("error: enumeration found no cases")

    all_old = ({cid for cid, _, _, _ in bash}
               | {r[0] for r in ui_a} | {r[0] for r in ui_b}
               | {r[0] for r in e2e})
    replace_map = _journey_replacements()

    # a replaces entry must name an old case that exists
    unknown = sorted(old for old in replace_map if old not in all_old)
    if unknown:
        sys.exit("error: replaces names unknown old case(s): %s"
                 % ", ".join(unknown))
    # an old case may only disappear together with its replacement
    gone = sorted(_previous_old_cases() - all_old)
    orphaned = [old for old in gone if old not in replace_map]
    if orphaned:
        sys.exit("error: old case(s) removed without a replacement: %s"
                 % ", ".join(orphaned))

    areas = {}
    for _, area, _, _ in bash:
        areas[area] = areas.get(area, 0) + 1
    # biggest first: shared object families (crds, rest) move before the
    # feature areas that lean on them
    ordered = sorted(areas.items(), key=lambda kv: (-kv[1], kv[0]))
    portions = move_order(ordered)

    out = ["<!-- generated by tests/stress/gen-moved.py — regenerate, do not edit -->",
           "", "# MOVED — stress-test unification ledger", "",
           "Every old case with its area, what it checks, its comparison",
           "count and the new journey case that replaces it (from the",
           "`replaces=[...]` field of the journey's CaseSpec, never by hand).",
           "An old case is deleted only in the commit that adds its proven",
           "replacement; the orchestrator compares this list. Regenerate",
           "with `python3 tests/stress/gen-moved.py` after a move.", "",
           "Counts: %d bash cases, %d dashboard-ui tests, %d console-ui sections,"
           % (len(bash), len(ui_a), len(ui_b)),
           "%d e2e ginkgo cases. `checks` counts what the case compares:" % len(e2e),
           "direct assert calls plus the assertions inside called helpers",
           "(transitively), each weighted by the enclosing for-loop size —",
           "so each valid or refused value of a table-driven case counts.", ""]

    def table(title, rows):
        out.append("## %s" % title)
        out.append("")
        out.append("| old case | area | what it checks | checks | new case |")
        out.append("|---|---|---|---:|---|")
        for cid, area, desc, checks in rows:
            desc = desc.replace("|", "\\|")
            new = ", ".join("`%s`" % n for n in replace_map.get(cid, []))
            out.append("| `%s` | %s | %s | %d | %s |" % (cid, area, desc, checks, new))
        out.append("")

    table("bash suite (tests/stress/cases)", bash)
    table("dashboard UI (tests/system/ui, Playwright)", ui_a)
    table("console UI (tests/ui, Playwright sections)", ui_b)
    table("e2e (Go ginkgo)", e2e)

    out.append("## Move order (proposal)")
    out.append("")
    out.append("Biggest areas first, at most %d old bash cases per portion;" % MAX_PER_PORTION)
    out.append("console and e2e move after the bash areas (node / Kind cluster).")
    out.append("")
    out.append("| portion | areas | old cases |")
    out.append("|---|---|---:|")
    for i, portion in enumerate(portions, 1):
        total = sum(areas[a] for a in portion)
        out.append("| %d | %s | %d |" % (i, ", ".join(portion), total))
    out.append("| %d | dashboard UI tests | %d |"
               % (len(portions) + 1, len(ui_a)))
    out.append("| %d | console UI sections | %d |" % (len(portions) + 2, len(ui_b)))
    out.append("| %d | e2e ginkgo cases | %d |" % (len(portions) + 3, len(e2e)))
    out.append("")
    OUT.write_text("\n".join(out))
    print("wrote %s (%d bash + %d ui-a + %d ui-b + %d e2e rows)"
          % (OUT, len(bash), len(ui_a), len(ui_b), len(e2e)))


if __name__ == "__main__":
    main()
