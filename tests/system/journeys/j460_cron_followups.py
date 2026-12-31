"""Journey J460: what a cron does after it resumes, and right after submit.

A Replace cron replaces a running child when the next trigger or schedule
fires (internal/controller/cronjob_controller.go concurrency policy); a
resumed cron schedules again on the next tick, and the user can suspend it
again. The pairs proven here: new--submit => replace-jobs,
Suspended--resume => schedule, and Suspended--resume => suspend.
"""

from __future__ import annotations

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

ENGINES = ["opencode"]
_BASE = "/api/v1/namespaces/%s/cronjobs/%s"


def _children(ctx, cron):
    return ctx.env.cluster.list_labeled(
        "job", ctx.env.namespace, "kubeadp.io/cronjob", cron)


def _child_names(ctx, cron):
    return sorted((j.get("metadata") or {}).get("name", "")
                  for j in _children(ctx, cron))


def _wait_replaced(ctx, cron, before, timeout=120.0):
    """Wait until the child set changes under the Replace policy."""
    try:
        def _changed():
            now = _child_names(ctx, cron)
            return now if now != before else None
        return poll_until(_changed, timeout=timeout, interval=2.0,
                          desc="cron %s children replaced" % cron)
    except TimeoutError:
        ctx.fail("j460.replaced",
                 "no replacement within %.0fs (before=%r now=%r events=%r)"
                 % (timeout, before, _child_names(ctx, cron),
                    ctx.env.cluster.events_for("cronjob", cron,
                                               ctx.env.namespace)))
        return []


def _patch_suspend(ctx, cron, value, tag):
    code, _h, raw = ctx.env.rest.request(
        "PATCH", _BASE % (ctx.env.namespace, cron),
        {"spec": {"suspend": value}})
    ctx.assert_eq("j460.%s.suspend.patch" % tag, code, 200,
                  detail="the suspend patch failed: %s" % str(raw)[-200:])


def run_cron_followups(ctx, engine):
    """One Replace cron: replaced right after submit, resumed into a
    schedule tick, suspended again after the resume."""
    ns = ctx.env.namespace
    cron = "sys-j460-cron-%s" % engine
    agent = "sys-j460-agent-%s" % engine
    cluster = ctx.env.cluster

    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_kind("cronjob", cron, ns),
                    "delete cronjob " + cron)
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        for child in _child_names(ctx, cron):
            cleanup.add(lambda n=child: cluster.delete_job(n, ns),
                        "delete child " + child)

        cluster.create_agent(agent, ns, {"engine": engine,
                                         "workspaceDir": "/workspace"})
        stored_a = ((cluster.get("agent", agent, ns) or {}).get("spec") or {})
        ctx.assert_eq("j460.agent.stored", stored_a.get("engine", ""), engine,
                      detail="the agent did not store its engine")
        code, body = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/cronjobs" % ns,
            {"name": cron, "schedule": "* * * * *",
             "concurrencyPolicy": "Replace",
             "agentRef": {"name": agent},
             "project": "mock-project", "model": "mock-model-a"})
        ctx.assert_eq("j460.created", code, 201,
                      detail="the cron was refused: %s" % str(body)[:200])
        ctx.observe("cronjob", "submit", "new", "Active", key="cronjob/" + cron,
                    observed="Active")

        # The first trigger starts a child; the second one replaces it. The
        # trigger itself is not the observed transition here: the pair asked
        # for is submit into replace-jobs.
        c1, _b1 = ctx.env.rest.post_json(_BASE % (ns, cron) + "/trigger", {})
        ctx.assert_in("j460.trigger1.post", c1, (200, 202),
                      detail="the first trigger was refused")
        try:
            poll_until(lambda: _children(ctx, cron), timeout=120.0,
                       interval=2.0, desc="first child of %s" % cron)
        except TimeoutError:
            ctx.fail("j460.child", "no child appeared: %r"
                     % _child_names(ctx, cron))
            return
        c2, _b2 = ctx.env.rest.post_json(_BASE % (ns, cron) + "/trigger", {})
        ctx.assert_in("j460.trigger2.post", c2, (200, 202),
                      detail="the second trigger was refused")
        fresh = _wait_replaced(ctx, cron, _child_names(ctx, cron))
        ctx.prove_in("event", "ReplacedJobs", "ReplacedJobs",
                     cluster.events_for("cronjob", cron, ns),
                     label="j460.replaced.event")
        ctx.observe("cronjob", "replace-jobs", "Active", "Active",
                    key="cronjob/" + cron, observed="Active child=%r" % (fresh[:1],))

        # Suspend, resume, and the schedule takes over again.
        _patch_suspend(ctx, cron, True, "first")
        ctx.observe("cronjob", "suspend", "Active", "Suspended",
                    key="cronjob/" + cron, observed="Suspended")
        _patch_suspend(ctx, cron, False, "second")
        ctx.observe("cronjob", "resume", "Suspended", "Active",
                    key="cronjob/" + cron, observed="Active")

        before = set(_child_names(ctx, cron))
        try:
            def _scheduled():
                now = set(_child_names(ctx, cron))
                return sorted(now - before) if now - before else None
            poll_until(_scheduled, timeout=150.0, interval=3.0,
                       desc="schedule fired after the resume")
        except TimeoutError:
            ctx.fail("j460.schedule",
                     "no scheduled child within 150s: %r"
                     % _child_names(ctx, cron))
            return
        ctx.observe("cronjob", "schedule", "Active", "Active",
                    key="cronjob/" + cron, observed="Active child=%r"
                    % (sorted(set(_child_names(ctx, cron)) - before)[:1],))

        _patch_suspend(ctx, cron, True, "third")
        ctx.observe("cronjob", "suspend", "Active", "Suspended",
                    key="cronjob/" + cron, observed="Suspended")


CASES = [
    CaseSpec("J460-01", "the cron after submit and after resume",
             "scheduled", "replaced on submit, scheduled after resume, suspended",
             run=run_cron_followups),
]
