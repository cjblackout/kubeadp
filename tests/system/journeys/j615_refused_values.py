# Copyright Contributors to the kubeadp project
"""J615 - the live area's refused values: every bad value against the API
server, with a server dry run.

The live area derives, for every CRD spec field, a bad value that the CRD
rule refuses (model/rows/live_values.py). This journey asks the API server for
each of them: first the same object WITHOUT the bad value is applied with
--dry-run=server and must be accepted (a broken base would make every refusal
pass for the wrong reason), then the bad value is applied and the answer must
be a refusal whose message names the field. Nothing is stored, no pod needed.
One case per kind, over every field of the kind that carries a bad value; a
point values_for could not value is counted and named, not skipped in silence.

On the stub (the broken product) the API server accepts everything, so every
refusal assertion fails - the self-proof.
"""
from __future__ import annotations

import copy
import importlib.util
import sys
from pathlib import Path

from framework import CaseSpec

_MODEL = Path(__file__).resolve().parents[1] / "model" / "rows"
_lv_spec = importlib.util.spec_from_file_location(
    "live_values_j615", str(_MODEL / "live_values.py"))
lv = importlib.util.module_from_spec(_lv_spec)  # type: ignore[arg-type]
sys.path.insert(0, str(_MODEL))
_lv_spec.loader.exec_module(lv)

_CLUSTER_SCOPED = {"KubeadpConfig"}
_KINDS = lv.KINDS
_SLUGS = {
    "A2APolicy": "a2apolicy", "Agent": "agent", "AgentTemplate": "agenttemplate",
    "CronJob": "cronjob", "Job": "job", "KubeadpConfig": "kubeadpconfig",
    "Project": "project", "Team": "team",
}


def _bad_points(kind):
    """The kind's field points that carry a bad value (the whole `spec` point
    is included: its bad value is refused too)."""
    out = []
    for point in lv._points(kind):
        try:
            _g1, _g2, bad, exc = lv.values_for(kind, point)
        except Exception:
            continue
        if bad is not None and exc is None:
            out.append((point, bad))
    return out


def _base_cr(kind, ns):
    """The same object WITHOUT any bad value: the kind's golden object with the
    defaults applied. It must be accepted, or every refusal below would only
    show a broken base, not the bad value."""
    schema = lv._spec_schema(kind)
    cr = copy.deepcopy(lv._golden(kind, schema))
    lv._apply_job_defaults(kind, cr)
    cr["metadata"]["name"] = "sys-ref-" + _SLUGS[kind]
    if kind not in _CLUSTER_SCOPED:
        cr["metadata"]["namespace"] = ns
    return cr


def _failed_points(kind):
    """(point, why) for every point values_for could not value: these are the
    points skipped without a bad value because of a failure, and they are named
    in the case's summary instead of skipped in silence."""
    out = []
    for point in lv._points(kind):
        try:
            lv.values_for(kind, point)
        except Exception as e:
            out.append((point, "values_for: %s" % e))
    return out


def _cr_with_bad(kind, point, bad, ns):
    """The base object with `point` set to its bad value (the same build
    live_values' self_check uses, minus the repair: the bad value stays)."""
    cr = _base_cr(kind, ns)
    parts = lv._parts(point)
    anchor, sub = lv._anchor_and_sub(parts)
    lv._place(cr, parts, anchor, sub, copy.deepcopy(bad))
    return cr


def _field_name(point):
    parts = point.split(".")[1:]
    if not parts:
        return point
    last = parts[-1]
    return last[:-2] if last.endswith("[]") else last


def _make(kind):
    def _run(ctx, engine):
        ns = ctx.env.namespace
        cl = ctx.env.cluster
        # the base object (without any bad value) must be accepted, or a broken
        # base would make every refusal below pass for the wrong reason
        rc, out = cl.check(_base_cr(kind, ns))
        ctx.assert_true("J615-%s base accepted" % kind, rc == 0,
                        "the base object is not accepted: %s" % out[:300])
        checked = 0
        skipped = []
        for point, bad in _bad_points(kind):
            cr = _cr_with_bad(kind, point, bad, ns)
            rc, out = cl.check(cr)
            label = "J615-%s.%s" % (kind, point)
            ctx.assert_true(label + " refused", rc != 0,
                            "the API server accepted the bad value %r" % (bad,))
            if point != "spec":
                ctx.assert_in(label + " names the field", _field_name(point),
                              out, "the refusal does not name the field")
            checked += 1
        # the points values_for could not value are counted and named, not
        # skipped in silence
        for point, why in _failed_points(kind):
            skipped.append("%s (%s)" % (point, why))
        ctx.summary = ("%s: %d bad values refused on an accepted base; %d not "
                       "valued: %s"
                       % (kind, checked, len(skipped),
                          "; ".join(skipped) if skipped else "none"))
    return _run


def _cases():
    out = []
    for kind in _KINDS:
        n = len(_bad_points(kind))
        if n == 0:
            continue
        out.append(CaseSpec(
            case_id="J615-%s" % kind,
            title="%s refused values (%d fields)" % (kind, n),
            journey="J615",
            description=("Every bad value the live area derives for %s, applied "
                         "with --dry-run=server (nothing stored, no pod): each "
                         "must be refused, and the refusal must name the field."
                         % kind),
            run=_make(kind),
            engines=("opencode", "claude-code", "antigravity")))
    return out


CASES = _cases()
