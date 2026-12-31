"""Journey J468: the pending runs before the worker knows them.

A run is Pending while the controller cannot submit it
(job_state.go decidePreJobIDState: Pending "Job is pending
initialization"). While the agent's pod is still coming up, every
submitted run stays Pending; once the worker answers, the runs past the
worker's parallel limit queue (Pending--capacity-->Queued) and the
first runs start (Pending--worker-start-->Running, the legacy path).
Each sequence observes both of its transitions on the same run, read
back from the cluster.
"""

from __future__ import annotations

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

ENGINES = ["opencode"]
_WORKER_PARALLEL = 3
_JOB_SPEC = {"agentRef": {}, "project": "mock-project",
             "model": "mock-model-a", "description": "scenario:noop"}


def _phase(ctx, name):
    obj = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
    return (obj.get("status") or {}).get("phase") or ""


def _submit_raw(ctx, name, cleanup, agent):
    """Apply the Job CR directly (the runner's create_job would wait for
    Running/Queued and hide the Pending phase) and observe the submit
    once the run reads back Pending."""
    spec = dict(_JOB_SPEC)
    spec["agentRef"] = {"name": agent}
    ctx.env.cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job",
        "metadata": {"name": name, "namespace": ctx.env.namespace},
        "spec": spec,
    })
    cleanup.add(lambda n=name: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                "delete job " + name)
    last = [""]
    try:
        def _pending():
            last[0] = _phase(ctx, name)
            return last[0] if last[0] == "Pending" else None
        poll_until(_pending, timeout=60.0, interval=0.5,
                   desc="job %s Pending" % name)
    except TimeoutError:
        ctx.fail("j468.%s.pending" % name,
                 "the run never read back Pending: %r" % last[0])
        return
    ctx.observe("job", "submit", "new", "Pending", key="job/" + name,
                observed="Pending")


def _wait_ready(ctx, cluster, ns, agent, timeout=300.0):
    """Wait until the agent reads back ready (the pod is up)."""

    def _ready():
        obj = cluster.get("agent", agent, ns) or {}
        return obj if (obj.get("status") or {}).get("ready") is True else None
    try:
        poll_until(_ready, timeout=timeout, interval=3.0,
                   desc="agent %s ready" % agent)
    except TimeoutError:
        ctx.fail("j468.ready", "the agent %s never became ready" % agent)


def run_pending_capacity(ctx, engine):
    """While the agent starts, the runs stay Pending; past the worker's
    parallel limit one of them queues instead of starting."""
    ns = ctx.env.namespace
    cluster = ctx.env.cluster
    with CleanupStack() as cleanup:
        agent = "sys-j468-cap-%s" % engine
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cluster.create_agent(agent, ns, {"engine": engine,
                                         "workspaceDir": "/workspace"})
        jobs = ["sys-j468-cap-%d-%s" % (n, engine)
                for n in range(1, _WORKER_PARALLEL + 2)]
        for name in jobs:
            _submit_raw(ctx, name, cleanup, agent)
        _wait_ready(ctx, cluster, ns, agent)

        picked = [""]

        def _queued():
            for name in jobs:
                if _phase(ctx, name) == "Queued":
                    picked[0] = name
                    return name
            return None
        try:
            poll_until(_queued, timeout=180.0, interval=2.0,
                       desc="one of the runs queues")
        except TimeoutError:
            ctx.fail("j468.capacity.queued",
                     "no run queued past the worker's limit: %s"
                     % ", ".join("%s=%s" % (n, _phase(ctx, n))
                                 for n in jobs))
            return
        ctx.observe("job", "capacity", "Pending", "Queued",
                    key="job/" + picked[0], observed="Queued")


def run_pending_start(ctx, engine):
    """While the agent starts, the run stays Pending; a free worker
    starts it straight away."""
    ns = ctx.env.namespace
    cluster = ctx.env.cluster
    with CleanupStack() as cleanup:
        agent = "sys-j468-start-%s" % engine
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cluster.create_agent(agent, ns, {"engine": engine,
                                         "workspaceDir": "/workspace"})
        job = "sys-j468-start-run-%s" % engine
        _submit_raw(ctx, job, cleanup, agent)
        _wait_ready(ctx, cluster, ns, agent)
        last = [""]

        def _running():
            last[0] = _phase(ctx, job)
            return last[0] if last[0] == "Running" else None
        try:
            poll_until(_running, timeout=240.0, interval=2.0,
                       desc="job %s Running" % job)
        except TimeoutError:
            ctx.fail("j468.start.running",
                     "the run never started: %r" % last[0])
            return
        ctx.observe("job", "worker-start", "Pending", "Running",
                    key="job/" + job, observed="Running")


CASES = [
    CaseSpec("J468-01", "the pending run queues past the worker's limit",
             "corrections", "the submits wait for the agent, one queues",
             run=run_pending_capacity),
    CaseSpec("J468-02", "the pending run starts on the free worker",
             "corrections", "the submit waits for the agent, then runs",
             run=run_pending_start),
]
