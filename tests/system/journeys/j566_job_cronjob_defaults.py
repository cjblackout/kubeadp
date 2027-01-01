"""Journey J566: Job and CronJob schema defaults, proven on the stored object.

The CRD declares schema defaults the API server fills in at admission for the
Job spec: spec.contexts[].git.{depth,ref,sync.policy}, spec.contexts[].skill.{depth,ref},
spec.contexts[].url.timeout and spec.skills[].git.{depth,ref}; the CronJob's
jobTemplate reuses the Job spec, so
spec.jobTemplate.spec.contexts[].git.sync.policy defaults the same way.  No
earlier case proves any of them: the J16 defaulting case skips every list-item
path.

This case creates carrier Jobs with the default-able fields OMITTED (parent
objects present: a sync block without policy, context and skill items without
depth/ref/timeout) and a carrier CronJob whose jobTemplate carries one Git
context, reads each STORED object back and compares the stored value at each
path with the schema default declared in the CRD (loaded from charts/kubeadp/crds
via the same surfaces module the coverage gate uses, so the expected value is
never hand-written).  One Job is used per context type so the contexts list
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
_gc_spec = importlib.util.spec_from_file_location("j566_gen_cases", _GS)
_gc = importlib.util.module_from_spec(_gc_spec)
sys.modules["j566_gen_cases"] = _gc
_gc_spec.loader.exec_module(_gc)

_GC = _gc
_CRD = {c["kind"]: c for c in surfaces.load_crds()}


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


def _check_default(ctx, stored, kind, path):
    rid = kind + "." + path
    expected = next(d["value"] for d in _CRD[kind]["defaults"] if d["path"] == path)
    actual = _read_path(stored, path)
    ctx.assert_eq(rid, actual, expected)
    ctx.prove("crd_default", rid, actual, expected)


def _stored(ctx, ns, kind, name):
    stored = ctx.env.cluster.get(kind, name, ns)
    ctx.assert_true("stored %s %s" % (kind, name), isinstance(stored, dict) and bool(stored),
                    "the API server stored no object")
    return stored


def _case_job(ctx, engine) -> None:
    ns = _ns(ctx)
    with CleanupStack() as cleanup:
        # 1. one Git context + one skill source: git depth/ref/sync.policy,
        #    skill depth/ref
        n1 = "j566-job-git-%s" % engine
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", n1, ns), "job " + n1)
        man = _obj(ctx, "Job", n1)
        man["spec"]["contexts"] = [_git_ctx("j566-git")]
        man["spec"]["skills"] = [_skill_src("j566-skill-src")]
        ctx.env.cluster.apply(man)
        stored = _stored(ctx, ns, "job", n1)
        ctx.assert_eq("the carrier agentRef survived storage",
                      _read_path(stored, "spec.agentRef.name"), "stress-agent-min")
        ctx.assert_eq("the context name survived storage",
                      _read_path(stored, "spec.contexts[].name"), "j566-git")
        ctx.assert_eq("the context repository survived storage",
                      _read_path(stored, "spec.contexts[].git.repository"), _GC.GIT_URL)
        ctx.assert_eq("the skill name survived storage",
                      _read_path(stored, "spec.skills[].name"), "j566-skill-src")
        for path in ("spec.contexts[].git.depth", "spec.contexts[].git.ref",
                     "spec.contexts[].git.sync.policy",
                     "spec.skills[].git.depth", "spec.skills[].git.ref"):
            _check_default(ctx, stored, "Job", path)

        # 2. one Skill context: depth/ref omitted
        n2 = "j566-job-skill-%s" % engine
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", n2, ns), "job " + n2)
        man = _obj(ctx, "Job", n2)
        man["spec"]["contexts"] = [_skill_ctx("j566-skill")]
        ctx.env.cluster.apply(man)
        stored = _stored(ctx, ns, "job", n2)
        ctx.assert_eq("the context name survived storage",
                      _read_path(stored, "spec.contexts[].name"), "j566-skill")
        for path in ("spec.contexts[].skill.depth", "spec.contexts[].skill.ref"):
            _check_default(ctx, stored, "Job", path)

        # 3. one URL context: timeout omitted
        n3 = "j566-job-url-%s" % engine
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", n3, ns), "job " + n3)
        man = _obj(ctx, "Job", n3)
        man["spec"]["contexts"] = [_url_ctx("j566-url")]
        ctx.env.cluster.apply(man)
        stored = _stored(ctx, ns, "job", n3)
        ctx.assert_eq("the context name survived storage",
                      _read_path(stored, "spec.contexts[].name"), "j566-url")
        _check_default(ctx, stored, "Job", "spec.contexts[].url.timeout")


def _case_cronjob(ctx, engine) -> None:
    ns = _ns(ctx)
    name = "j566-cron-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", name, ns), "cronjob " + name)
        man = _obj(ctx, "CronJob", name)
        # the jobTemplate reuses the Job spec: one Git context, sync block
        # present without policy, depth/ref omitted
        man["spec"]["jobTemplate"]["spec"]["contexts"] = [_git_ctx("j566-cron-git")]
        ctx.env.cluster.apply(man)
        stored = _stored(ctx, ns, "cronjob", name)
        ctx.assert_eq("the template agentRef survived storage",
                      _read_path(stored, "spec.jobTemplate.spec.agentRef.name"), "stress-agent-min")
        ctx.assert_eq("the template context name survived storage",
                      _read_path(stored, "spec.jobTemplate.spec.contexts[].name"), "j566-cron-git")
        _check_default(ctx, stored, "CronJob",
                       "spec.jobTemplate.spec.contexts[].git.sync.policy")


CASES = [
    CaseSpec("J566-01", "Job schema defaults on the stored object", "job-cronjob-defaults",
             "the API server fills the declared defaults of the Job spec (context git/skill/url "
             "fields, skills git fields) at admission; each stored object is read back and compared "
             "with the CRD-declared default", _case_job, engines=("opencode",)),
    CaseSpec("J566-02", "CronJob jobTemplate context defaults on the stored object",
             "job-cronjob-defaults",
             "the API server fills the declared default of the CronJob jobTemplate context "
             "(git.sync.policy, the Job spec reused) at admission; the stored object is read back "
             "and compared with the CRD-declared default", _case_cronjob, engines=("opencode",)),
]
