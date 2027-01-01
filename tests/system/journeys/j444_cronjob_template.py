# Copyright Contributors to the kubeadp project
"""J444 - a CronJob's jobTemplate git context is propagated to the child Job.

One workflow of a user who schedules a Job through a CronJob whose
jobTemplate carries a shallow git clone context: the controller materializes
the child Job and copies the jobTemplate's spec onto it (as j80 does for
contexts[].git.ref / path / recurseSubmodules), so the child Job's
spec.contexts[].git carries the same depth. Every check reads the
controller-created child Job (an effect), never the CronJob the case wrote.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402

CRON_LABEL = "kubeadp.io/cronjob"


def _ns(ctx):
    return ctx.env.namespace


def _children(ctx, cron_name):
    out = []
    try:
        for j in ctx.env.cluster.list("job", _ns(ctx)) or []:
            if ((j.get("metadata") or {}).get("labels") or {}).get(CRON_LABEL) == cron_name:
                out.append(j)
    except Exception:
        out = []
    return out


def _trigger_and_get_child(ctx, cron_name, timeout_s=120.0):
    path = "/api/v1/namespaces/%s/cronjobs/%s/trigger" % (_ns(ctx), cron_name)
    try:
        code, _body = ctx.env.rest.post_json(path, {})
    except Exception:
        code = 0
    ctx.assert_eq("trigger CronJob %s returns 200" % cron_name, code, 200)
    if getattr(ctx.env, "mode", "") == "stub":
        timeout_s = min(timeout_s, 2.0)
    found = []
    label = "child Job for CronJob %s" % cron_name

    def _poll():
        cur = _children(ctx, cron_name)
        found[:] = cur
        return cur if cur else None

    try:
        poll_until(_poll, timeout=timeout_s, interval=1.0, desc=label)
    except TimeoutError:
        found[:] = found
    ctx.assert_eq("exactly one new child Job created", 1, len(found))
    return (found or [{}])[0]


def run_cronjob_git_depth(ctx, engine):
    ns = _ns(ctx)
    esuf = engine.lower().replace("-", "")
    cron_name = "j444-gd-%s" % esuf
    agent = "j444-agent-%s" % esuf
    ctx.env.cluster.create_agent(agent, ns, {
        "engine": engine,
        "workspaceDir": "/ws",
    })
    ctx.env.cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "CronJob",
        "metadata": {"name": cron_name, "namespace": ns},
        "spec": {
            "schedule": "*/5 * * * *",
            "concurrencyPolicy": "Allow",
            "jobTemplate": {
                "spec": {
                    "agentRef": {"name": agent},
                    "project": "mock-project",
                    "model": "mock/mock-model",
                    "description": "exercise git context depth propagation",
                    "contexts": [
                        {"name": "git-depth",
                         "type": "Git",
                         "mountPath": "vendor",
                         "git": {"repository": "https://example.test/r.git",
                                 "depth": 3, "ref": "main"}},
                    ],
                },
            },
        },
    })
    try:
        child = _trigger_and_get_child(ctx, cron_name)
        child_name = (child.get("metadata") or {}).get("name", "")
        spec = child.get("spec") or {}
        ctxs = {c.get("name"): c for c in (spec.get("contexts") or [])}
        g = (ctxs.get("git-depth") or {}).get("git") or {}

        ctx.prove("crd_field",
                  "CronJob.spec.jobTemplate.spec.contexts[].git",
                  g.get("repository"), "https://example.test/r.git",
                  "git context propagated to child Job (job_contexts.go)")
        ctx.prove("crd_field",
                  "CronJob.spec.jobTemplate.spec.contexts[].git.depth",
                  g.get("depth"), 3,
                  "git.depth propagated to child Job context (context_processor.go:153)")
        ctx.prove("crd_field",
                  "CronJob.spec.jobTemplate.spec.contexts[].git.ref",
                  g.get("ref"), "main",
                  "git.ref propagated to child Job context (context_processor.go:157)")
    finally:
        ctx.env.cluster.delete_kind("cronjob", cron_name, ns)
        ctx.env.cluster.delete_agent(agent, ns)


CASES = [
    CaseSpec(
        case_id="J444-A",
        title="CronJob jobTemplate git depth propagates to the child Job",
        journey="J444",
        description="a CronJob whose jobTemplate carries a git context with a "
                    "shallow clone depth creates a child Job that carries the "
                    "same git repository, depth and ref in spec.contexts",
        run=run_cronjob_git_depth,
        replaces=["case_cronjob_jobtemplate_git_depth"],
    ),
]
