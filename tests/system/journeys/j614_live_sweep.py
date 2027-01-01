# Copyright Contributors to the kubeadp project
"""J614 - the grouped live-field sweep: one case per object and effect.

The live area's field rows (model/rows/live.py) are proven WITHOUT the whole
planner, so that the cluster answers today: the rows are grouped by the object
they live on and the effect their change has, and every group is ONE case.

A case
  creates the objects of its group (the anchor at its base spec, plus the
  project and agent that carry the anchor's effect),
  changes ALL the fields of the group to their first value in ONE apply,
  waits once for the effect (the agent pod for a restart, one more run for a
  next run, the object for a now - no fixed sleep: it returns the moment the
  probes see the effect),
  then asks every probe of the group (each field is named by its point),
  repeats with the second value,
  and finally proves the way back: a removed field is gone at its place.

One case id per object and effect; the report names each field (its point is
the label of its crd_field proof).
"""
from __future__ import annotations

import sys
import time
from pathlib import Path

from lib.cleanup import CleanupStack

from framework import CaseError, CaseSpec

_mp = str(Path(__file__).resolve().parents[1] / "model")
if _mp not in sys.path:
    sys.path.insert(0, _mp)
import contract as c  # noqa: E402

_MODEL = "mock-model-a"
_TEAM = "journeys"
_LIVE_KINDS = ("Agent", "AgentTemplate", "KubeadpConfig", "Project",
               "Team", "Job", "A2APolicy")
_CLEAR_GONE = ("live_env", "live_deployment", "live_mount", "live_config_file",
               "live_configmap", "live_secret")


def _c():
    c.load()
    return c


def _live_rows(c):
    """The live area's field rows: the with-place generated rows of the
    area's kinds (AgentSession is the sessions area's, CronJob the schedule
    group's)."""
    return [r for r in c.ROWS.values()
            if r.probe.startswith("live_") and r.kind in _LIVE_KINDS]


def _groups(c):
    groups = {}
    for r in _live_rows(c):
        groups.setdefault((r.kind, r.effect), []).append(r)
    return groups


def _place_value(spec, path, value):
    """Set value at a dotted path in a spec. A `[]` part descends into the
    first element of a list; a `[]` at the end names the list itself (the
    row's value is the list's element value)."""
    node = spec
    parts = [p for p in path.split(".") if p]
    for i, part in enumerate(parts):
        last = i == len(parts) - 1
        arr = part.endswith("[]")
        name = part[:-2] if arr else part
        if last:
            node[name] = value
            return
        if arr:
            lst = node.get(name)
            if not (isinstance(lst, list) and lst and isinstance(lst[0], dict)):
                node[name] = [{}]
            node = node[name][0]
        else:
            if not isinstance(node.get(name), dict):
                node[name] = {}
            node = node[name]


def _group_spec(rows, index):
    """The one apply for a group: every field of the group at its index-th
    value, merged under spec."""
    spec = {}
    for r in rows:
        rel = r.path[len("spec."):] if r.path.startswith("spec.") else r.path
        _place_value(spec, rel, r.good[index])
    return spec


def _base(kind, engine, names):
    if kind == "Agent":
        return {"engine": engine,
                "projects": [{"name": names["Project"]}],
                "teamRef": {"name": _TEAM},
                "workspaceDir": "/workspace"}
    if kind == "AgentTemplate":
        return {"workspaceDir": "/workspace"}
    if kind == "Job":
        return {"agentRef": {"name": names["Agent"]},
                "project": names["Project"],
                "model": _MODEL}
    if kind == "Project":
        return {"displayName": "live sweep"}
    return {}


def _obj(kind, name, ns, spec):
    return {"apiVersion": "kubeadp.io/v1alpha1", "kind": kind,
            "metadata": {"name": name, "namespace": ns}, "spec": spec}


def _setup(ctx, kind, engine, names, ns):
    """Create the group's objects (the anchor at its base spec, plus the
    project and agent that carry the anchor's effect). Returns the World."""
    c = _c()
    cl = ctx.env.cluster
    if kind in ("Agent", "AgentTemplate", "KubeadpConfig", "Project", "Job"):
        cl.create_project(names["Project"], ns,
                          {"displayName": "live sweep"})
    if kind == "AgentTemplate":
        cl.apply(_obj("AgentTemplate", names["AgentTemplate"], ns,
                      _base("AgentTemplate", engine, names)))
    if kind == "KubeadpConfig":
        cl.apply(_obj("KubeadpConfig", names["KubeadpConfig"], ns,
                      _base("KubeadpConfig", engine, names)))
    if kind in ("Agent", "AgentTemplate", "KubeadpConfig", "Project", "Job"):
        aspec = _base("Agent", engine, names)
        if kind == "AgentTemplate":
            aspec["templateRef"] = {"name": names["AgentTemplate"]}
        cl.create_agent(names["Agent"], ns, aspec)
    wnames = {"Project": names["Project"]}
    if kind == "Agent":
        wnames["Agent"] = names["Agent"]
    elif kind == "AgentTemplate":
        wnames.update(Agent=names["Agent"],
                      AgentTemplate=names["AgentTemplate"])
    elif kind == "KubeadpConfig":
        wnames.update(Agent=names["Agent"],
                      KubeadpConfig=names["KubeadpConfig"])
    elif kind == "Project":
        wnames["Agent"] = names["Agent"]
    return c.World(ctx=ctx, settings={}, names=wnames)


def _budget(effect, mode):
    if mode != "real":
        return 3.0
    if effect == "next run":
        return 180.0
    if effect == "restart":
        return 240.0
    return 60.0


def _wait_job_terminal(ctx, ns, job, fake):
    cl = ctx.env.cluster

    def _terminal():
        obj = cl.get("job", job, ns) or {}
        return (((obj.get("status") or {}).get("phase")) or "") in \
            ("Completed", "Failed", "Stopped")

    deadline = time.monotonic() + (5.0 if fake else 180.0)
    while time.monotonic() < deadline and not _terminal():
        time.sleep(0.5 if fake else 2.0)


def _all_match(w, rows, values):
    for r in rows:
        try:
            seen, wanted = c.PROBES[r.probe](w, r, values[r.point])
        except Exception:
            return False
        if seen != wanted:
            return False
    return True


def _ask_all(w, rows, values):
    """Ask every probe of the group once. Return (proven, wrong): proven are
    the rows whose place carries the value, wrong are (point, expected, found)
    for each that does not - one wrong field does not hide the other 106, they
    are all reported."""
    proven, wrong = [], []
    for r in rows:
        try:
            seen, wanted = c.PROBES[r.probe](w, r, values[r.point])
        except Exception as e:
            wrong.append((r.point, "the probe raised %r" % (e,), ""))
            continue
        if seen == wanted:
            proven.append(r)
        else:
            wrong.append((r.point, wanted, seen))
    return proven, wrong


def _report(ctx, w, rows, values, tag):
    """Prove every field of the group at once and, if any is wrong, fail at the
    end with the complete list of them (point, expected, found)."""
    proven, wrong = _ask_all(w, rows, values)
    for r in proven:
        c.prove_row(w, r, values[r.point], live=True)
    if wrong:
        detail = "; ".join("%s: expected %r found %r" % (p, e, f)
                           for (p, e, f) in wrong)
        ctx.fail("%s: %d of %d fields wrong" % (tag, len(wrong), len(rows)),
                 detail)


def _values(rows, index):
    return {r.point: r.good[index] for r in rows}


def _apply(ctx, w, kind, index, rows, engine, names, ns, fake):
    """One apply of the whole group at its index-th value: a PATCH of the
    anchor for the persisted objects, a fresh run for the job (whose fields
    ride on the run)."""
    if kind == "Job":
        job = "%s-v%d" % (names["Job"], index)
        spec = _base("Job", engine, names)
        for k, v in _group_spec(rows, index).items():
            spec[k] = v
        ctx.env.cluster.create_job(job, ns, spec, "noop", engine,
                                   "live sweep", wait_terminal=False)
        w.names["Job"] = job
        _wait_job_terminal(ctx, ns, job, fake)
    else:
        code, _h, _raw = ctx.env.rest.request(
            "PATCH", w.url(kind), {"spec": _group_spec(rows, index)})
        # recorded, not asserted: the stub answers 501 for these routes, and
        # the proof is the probe (the value at its place), which the cluster
        # answers with the delivered value and the stub with absence.
        ctx.recorder.record("apply%d" % index, True, "PATCH returned %s" % code)


def _way_back(ctx, w, kind, rows, timeout, engine, names, ns, fake):
    """A removed field is gone at its place: pick a plain field of a clear
    place, remove it (a PATCH null for the anchor, a fresh job without it for
    the run), wait for the place to lose it, and prove it is gone."""
    rep = None
    for r in rows:
        if r.probe in _CLEAR_GONE and "[]" not in r.path:
            rep = r
            break
    if rep is None:
        return
    if kind == "Job":
        job = names["Job"] + "-back"
        spec = _base("Job", engine, names)
        for r in rows:
            if r.point == rep.point:
                continue
            rel = r.path[len("spec."):] if r.path.startswith("spec.") else \
                r.path
            _place_value(spec, rel, r.good[0])
        ctx.env.cluster.create_job(job, ns, spec, "noop", engine,
                                   "live sweep back", wait_terminal=False)
        w.names["Job"] = job
        _wait_job_terminal(ctx, ns, job, fake)
    else:
        ctx.env.rest.request("PATCH", w.url(kind), rep.patch(None))
    deadline = time.monotonic() + timeout
    gone = False
    while time.monotonic() < deadline:
        try:
            seen, _w = c.PROBES[rep.probe](w, rep, rep.good[0])
        except Exception:
            seen = "err"
        if seen in ("", None):
            gone = True
            break
        time.sleep(0.5)
    ctx.prove("crd_field", "%s: removed" % rep.point, gone, True,
              label="the field is gone at its place")


def _walk(ctx, engine, kind, effect, rows):
    c = _c()
    ns = ctx.env.namespace
    fake = ctx.env.mode != "real"
    names = {k: "j614-%s-%s-%s" % (kind.lower(), effect.replace(" ", "-"), sfx)
             for k, sfx in (("Project", "p"), ("Agent", "a"),
                            ("AgentTemplate", "t"), ("KubeadpConfig", "k"),
                            ("Job", "j"))}
    with CleanupStack() as cleanup:
        for deleter, label in (
                (lambda: ctx.env.cluster.delete_job(names["Job"] + "-back", ns),
                 "delete way-back run"),
                (lambda: ctx.env.cluster.delete_job(names["Job"] + "-v1", ns),
                 "delete value-1 run"),
                (lambda: ctx.env.cluster.delete_job(names["Job"] + "-v0", ns),
                 "delete value-0 run"),
                (lambda: ctx.env.cluster.delete_agent(names["Agent"], ns),
                 "delete agent"),
                (lambda: ctx.env.cluster.delete_kind(
                    "agenttemplate", names["AgentTemplate"], ns),
                 "delete template"),
                (lambda: ctx.env.cluster.delete_kind(
                    "kubeadpconfig", names["KubeadpConfig"], ns),
                 "delete config"),
                (lambda: ctx.env.cluster.delete_project(names["Project"], ns),
                 "delete project")):
            cleanup.add(deleter, label)

        w = _setup(ctx, kind, engine, names, ns)
        timeout = _budget(effect, ctx.env.mode)
        for index in (0, 1):
            _apply(ctx, w, kind, index, rows, engine, names, ns, fake)
            deadline = time.monotonic() + timeout
            while time.monotonic() < deadline and not \
                    _all_match(w, rows, _values(rows, index)):
                time.sleep(0.5 if fake else 2.0)
            _report(ctx, w, rows, _values(rows, index),
                    "%s value %d" % (kind, index))
        _way_back(ctx, w, kind, rows, timeout, engine, names, ns, fake)
        ctx.summary = ("%s fields, two values and the way back, effect=%s"
                       % (kind, effect))


def _make(kind, effect, rows):
    def _run(ctx, engine):
        _walk(ctx, engine, kind, effect, rows)
    return _run


def _cases():
    c = _c()
    desc = ("The live area's field rows of one object and effect, without the "
            "whole planner: all the fields of the group changed in one apply, "
            "one wait for the effect (the pod for a restart, one more run for "
            "a next run, the object for a now), then every probe of the group "
            "asked with two values, and the way back proving a removed field "
            "is gone at its place. Each field is named by its point.")
    out = []
    for (kind, effect), rows in sorted(_groups(c).items()):
        out.append(CaseSpec(
            case_id="J614-%s-%s" % (kind, effect.replace(" ", "-")),
            title="%s fields, %s effect (%d fields)" % (kind, effect,
                                                         len(rows)),
            journey="J614",
            description=desc,
            run=_make(kind, effect, rows),
            engines=("opencode", "claude-code", "antigravity"),
            shared=(kind == "KubeadpConfig")))
    return out


CASES = _cases()
