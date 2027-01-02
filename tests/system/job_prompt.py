#!/usr/bin/env python3
# Copyright Contributors to the kubeadp project
"""Prints the instructions for a job that writes tests: job_prompt.py <group>...

The groups are those of model/scenario_lines.py. The rules come from RULES.md,
the open lines from the tables, so the text is never older than the code."""
import re
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path[:0] = [str(HERE / p) for p in ("model", "runner", ".")]
sys.path.insert(1, str(HERE.parent / "coverage"))

import contract  # noqa: E402
import scenario_lines  # noqa: E402

GATES = """Before every commit, all three must pass:
  python3 -m unittest discover -s tests/system/runner -p 'test_*.py'
  python3 tests/system/runner/lint.py
  python3 tests/system/runner/run.py --self-proof --only <ids you changed> --workdir <a folder of yours>
Never run the self-proof of all cases in the pod, and one of these commands at a
time: the agents share one node. The supervisor runs all cases at the merge.
Commit every step in your worktree (signed off, conventional). You have no access
to the test cluster: the supervisor runs the cases there and returns the results.
What only the cluster can prove may be written, and is marked as such.

Report: what is proven, what is open and why, with numbers; defects of the
product with their evidence. Say what you did not do. Do not move the task."""


def rules() -> str:
    rows = re.findall(r"^\| (\d+) \| (.+?) \| `", (HERE / "RULES.md").read_text(), re.M)
    return "\n".join("%s. %s" % (n, text.replace("\\|", "|")) for n, text in rows)


def questions() -> str:
    text = (HERE / "RULES.md").read_text()
    return text.split("## Questions a program cannot answer")[1].split("\n## ")[0].strip()


def open_lines(group: str) -> list:
    found = [(dims, lines) for area, dims, lines in scenario_lines.GROUPS if area == group]
    if not found:
        raise SystemExit("no group %r; groups: %s" % (group, ", ".join(a for a, _, _ in scenario_lines.GROUPS)))
    dims, lines = found[0]
    names = [d[0] for d in dims]
    out = []
    for line in lines:
        key = "%s: %s" % (group, line)
        if key not in contract.SCENARIOS:
            out.append("- %s" % line)
        elif key in contract.UNPROVEN:
            out.append("- %s (open part: %s)" % (line, contract.UNPROVEN[key]))
        elif contract.ignored_dimensions(key, names):
            out.append("- %s (ignores: %s)" % (line, ", ".join(contract.ignored_dimensions(key, names))))
    return ["%s, for each %s:" % (group, " x ".join(names) or "cluster")] + (out or ["- nothing open"])


def main(groups: list) -> None:
    contract.load()
    print("Rules (tests/system/RULES.md, enforced by code):\n" + rules())
    print("\n" + questions())
    for group in groups:
        print("\nOpen lines of " + "\n".join(open_lines(group)))
    print("\n" + GATES)


if __name__ == "__main__":
    main(sys.argv[1:])
