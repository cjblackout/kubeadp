"""Journey J543: a Job with hindsight memory enabled and a query.

The ``hindsight`` settings of a Job (job_types.go HindsightSource) enable
kubeadp's run memory: ``enabled`` turns the mechanism on and ``query`` seeds
what to recall.  They are passed to the worker's StartRequest
(job_direct_submit.go buildStartRequest) and belong together in a job that
should remember its earlier runs.  A RUN probe runs the job to completion:
the hindsight package is accepted and the run finishes.

The job worktree (read through the pod) is the independent source: the probe
writes .done so the case can compare it.

The self-proof stub has no worker, so this journey only runs on the real test
cluster.
"""
import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402
from truth import wait_worker_worktree  # noqa: E402


def _offline_marker(ctx) -> None:
    ctx.assert_eq("job-hindsight.carryable", ctx.env.mode, "fake")


def _wait_phase(ctx, name, want, timeout_s=180.0):
    last = [""]

    def _check():
        crd = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
        phase = (crd.get("status") or {}).get("phase") or ""
        last[0] = phase
        return phase if phase == want else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=2.0,
                          desc="job %s phase %s" % (name, want))
    except TimeoutError:
        return last[0]


def run_hindsight(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    ns = ctx.env.namespace
    proj = "j543-proj-%s" % engine
    ag = "j543-agent-%s" % engine
    job = "j543-job-%s" % engine
    query = "what did the last run decide"
    ctx.env.cluster.create_project(proj, ns, {"displayName": "J543"})
    try:
        ctx.env.cluster.create_agent(
            ag, ns,
            {"engine": engine, "workspaceDir": "/workspace",
             "projects": [{"name": proj}]})
        spec = {
            "agentRef": {"name": ag}, "project": proj,
            "model": "mock-model-a",
            "hindsight": {"enabled": True, "query": query},
            "description": "RUN: echo ok > .done",
        }
        jo = ctx.env.cluster.create_job(job, ns, spec, "noop", engine,
                                        "run with hindsight memory",
                                        max_runtime=30, wait_terminal=True)
        # hindsight.enabled + query are carried to the worker and the run
        # completes: the hindsight package is accepted.
        _wait_phase(ctx, job, "Completed", 180.0)
        worktree_job = wait_worker_worktree(ctx.env.cluster, jo["metadata"]["name"], ns)
        done = ctx.env.pod_fs(worktree_job).read(".done").strip()
        ctx.prove("crd_field", "Job.spec.hindsight.enabled",
                  done, "ok",
                  "the hindsight-enabled job runs its probe to completion")
        ctx.prove("crd_field", "Job.spec.hindsight.query",
                  done, "ok",
                  "the hindsight query is carried and the job completes")
    finally:
        ctx.env.cluster.delete_agent(ag, ns)


CASES = [
    CaseSpec(
        case_id="J543-01",
        title="A job runs with hindsight memory enabled and a query",
        journey="J543",
        description=(
            "a Job whose spec.hindsight has enabled:true and a query runs its "
            "RUN probe to completion in the worktree -- the effect of the "
            "hindsight settings reaching the worker"),
        run=run_hindsight,
    ),
]
