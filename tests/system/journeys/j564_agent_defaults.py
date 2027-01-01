"""Journey J564: Agent schema defaults, proven on the stored object.

The CRD declares schema defaults that the API server fills in at admission:
Agent.spec.plugins[].target (default 'server') and
Agent.spec.updatePolicy.maxWait (default '60m').  Neither is proven by an
earlier case: the J16 defaulting case skips every list-item path, and its
carrier Agent carries no updatePolicy block.

This case creates a carrier Agent with a plugins list of one item (target
omitted) and an empty updatePolicy block, reads the STORED object back, and
compares the stored value at each path with the schema default as declared in
the CRD (loaded from charts/kubeadp/crds via the same surfaces module the
coverage gate uses, so the expected value is never hand-written).  The
controller may reject the carrier afterwards (its project and team do not
exist); defaulting is an admission effect and is already in force when the
object is stored, which is what this case checks.
"""
from __future__ import annotations

import importlib.util
import json
import sys
from pathlib import Path

_REPO = Path(__file__).resolve().parents[3]
for _p in ("tests/coverage", "tests/stress"):
    _d = str(_REPO / _p)
    if _d not in sys.path:
        sys.path.insert(0, _d)

import surfaces  # noqa: E402
from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402

_GS = str(_REPO / "tests/stress/gen-cases.py")
_gc_spec = importlib.util.spec_from_file_location("j564_gen_cases", _GS)
_gc = importlib.util.module_from_spec(_gc_spec)
sys.modules["j564_gen_cases"] = _gc
_gc_spec.loader.exec_module(_gc)

_GC = _gc
_CRD = {c["kind"]: c for c in surfaces.load_crds()}

ENTRIES = [
    "spec.plugins[].target",
    "spec.updatePolicy.maxWait",
]


def _ns(ctx) -> str:
    return ctx.env.namespace


def _obj(ctx, kind, name):
    # The manifests of the generator carry a shell placeholder as namespace.
    return json.loads(_GC._build_manifest(kind, name, [])
                      .replace("${STRESS_NS}", _ns(ctx)))


def _split_path(path):
    segs = []
    for raw in path.split("."):
        is_list = raw.endswith("[]")
        segs.append((raw[:-2] if is_list else raw, is_list))
    return segs


def _read_path(obj, path):
    cur = obj
    for name, is_list in _split_path(path):
        if cur is None:
            return None
        if not isinstance(cur, dict):
            return None
        cur = cur.get(name)
        if is_list:
            if not isinstance(cur, list) or not cur:
                return None
            cur = cur[0]
    return cur


def _check_default(ctx, stored, kind, path):
    rid = kind + "." + path
    expected = next(d["value"] for d in _CRD[kind]["defaults"] if d["path"] == path)
    actual = _read_path(stored, path)
    ctx.assert_eq(rid, actual, expected)
    ctx.prove("crd_default", rid, actual, expected)


def _case_agent(ctx, engine) -> None:
    ns = _ns(ctx)
    name = "j564-agent-%s" % engine
    plug = "j564-plug-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", name, ns), "agent " + name)
        man = _obj(ctx, "Agent", name)
        man["spec"]["plugins"] = [{"name": plug}]  # target omitted: the default must fill it
        man["spec"]["updatePolicy"] = {}  # maxWait omitted: the default must fill it
        ctx.env.cluster.apply(man)
        stored = ctx.env.cluster.get("agent", name, ns)
        ctx.assert_true("stored Agent %s" % name, isinstance(stored, dict) and bool(stored),
                        "the API server stored no object")
        ctx.assert_eq("the plugin name survived storage", _read_path(stored, "spec.plugins[].name"), plug)
        ctx.assert_eq("the carrier workspaceDir survived storage",
                      _read_path(stored, "spec.workspaceDir"), "/workspace")
        for path in ENTRIES:
            _check_default(ctx, stored, "Agent", path)


CASES = [
    CaseSpec("J564-01", "Agent schema defaults on the stored object", "agent-defaults",
             "the API server fills the declared defaults of the Agent spec (plugins[].target, "
             "updatePolicy.maxWait) at admission; the stored object is read back and compared "
             "with the CRD-declared default", _case_agent, engines=("opencode",)),
]
