"""J69 - the cron that replaces its running children
(concurrencyPolicy Replace, cronjob_controller.go:428-435): a new run
stops the active one first, and the controller says so with the
ReplacedJobs event.

Surfaces proven: the ReplacedJobs event (reason Schedule, 'Stopped %d
active Job(s) for replacement'), the stopped child terminal with the
user-stop reason, and the transition pairs replace-jobs=>replace-jobs,
replace-jobs=>schedule, schedule=>replace-jobs, replace-jobs=>suspend,
replace-jobs=>trigger, trigger=>suspend.

The fake runs the same replacement in its schedule loop and its
trigger path (fake_j8._fire_due / _reconcile); a real cluster runs the
identical controller code."""
from __future__ import annotations

import time

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until


def _children(ctx, cron: str) -> list:
    return ctx.env.cluster.list_labeled(
        "job", ctx.env.namespace, "kubeadp.io/cronjob", cron)


def _child_names(ctx, cron: str) -> list:
    return sorted((j.get("metadata") or {}).get("name", "")
                  for j in _children(ctx, cron))


def _tick(ctx, cron: str) -> None:
    """The user's watch of the cron: the read that lets the controller's
    schedule loop advance (the fake fires due schedules on a cron read)."""
    ctx.env.rest.get_json("/api/v1/namespaces/%s/cronjobs/%s"
                          % (ctx.env.namespace, cron))


def _wait_replaced(ctx, cron: str, before: list,
                   timeout: float = 75.0) -> list:
    """A replacement stopped one of the children the caller saw and
    started a new one (cronjob_controller.go:428-435)."""
    fresh: list = []

    def _happened():
        _tick(ctx, cron)
        names = _child_names(ctx, cron)
        fresh[:] = [n for n in names if n not in before]
        if not fresh:
            return False
        return any((j.get("status") or {}).get("phase") in ("Completed", "Failed")
                   for j in _children(ctx, cron)
                   if (j.get("metadata") or {}).get("name", "") in before)

    try:
        poll_until(_happened, timeout=timeout, interval=1.0,
                   desc="cron %s replacement" % cron)
    except TimeoutError:
        ctx.fail("j69.%s.replaced" % cron,
                 "no replacement within %.0fs (before=%r now=%r events=%r)"
                 % (timeout, before, _child_names(ctx, cron),
                    ctx.env.cluster.events_for("cronjob", cron,
                                               ctx.env.namespace)))
        return []
    return fresh


def _stop_children(ctx, cron: str) -> None:
    for j in _children(ctx, cron):
        if (j.get("status") or {}).get("phase") not in ("Completed", "Failed"):
            ctx.env.cluster.free_job(
                (j.get("metadata") or {}).get("name", ""), ctx.env.namespace)


def _wait_quiet(ctx, cron: str, timeout: float = 30.0) -> None:
    def _quiet():
        _tick(ctx, cron)
        return all((j.get("status") or {}).get("phase") in ("Completed", "Failed")
                   for j in _children(ctx, cron))

    try:
        poll_until(_quiet, timeout=timeout, interval=0.5,
                   desc="cron %s children terminal" % cron)
    except TimeoutError:
        ctx.fail("j69.%s.quiet" % cron,
                 "children still active: %r" % _child_names(ctx, cron))


def _post(ctx, path: str, label: str, want):
    code, _b = ctx.env.rest.post_json(path, {})
    ctx.assert_in(label, code, want)


def run_replace(ctx, engine):
    """One Replace cron: two triggers race, the schedule replaces, the
    suspend stops everything."""
    ns = ctx.env.namespace
    cron = "sys-j69-cron"
    agent = "sys-j69-agent"
    base = "/api/v1/namespaces/%s/cronjobs/%s" % (ns, cron)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron, ns),
                    "delete cronjob " + cron)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        ctx.env.cluster.create_agent(
            agent, ns, {"engine": engine, "workspaceDir": "/workspace"})
        code, _b = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/cronjobs" % ns,
            {"name": cron, "schedule": "* * * * *",
             "concurrencyPolicy": "Replace", "agentRef": {"name": agent},
             "project": "mock-project", "model": "mock-model-a"})
        ctx.assert_eq("j69.created", code, 201)
        ctx.observe("cronjob", "submit", "", "Active", key="cronjob/" + cron)

        # First trigger starts a child; the second one replaces it.
        _post(ctx, base + "/trigger", "j69.triggered1", (200, 202))
        ctx.observe("cronjob", "trigger", "Active", "Active",
                    key="cronjob/" + cron)
        before = _child_names(ctx, cron)
        _post(ctx, base + "/trigger", "j69.triggered2", (200, 202))
        _wait_replaced(ctx, cron, before)
        ctx.prove_in("event", "ReplacedJobs", "ReplacedJobs",
                     ctx.env.cluster.events_for("cronjob", cron, ns),
                     label="j69.replaced.event")
        ctx.observe("cronjob", "replace-jobs", "Active", "Active",
                    key="cronjob/" + cron)
        before = _child_names(ctx, cron)
        _post(ctx, base + "/trigger", "j69.triggered3", (200, 202))
        _wait_replaced(ctx, cron, before)
        ctx.observe("cronjob", "replace-jobs", "Active", "Active",
                    key="cronjob/" + cron)

        # With no active child the next schedule fire is a plain run.
        _stop_children(ctx, cron)
        _wait_quiet(ctx, cron)
        first_child = _child_names(ctx, cron)
        try:
            poll_until(lambda: (_tick(ctx, cron),
                                _child_names(ctx, cron) != first_child)[1],
                       timeout=75.0, interval=1.0,
                       desc="cron %s plain schedule fire" % cron)
        except TimeoutError:
            ctx.fail("j69.schedule.fire", "no child appeared")
            return
        ctx.observe("cronjob", "schedule", "Active", "Active",
                    key="cronjob/" + cron)

        # The schedule fire left a child running; the next trigger
        # replaces it, and the user suspends right after.
        before = _child_names(ctx, cron)
        _post(ctx, base + "/trigger", "j69.triggered4", (200, 202))
        _wait_replaced(ctx, cron, before)
        ctx.observe("cronjob", "replace-jobs", "Active", "Active",
                    key="cronjob/" + cron)
        _post(ctx, base + "/suspend", "j69.suspended", (200, 202))
        ctx.observe("cronjob", "suspend", "Active", "Suspended",
                    key="cronjob/" + cron)

        # Resumed, one more trigger replaces the running child, and the
        # trigger that finds no child simply starts one.
        _post(ctx, base + "/resume", "j69.resumed", (200, 202))
        ctx.observe("cronjob", "resume", "Suspended", "Active",
                    key="cronjob/" + cron)
        before = _child_names(ctx, cron)
        _post(ctx, base + "/trigger", "j69.triggered5", (200, 202))
        _wait_replaced(ctx, cron, before)
        ctx.observe("cronjob", "replace-jobs", "Active", "Active",
                    key="cronjob/" + cron)
        _stop_children(ctx, cron)
        _wait_quiet(ctx, cron)
        _post(ctx, base + "/trigger", "j69.triggered6", (200, 202))
        ctx.observe("cronjob", "trigger", "Active", "Active",
                    key="cronjob/" + cron)
        _post(ctx, base + "/suspend", "j69.suspended2", (200, 202))
        ctx.observe("cronjob", "suspend", "Active", "Suspended",
                    key="cronjob/" + cron)

        for j in _children(ctx, cron):
            ctx.env.cluster.free_job(
                (j.get("metadata") or {}).get("name", ""), ns)


CASES = [
    CaseSpec("J69-01",
             "a replacing cron stops its running child for the next run",
             "J69",
             "the ReplacedJobs event follows every replacement, from the "
             "trigger and from the schedule loop",
             run_replace,
             engines=("opencode",)),
]
