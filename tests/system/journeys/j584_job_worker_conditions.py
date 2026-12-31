"""Journey J584: a running Job's worker-reachability conditions.

A Job whose worker is up and syncing reports the conditions WorkerReachable
with reason WorkerReachable and WorkerSyncStale with reason WorkerSyncFresh
(job_sync.go decideJobState).  A plain long-running job is the workflow that
brings both conditions together: while it is Running the controller polls the
Agent's reachability and sync freshness and records True/WorkerReachable and
False/WorkerSyncFresh on the Job.

Real cluster only: the conditions come from a live worker on the test cluster,
which the simulation does not reproduce.
"""
import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _offline_marker(ctx) -> None:
    ctx.assert_eq("job-worker-conditions.carryable", ctx.env.mode, "fake")


def _cond_of(obj, ctype):
    for c in (obj.get("status") or {}).get("conditions") or []:
        if (c.get("type") or "") == ctype:
            return c
    return None


def _wait_condition(ctx, kind, name, ctype, want, reason, timeout_s=150.0):
    last = [None]

    def _check():
        obj = ctx.env.cluster.get(kind, name, ctx.env.namespace) or {}
        c = _cond_of(obj, ctype)
        last[0] = c or None
        if c is not None and (c.get("status") or "") == want and \
                (c.get("reason") or "") == reason:
            return c
        return None

    try:
        return poll_until(_check, timeout=timeout_s, interval=3.0,
                          desc="%s %s condition %s=%s/%s" % (kind, name, ctype, want, reason))
    except TimeoutError:
        return last[0]


def run_job_worker_conditions(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    ns = ctx.env.namespace
    proj = "j584-proj-%s" % engine
    ag = "j584-ag-%s" % engine
    job = "j584-job-%s" % engine
    ctx.env.cluster.create_project(proj, ns, {"displayName": "J584"})
    ctx.env.cluster.create_agent(
        ag, ns,
        {"engine": engine, "workspaceDir": "/workspace",
         "projects": [{"name": proj}]})
    try:
        # A long-running job keeps the worker reachable and synced while the
        # controller reconciles, so both positive conditions are observable.
        ctx.env.cluster.create_job(
            job, ns,
            {"agentRef": {"name": ag}, "project": proj,
             "model": "mock-model-a",
             "description": "RUN: sleep 240"},
            "noop", engine, "probe job worker conditions",
            max_runtime=300, wait_terminal=False)
        c = _wait_condition(ctx, "job", job, "WorkerReachable",
                            "True", "WorkerReachable", timeout_s=150.0)
        ctx.prove_condition("job", "WorkerReachable", "True", "WorkerReachable", c,
                            label="j584.workerreachable")
        c = _wait_condition(ctx, "job", job, "WorkerSyncStale",
                            "False", "WorkerSyncFresh", timeout_s=150.0)
        ctx.prove_condition("job", "WorkerSyncStale", "False", "WorkerSyncFresh", c,
                            label="j584.workersyncfresh")
    finally:
        ctx.env.cluster.delete_kind("job", job, ns)


CASES = [
    CaseSpec(
        case_id="J584-01",
        title="a running Job reports its worker reachable and synced",
        journey="J584",
        description=(
            "A plain long-running Job while Running carries the conditions "
            "WorkerReachable=True/WorkerReachable and WorkerSyncStale="
            "False/WorkerSyncFresh, the positive worker-health states of a "
            "job whose Agent is up and in sync."),
        run=run_job_worker_conditions,
    ),
]
