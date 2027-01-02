"""Journey J567: Project schema defaults, proven on the stored object.

The CRD declares schema defaults the API server fills in at admission for the
Project spec: spec.contexts[].git.{depth,ref,sync.policy},
spec.contexts[].skill.{depth,ref}, spec.contexts[].url.timeout,
spec.repos[].git.{ref,sync.policy}, spec.externalSecrets[].storeRef.kind,
spec.plugins[].target and spec.skills[].git.depth.  No earlier case proves any
of them: the J16 defaulting case skips every list-item path.

This case creates carrier Projects with the default-able fields OMITTED
(parent objects present: sync blocks without policy, repo/skill items without
depth/ref, a storeRef without kind, a plugin without target) and reads each
STORED object back, comparing the stored value at each path with the schema
default declared in the CRD (loaded from charts/kubeadp/crds via the same
surfaces module the coverage gate uses, so the expected value is never
hand-written).  One Project is used per context type so the contexts list
holds exactly one item of that type.  The controller only maintains Project
status afterwards; defaulting is an admission effect and is already in force
when the object is stored, which is what this case checks.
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
_gc_spec = importlib.util.spec_from_file_location("j567_gen_cases", _GS)
_gc = importlib.util.module_from_spec(_gc_spec)
sys.modules["j567_gen_cases"] = _gc
_gc_spec.loader.exec_module(_gc)

_GC = _gc
_CRD = {c["kind"]: c for c in surfaces.load_crds()}

KIND = "Project"
BASE = "j567-project"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _obj(ctx, kind, name):
    # The manifests of the generator carry a shell placeholder as namespace.
    return json.loads(_GC._build_manifest(kind, name, [])
                      .replace("${STRESS_NS}", _ns(ctx)))


def _git_ctx(name):
    # sync block present, policy omitted; depth and ref omitted
    return {"name": name, "type": "Git", "mountPath": name,
            "git": {"repository": _GC.GIT_URL, "sync": {}}}


def _skill_ctx(name):
    return {"name": name, "type": "Skill", "skill": {"repository": _GC.GIT_URL}}


def _url_ctx(name):
    return {"name": name, "type": "URL", "url": {"source": _GC.URL_SRC}}


def _skill_src(name):
    return {"name": name, "git": {"repository": _GC.GIT_URL}}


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


def _check_default(ctx, stored, path):
    rid = KIND + "." + path
    expected = next(d["value"] for d in _CRD[KIND]["defaults"] if d["path"] == path)
    actual = _read_path(stored, path)
    ctx.assert_eq(rid, actual, expected)
    ctx.prove("crd_default", rid, actual, expected)


def _stored(ctx, ns, name):
    stored = ctx.env.cluster.get("project", name, ns)
    ctx.assert_true("stored Project %s" % name, isinstance(stored, dict) and bool(stored),
                    "the API server stored no object")
    return stored


def _case_project(ctx, engine) -> None:
    ns = _ns(ctx)
    with CleanupStack() as cleanup:
        # 1. one Git context + repos + externalSecrets + plugins + skills:
        #    git depth/ref/sync.policy, repo ref/sync.policy, storeRef.kind,
        #    plugin target, skill depth
        n1 = "%s-git-%s" % (BASE, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("project", n1, ns), "project " + n1)
        man = _obj(ctx, KIND, n1)
        man["spec"]["displayName"] = n1
        man["spec"]["contexts"] = [_git_ctx("%s-git" % BASE)]
        man["spec"]["repos"] = [
            {"name": "%s-repo" % BASE, "git": {"repository": _GC.GIT_URL, "sync": {}}}
        ]
        man["spec"]["externalSecrets"] = [
            {"name": "%s-es" % BASE,
             "storeRef": {"name": "%s-store" % BASE},
             "data": [{"secretKey": "k", "remoteRef": {"key": "k"}}]}
        ]
        man["spec"]["plugins"] = [{"name": "%s-plug" % BASE}]  # target omitted
        man["spec"]["skills"] = [_skill_src("%s-src" % BASE)]  # depth omitted
        ctx.env.cluster.apply(man)
        stored = _stored(ctx, ns, n1)
        ctx.assert_eq("the context name survived storage",
                      _read_path(stored, "spec.contexts[].name"), "%s-git" % BASE)
        ctx.assert_eq("the repo name survived storage",
                      _read_path(stored, "spec.repos[].name"), "%s-repo" % BASE)
        ctx.assert_eq("the externalSecret name survived storage",
                      _read_path(stored, "spec.externalSecrets[].name"), "%s-es" % BASE)
        ctx.assert_eq("the plugin name survived storage",
                      _read_path(stored, "spec.plugins[].name"), "%s-plug" % BASE)
        for path in ("spec.contexts[].git.depth", "spec.contexts[].git.ref",
                     "spec.contexts[].git.sync.policy",
                     "spec.repos[].git.ref", "spec.repos[].git.sync.policy",
                     "spec.externalSecrets[].storeRef.kind",
                     "spec.plugins[].target", "spec.skills[].git.depth"):
            _check_default(ctx, stored, path)

        # 2. one Skill context: depth/ref omitted
        n2 = "%s-skill-%s" % (BASE, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("project", n2, ns), "project " + n2)
        man = _obj(ctx, KIND, n2)
        man["spec"]["displayName"] = n2
        man["spec"]["contexts"] = [_skill_ctx("%s-skill" % BASE)]
        ctx.env.cluster.apply(man)
        stored = _stored(ctx, ns, n2)
        ctx.assert_eq("the context name survived storage",
                      _read_path(stored, "spec.contexts[].name"), "%s-skill" % BASE)
        for path in ("spec.contexts[].skill.depth", "spec.contexts[].skill.ref"):
            _check_default(ctx, stored, path)

        # 3. one URL context: timeout omitted
        n3 = "%s-url-%s" % (BASE, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("project", n3, ns), "project " + n3)
        man = _obj(ctx, KIND, n3)
        man["spec"]["displayName"] = n3
        man["spec"]["contexts"] = [_url_ctx("%s-url" % BASE)]
        ctx.env.cluster.apply(man)
        stored = _stored(ctx, ns, n3)
        ctx.assert_eq("the context name survived storage",
                      _read_path(stored, "spec.contexts[].name"), "%s-url" % BASE)
        _check_default(ctx, stored, "spec.contexts[].url.timeout")


CASES = [
    CaseSpec("J567-01", "Project schema defaults on the stored object", "project-defaults",
             "the API server fills the declared defaults of the Project spec (context git/skill/url "
             "fields, repo git fields, storeRef.kind, plugin target, skill depth) at admission; each "
             "stored object is read back and compared with the CRD-declared default", _case_project,
             engines=("opencode",)),
]
