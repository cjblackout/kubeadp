#!/usr/bin/env python3
"""The complete list of what the stress test covers and has to cover.

    python3 tests/system/catalogue.py            # totals per kind
    python3 tests/system/catalogue.py --write F  # every entry as a TSV file

Two parts: points (what has to be proven; read from the code, or a line of
model/scenarios.py) and tests (every case that exists in any suite). The state
of a point comes from the records of real runs, see coverage.py.
"""
from __future__ import annotations

import argparse
import contextlib
import io
import re
import sys
from itertools import combinations, product
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
for p in ("tests/system", "tests/coverage", "tests/system/model"):
    sys.path.insert(0, str(ROOT / p))

ROLES = ("nobody", "viewer", "operator", "admin")
DEVICES = ("desktop", "phone")
# Settings that change how a run is built; all allowed triples of their values.
CORE = ("engine", "hosts", "persistence", "sandbox", "sandbox-access",
        "access-of-run", "settings-source", "memory", "repository")
CONTROL = re.compile(r"<(button|input|textarea|select|[A-Z]\w*(?:Button|Select|Checkbox|Switch|Tabs?|Input|Dialog|Menu)|Select|Checkbox)\b")


def controls() -> list[str]:
    """Every control in the source of the console, by file and position."""
    out = []
    for f in sorted((ROOT / "ui/src").rglob("*.tsx")):
        rel = f.relative_to(ROOT / "ui/src").as_posix()
        if "__tests__" in rel or "mocks" in rel or ".test." in rel:
            continue
        seen: dict[str, int] = {}
        for m in CONTROL.finditer(f.read_text()):
            seen[m[1]] = seen.get(m[1], 0) + 1
            out.append("%s %s#%d" % (rel, m[1], seen[m[1]]))
    return out


def triples() -> list[str]:
    import dimensions as d
    dims = {x["name"]: ["%s=%s" % (x["name"], v["value"]) for v in x["values"]]
            for x in d.DIMENSIONS}
    bad = [frozenset(p) for p in d.forbidden_pairs()]
    return [" + ".join(c) for names in combinations(CORE, 3)
            for c in product(*[dims[n] for n in names])
            if not any(b <= set(c) for b in bad)]


def flags() -> list[str]:
    out = set()
    for f in (ROOT / "src/kubeadp-agent/src").rglob("*cli*.rs"):
        for m in re.finditer(r'long\s*=\s*"([a-z0-9-]+)"|#\[arg\([^)]*\blong\b(?!\s*=)[^)]*\)\]\s*(?:pub )?(\w+):', f.read_text()):
            out.add("--" + (m[1] or m[2].replace("_", "-")))
    return sorted(out)


def points() -> dict[str, list[str]]:
    import coverage as c
    import scenarios as s
    with contextlib.redirect_stderr(io.StringIO()), contextlib.redirect_stdout(io.StringIO()):
        u = c.universe()
    out = {label: list(u[kind]) for _k, kind, label in c.KINDS}
    routes, worker = u["rest"], u["worker"]
    fields = u["crd_field"]
    out["REST route x role"] = ["%s as %s" % x for x in product(routes, ROLES)]
    out["daemon route x refusal"] = ["%s with %s" % x for x in product(worker, ("no token", "the token of a run"))]
    out["field set in the console"] = list(fields)
    out["field changed on a live object"] = list(fields)
    out["control of the console x device"] = ["%s on %s" % x for x in product(controls(), DEVICES)]
    out["page x device x theme"] = ["%s on %s, %s" % x for x in product(u["dashboard"], DEVICES, ("light", "dark"))]
    out["page x role"] = ["%s as %s" % x for x in product(u["dashboard"], ROLES)]
    out["command x refusal"] = ["%s: %s" % x for x in product(u["cli"], ("no right", "no such object", "no server"))]
    out["option of the command line"] = flags()
    out["triples of core settings"] = triples()
    out["scenarios of use"] = s.scenarios()
    return out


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


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--write")
    a = ap.parse_args()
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
