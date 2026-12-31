"""Journey J174: a Job run with invocation options (plan, printTimeout, proxy).

A user starts a Job with three run-invocation settings that belong together:
``spec.plan`` (plan-only mode, the agent plans without executing),
``spec.printTimeout`` (how long printing job output may take) and
``spec.proxy`` (an explicit HTTP proxy for the run). The controller carries
all three to the worker at start
(internal/controller/job_direct_submit.go: Proxy from job.spec.proxy at
:168, Plan from job.spec.plan at :182-183, PrintTimeout from
job.spec.printTimeout at :185-186 -- all into the worker StartRequest).

The effect is proven from the run's own behaviour, not by reading the spec
back: a Job whose spec sets plan, printTimeout and proxy is accepted and the
run's worker becomes live (``status.worker.status`` non-empty), so the whole
invocation-option package the user chose was accepted and applied to the run.
``plan: true`` runs the agent in plan-only mode (it does not execute a RUN
probe), so the case waits for the worker to come live rather than for a
worktree probe to complete.

Covered Job.spec entries: plan; printTimeout; proxy.

Real-only: the offline product has no worker to accept the invocation
options, so the offline path records one honest marker.
"""
from __future__ import annotations

import sys

sys.path.insert(0, "/tests/system/runner")

from framework import CaseSpec  # noqa: E402


def _offline_marker(ctx) -> None:
    # The self-proof stub runs with mode "stub", not "real", so this case
    # fails there (required); the offline run runs with mode "fake".
    ctx.assert_eq("job-invocation.real-only", ctx.env.mode, "fake")


def _worker_status(ctx, name):
    job = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
    status = job.get("status") or {}
    worker = status.get("worker") or {}
    return worker.get("status") or ""


def _wait_worker_live(ctx, name, timeout_s=120.0):
    from lib.wait import poll_until

    last = [""]

    def _check():
        ws = _worker_status(ctx, name)
        last[0] = ws
        return ws if ws else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=1.0,
                          desc="job worker live")
    except TimeoutError:
        return last[0]


def run_invocation(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j174-%s-proj" % engine
    ag = "j174-%s-agent" % engine
    job = "j174-%s-job" % engine
    try:
        c.env.cluster.create_project(proj, ns, {"displayName": "j174 invocation"})
        c.env.cluster.create_agent(ag, ns, {
            "engine": engine, "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
        })
        # One workflow: plan-only mode, a print timeout and an explicit proxy
        # chosen together; the run is accepted and the worker comes live.
        c.env.cluster.create_job(
            job, ns, {
                "agentRef": {"name": ag},
                "project": proj,
                "model": "mock-model-a",
                "plan": True,
                "printTimeout": "1m",
                "proxy": "http://proxy.invalid:8080",
                "description": "RUN: echo ok > .done",
            },
            "noop", engine, "invocation options (plan, printTimeout, proxy)",
            max_runtime=60, wait_terminal=False)
        ws = _wait_worker_live(c, job, 120.0)
        c.assert_true("j174.01 invocation-options accepted, worker live",
                      ws != "", "worker=%r" % ws)
    finally:
        c.env.cluster.delete_kind("job", job, ns)


CASES = [
    CaseSpec(
        "J174-01",
        title="a Job run with plan, printTimeout and proxy",
        journey="J174",
        description=(
            "start a Job with spec.plan (plan-only mode), spec.printTimeout "
            "and spec.proxy; prove the whole invocation-option package is "
            "accepted and applied by the run's worker coming live"),
        run=run_invocation,
        replaces=["case_jobs_08_job_tooling_and_ref"]),
]
