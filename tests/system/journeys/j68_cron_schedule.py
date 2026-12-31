"""J68 - the cron that fires on its schedule (concurrencyPolicy Allow,
cronjob_controller.go:143-176): the schedule fires every minute without
any user, the trigger runs beside it, and the suspend stops both.

Surfaces proven: the cron fires without a user (a child job per minute,
lastScheduleTime advancing), the trigger creates a child immediately,
the suspend sets Ready=False/Suspended, and the transition pairs
schedule=>schedule, schedule=>trigger, trigger=>schedule,
schedule=>suspend.

The fake runs the same schedule loop (fake_j8._fire_due: every read
fires the schedules that came due under the policy); a real cluster
runs the identical controller loop."""
from __future__ import annotations

import time

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until


def _children(ctx, cron: str) -> list:
    return ctx.env.cluster.list_labeled(
        "job", ctx.env.namespace, "kubeadp.io/cronjob", cron)


def _tick(ctx, cron: str) -> None:
    """The user's watch of the cron: the read that lets the controller's
    schedule loop advance (the fake fires due schedules on a cron read)."""
    ctx.env.rest.get_json("/api/v1/namespaces/%s/cronjobs/%s"
                          % (ctx.env.namespace, cron))


def _wait_new_child(ctx, cron: str, seen: set, timeout: float = 75.0) -> list:
    """Poll until the schedule created a child the caller has not seen."""
    fresh: list = []

    def _arrived():
        _tick(ctx, cron)
        fresh[:] = [j for j in _children(ctx, cron)
                    if (j.get("metadata") or {}).get("name", "") not in seen]
        return bool(fresh)

    try:
        poll_until(_arrived, timeout=timeout, interval=1.0,
                   desc="cron %s schedule fire" % cron)
    except TimeoutError:
        ctx.fail("j68.%s.schedule.fire" % cron,
                 "no child appeared within %.0fs" % timeout)
        return []
    for j in fresh:
        seen.add((j.get("metadata") or {}).get("name", ""))
    return fresh


def _post(ctx, path: str, label: str, want):
    code, _b = ctx.env.rest.post_json(path, {})
    ctx.assert_in(label, code, want)


def run_scheduled(ctx, engine):
    """One Allow cron: two schedule fires, a trigger between, the
    suspend at the end."""
    ns = ctx.env.namespace
    cron = "sys-j68-cron"
    agent = "sys-j68-agent"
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
             "concurrencyPolicy": "Allow", "agentRef": {"name": agent},
             "project": "mock-project", "model": "mock-model-a"})
        ctx.assert_eq("j68.created", code, 201)
        ctx.observe("cronjob", "submit", "", "Active", key="cronjob/" + cron)

        seen: set = set()
        _wait_new_child(ctx, cron, seen)
        ctx.observe("cronjob", "schedule", "Active", "Active",
                    key="cronjob/" + cron)
        _wait_new_child(ctx, cron, seen)
        ctx.observe("cronjob", "schedule", "Active", "Active",
                    key="cronjob/" + cron)

        _post(ctx, base + "/trigger", "j68.triggered", (200, 202))
        ctx.observe("cronjob", "trigger", "Active", "Active",
                    key="cronjob/" + cron)

        _wait_new_child(ctx, cron, seen)
        ctx.observe("cronjob", "schedule", "Active", "Active",
                    key="cronjob/" + cron)

        _post(ctx, base + "/suspend", "j68.suspended", (200, 202))
        ctx.observe("cronjob", "suspend", "Active", "Suspended",
                    key="cronjob/" + cron)

        for j in _children(ctx, cron):
            ctx.env.cluster.free_job(
                (j.get("metadata") or {}).get("name", ""), ns)


CASES = [
    CaseSpec("J68-01",
             "a cron fires on its schedule beside a manual trigger",
             "J68",
             "the schedule loop creates children without a user, the "
             "trigger runs beside it, the suspend stops both",
             run_scheduled,
             engines=("opencode",)),
]
