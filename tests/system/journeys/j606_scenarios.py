"""Journey J606: every registered scenario of use, in every combination of its
dimensions.

The cases are generated: one per line of model/scenario_lines.py that has a function
(@contract.scenario in model/rows/) and per combination of the dimensions of its
group. The id names the area, the number of the line in the area and the
combination: J606-isolation-02-gvisor. The engine is the lane. A line counts
only when its function returns and names no unproven part; on a cluster,
NotClaimed fails the case.
"""

from __future__ import annotations

import itertools
import pathlib
import re
import sys

_SYSTEM_DIR = pathlib.Path(__file__).resolve().parents[1]
for _p in (_SYSTEM_DIR, _SYSTEM_DIR / "model", _SYSTEM_DIR / "runner"):
    if str(_p) not in sys.path:
        sys.path.insert(0, str(_p))

import contract as c
from framework import CaseSpec, _scenario_info

# These areas change the whole cluster or one of its services.
_SHARED = ("upgrade", "installation", "clean-up", "load", "fault of a part", "fault of a service",
           "fault of the cluster", "load")


def _run(line, dims):
    def run(ctx, engine):
        settings = dict(dims, engine=engine)
        kinds = {r.kind for r in c.ROWS.values()} | {"Agent", "Project", "Job", "AgentSession"}
        world = c.World(ctx, settings, {k: "scn-" + k.lower() for k in kinds})
        try:
            c.SCENARIOS[line](world)
        except c.NotClaimed as open_part:
            if ctx.env.mode == "real" or line.split(":")[0] not in c.CLUSTER_AREAS:
                ctx._fail("open", str(open_part))
                return
            # Offline this case only shows that the cluster is asked for.
            ctx.assert_eq("scenario.cluster-only", ctx.env.mode, "fake")
            return
        if line.startswith("fault of") and not world.notes.get("faults_seen"):
            ctx._fail("fault", "the scenario made no fault (world.fault)")
            return
        if line in c.UNPROVEN:
            return
        names = [name for name, _ in _dimensions(line)]
        if c.ignored_dimensions(line, names):
            return  # the run was good, but the line stays open for its dimensions
        ctx.scenario(line, **{name: settings[name] for name in names})
    return run


def _dimensions(line):
    return _scenario_info()[0][tuple(line.split(": ", 1))]


def _cases():
    c.load()
    numbers = {}
    for (area, text), dims in _scenario_info()[0].items():
        number = numbers[area] = numbers.get(area, 0) + 1
        line = "%s: %s" % (area, text)
        if line not in c.SCENARIOS:
            continue
        engines = next((list(v) for name, v in dims if name == "engine"), ["opencode"])
        others = [(name, v) for name, v in dims if name != "engine"]
        for values in itertools.product(*(v for _, v in others)):
            case_id = "-".join(re.sub(r"[^A-Za-z0-9.]+", "_", part) for part in
                               ("J606", area, "%02d" % number) + values)
            yield CaseSpec(
                case_id=case_id, journey="J606", engines=engines, shared=area in _SHARED,
                title=line, description="%s %s" % (line, dict(zip([n for n, _ in others], values))),
                run=_run(line, dict(zip([n for n, _ in others], values))))


CASES = list(_cases())
