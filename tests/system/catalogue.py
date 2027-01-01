#!/usr/bin/env python3
"""The complete list of what the stress test covers and has to cover.

    python3 tests/system/catalogue.py            # totals per kind
    python3 tests/system/catalogue.py --write F  # every entry as a TSV file

Two parts: points (what has to be proven; one universe, one place --
coverage.py builds it from the product sources, the console source, the
command line source and model/scenario_lines.py) and tests (every case that
exists in any suite). The state of a point comes from the records of real
runs, see coverage.py.
"""
from __future__ import annotations

import argparse
import re
import sys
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
