# Copyright Contributors to the kubeadp project
"""The field rows of the live area.

For every spec field this area owns that the operator carries to a delivered
place (:mod:`live_arrivals`), one :class:`contract.Row`: the two good values
and the bad one come from :mod:`live_values` (derived from the CRD schema), the
probe is the one for the field's place kind (:mod:`live_probes`), and the effect
is a first pass from where the value arrives -- the life-walker confirms it on a
cluster.  A field with no delivered place is **behaviour**: acted on by the
controller (scheduling, quota, standby, compaction, A2A policy) rather than
carried to a place, so it gets no row here; the area's scenarios prove it, not a
field probe.
"""
from __future__ import annotations

import sys
from pathlib import Path

_REPO = Path(__file__).resolve().parents[4]
sys.path.insert(0, str(Path(__file__).resolve().parents[1]))  # the model dir
sys.path.insert(0, str(Path(__file__).resolve().parent))  # this dir (the rows)
sys.path.insert(0, str(_REPO / "tests" / "coverage"))

import contract as c  # noqa: E402
import live_arrivals as la  # noqa: E402
import live_values as lv  # noqa: E402
import surfaces  # noqa: E402

# The live_* probes are registered by contract.load() importing live_probes.py
# (this file only names them); importing it here would register them twice.

# The kinds this area owns.
_KINDS = ("Agent", "AgentTemplate", "KubeadpConfig", "Project", "Team",
          "Job", "A2APolicy", "AgentSession", "CronJob")


def _effect(kind: str, point: str = "") -> str:
    if kind in ("Job", "CronJob"):
        return c.NEXT_RUN  # the run takes the value on its next start
    if kind in ("A2APolicy", "Project", "Team"):
        return c.NOW  # enforced or delivered without restarting the agent
    if kind == "AgentSession":
        if point == "spec.displayName":
            return c.NOW
        return c.NEXT_RUN
    return c.RESTART  # carried to the agent server pod: effect on its next start


_ROWS = []
for _crd in surfaces.load_crds():
    _kind = _crd["kind"]
    if _kind not in _KINDS:
        continue
    for _point in _crd["spec_field_paths"]:
        if _point == "spec":
            continue  # the whole spec object, not a field
        if _point.endswith(".contexts[].runtime"):
            continue  # empty object {}: only one value exists (set vs removed)
        if not la.with_place(_kind, _point):
            continue  # behaviour: proven by the area's scenarios
        _g1, _g2, _bad, _exc = lv.values_for(_kind, _point)
        if _exc is not None:
            continue  # a free-form value: the life-walker names it
        _ROWS.append(c.Row(
            "%s.%s" % (_kind, _point),
            (_g1, _g2),
            "live_%s" % la.place_kind_for(_kind, _point),
            _effect(_kind, _point),
            bad=((_bad, "the CRD rule refuses it"),) if _bad is not None else ()))
c.generated_rows(*_ROWS)
