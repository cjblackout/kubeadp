"""Journey J565: AgentSession schema defaults, proven on the stored object.

The CRD declares schema defaults the API server fills in at admission for the
AgentSession spec: spec.acceptTerms (required-with-default, filled even when
omitted), spec.contexts[].git.{depth,ref,sync.policy}, spec.contexts[].skill.{depth,ref},
spec.contexts[].url.timeout, spec.share.readOnly and
spec.skills[].git.{depth,ref}.  No earlier case proves any of them: the J16
defaulting case skips every list-item path, and its carrier sets acceptTerms
explicitly, so that value never comes from the default.

This case creates four carrier sessions with the default-able fields OMITTED
(parent objects present: a sync block without policy, a share block without
readOnly, context and skill items without depth/ref/timeout), reads each
STORED object back and compares the stored value at each path with the schema
default declared in the CRD (loaded from charts/kubeadp/crds via the same
surfaces module the coverage gate uses, so the expected value is never
hand-written).  One carrier is used per context type so the contexts list
holds exactly one item of that type.  The controller may reject the carriers
afterwards (their agent does not exist); defaulting is an admission effect and
is already in force when the object is stored, which is what this case checks.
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
_gc_spec = importlib.util.spec_from_file_location("j565_gen_cases", _GS)
_gc = importlib.util.module_from_spec(_gc_spec)
sys.modules["j565_gen_cases"] = _gc
_gc_spec.loader.exec_module(_gc)

_GC = _gc
_CRD = {c["kind"]: c for c in surfaces.load_crds()}

KIND = "AgentSession"
BASE = "j565-session"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _obj(kind, name, ns):
    m = json.loads(json.dumps(json.loads(_GC._build_manifest(kind, name, [])))
                   .replace("${STRESS_NS}", ns))
    # The gen-cases manifests carry a ${STRESS_NS} namespace placeholder;
    # kubectl never substitutes it, so set the namespace explicitly.
    m["metadata"]["namespace"] = ns
    return m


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
    stored = ctx.env.cluster.get("agentsession", name, ns)
    ctx.assert_true("stored AgentSession %s" % name, isinstance(stored, dict) and bool(stored),
                    "the API server stored no object")
    return stored


def _case_session(ctx, engine) -> None:
    ns = _ns(ctx)
    with CleanupStack() as cleanup:
        # 1. acceptTerms omitted, share without readOnly, skills without depth/ref
        n1 = "%s-base-%s" % (BASE, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agentsession", n1, ns), "session " + n1)
        man = _obj(KIND, n1, ns)
        man["spec"].pop("acceptTerms", None)  # required-with-default: the API server fills it
        man["spec"]["share"] = {"enabled": True}  # readOnly omitted
        man["spec"]["skills"] = [_skill_src("%s-src-%s" % (BASE, engine))]  # depth/ref omitted
        ctx.env.cluster.apply(man)
        stored = _stored(ctx, ns, n1)
        ctx.assert_eq("the carrier agentRef survived storage",
                      _read_path(stored, "spec.agentRef.name"), "stress-orch")
        ctx.assert_eq("the skill name survived storage",
                      _read_path(stored, "spec.skills[].name"), "%s-src-%s" % (BASE, engine))
        for path in ("spec.acceptTerms", "spec.share.readOnly",
                     "spec.skills[].git.depth", "spec.skills[].git.ref"):
            _check_default(ctx, stored, path)

        # 2. one Git context: depth/ref/sync.policy omitted (sync block present)
        n2 = "%s-git-%s" % (BASE, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agentsession", n2, ns), "session " + n2)
        man = _obj(KIND, n2, ns)
        man["spec"]["contexts"] = [_git_ctx("%s-git" % BASE)]
        ctx.env.cluster.apply(man)
        stored = _stored(ctx, ns, n2)
        ctx.assert_eq("the context name survived storage",
                      _read_path(stored, "spec.contexts[].name"), "%s-git" % BASE)
        ctx.assert_eq("the context repository survived storage",
                      _read_path(stored, "spec.contexts[].git.repository"), _GC.GIT_URL)
        for path in ("spec.contexts[].git.depth", "spec.contexts[].git.ref",
                     "spec.contexts[].git.sync.policy"):
            _check_default(ctx, stored, path)

        # 3. one Skill context: depth/ref omitted
        n3 = "%s-skill-%s" % (BASE, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agentsession", n3, ns), "session " + n3)
        man = _obj(KIND, n3, ns)
        man["spec"]["contexts"] = [_skill_ctx("%s-skill" % BASE)]
        ctx.env.cluster.apply(man)
        stored = _stored(ctx, ns, n3)
        ctx.assert_eq("the context name survived storage",
                      _read_path(stored, "spec.contexts[].name"), "%s-skill" % BASE)
        for path in ("spec.contexts[].skill.depth", "spec.contexts[].skill.ref"):
            _check_default(ctx, stored, path)

        # 4. one URL context: timeout omitted
        n4 = "%s-url-%s" % (BASE, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agentsession", n4, ns), "session " + n4)
        man = _obj(KIND, n4, ns)
        man["spec"]["contexts"] = [_url_ctx("%s-url" % BASE)]
        ctx.env.cluster.apply(man)
        stored = _stored(ctx, ns, n4)
        ctx.assert_eq("the context name survived storage",
                      _read_path(stored, "spec.contexts[].name"), "%s-url" % BASE)
        _check_default(ctx, stored, "spec.contexts[].url.timeout")


CASES = [
    CaseSpec("J565-01", "AgentSession schema defaults on the stored object", "agentsession-defaults",
             "the API server fills the declared defaults of the AgentSession spec (acceptTerms, "
             "context git/skill/url fields, share.readOnly, skills git fields) at admission; each "
             "stored object is read back and compared with the CRD-declared default", _case_session,
             engines=("opencode",)),
]
