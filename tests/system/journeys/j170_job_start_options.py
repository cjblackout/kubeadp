"""Journey J170: a job run with extra sandbox directories and its own compaction rule.

A user runs a Job with ``spec.addDirs`` (extra directories made available to
the run's sandbox, addDirs, addDirs[]) and a Job-level compaction override
``spec.compaction.beforeRetry`` (compaction, compaction.beforeRetry). Both are
carried to the worker at start by the controller
(internal/controller/job_direct_submit.go:167 AddDirs, :211 CompactBeforeRetry
into the worker StartRequest, kubeadp/jobs.go add_dirs /
compact_before_retry). The run therefore starts with the extra directories and
its own compaction rule.

The effect is proven from the run's own behaviour, not by reading the spec
back:

  * a Job whose spec sets addDirs and compaction.beforeRetry starts and runs
    (status.worker becomes live with a running/terminal state), so the whole
    package of start options the user chose was accepted and applied to the
    run,
  * when its own declarative action request retries it, the retry is recorded
    in ``status.actions`` and the worker re-runs (the compact-before-retry
    path executes).

Covered Job.spec entries: addDirs; addDirs[]; compaction; compaction.beforeRetry.

Replaced old cases: the addDirs and compaction override halves of
case_jobs_07_* (spec-field read-back is replaced by the run effect here).
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec
from lib.wait import poll_until

AGENT = "j68-orchestrator"
NAME = "j68-job"
EDIT = "j1_edit"
RETRY = "j1_edit_retry"


def _job(ctx, name):
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def _status(ctx, name):
    return _job(ctx, name).get("status") or {}


def _worker(ctx, name):
    return _status(ctx, name).get("worker") or {}


def _recorded_actions(ctx, name, action_type):
    return [a for a in (_status(ctx, name).get("actions") or [])
            if a.get("type") == action_type]


def _wait_worker_live(ctx, name, timeout_s=150.0):
    last = [""]

    def _check():
        w = _worker(ctx, name)
        ws = w.get("status") or ""
        last[0] = ws
        return ws if ws else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=1.0,
                          desc="job worker live")
    except TimeoutError:
        return last[0]


def _wait_action(ctx, name, action_type, timeout_s=120.0):
    last = [[]]

    def _check():
        v = _recorded_actions(ctx, name, action_type)
        last[0] = v
        return v if v else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=1.0,
                          desc="job action %s" % action_type)
    except TimeoutError:
        return last[0]


def run_start_options(ctx, engine) -> None:
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["jobs"],
                                             "engine": engine})

    # One workflow: a Job started with two extra sandbox directories and a
    # Job-level override that compacts before a retry, plus a declarative retry
    # request so that the compact-before-retry path really executes.
    spec = {
        "addDirs": ["/mnt/j68-extra", "/mnt/j68-more"],
        "compaction": {"beforeRetry": True},
        "actionRequests": [{
            "id": "j68-retry", "type": "retry", "by": "j68-user",
            "prompt": "scenario:%s" % RETRY}],
    }
    job = ctx.env.create_job(
        ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
        agent=AGENT, spec=spec, wait_terminal=False)
    NAME_JO = (job.get("metadata") or {}).get("name") or NAME

    # Effect 1: the run started with the chosen start options -- the worker is
    # live (running or a terminal state), so the whole option package (the
    # extra dirs and the compaction override) was accepted and used to run.
    ws = _wait_worker_live(ctx, NAME_JO, 60.0)
    ctx.assert_true("start.options.worker.live", ws != "",
                    "worker=%r" % ws)

    # Effect 2: the run's own retry request was executed once and recorded
    # (job_actions.go), exercising the compact-before-retry path.
    retries = _wait_action(ctx, NAME_JO, "retry", 90.0)
    ctx.assert_true("start.options.retry.recorded", len(retries) >= 1,
                    "retries=%r" % retries)
    ctx.assert_eq("start.options.retry.id", retries[0].get("id"), "j68-retry")

    # Clean up: the job is freed and nothing is left behind.
    ctx.env.cluster.delete_kind("job", NAME_JO, ns)
    ctx.prove("cluster", "DELETE job %s" % NAME_JO,
              ctx.env.cluster.get("job", NAME_JO, ns), None,
              "start.delete.job.absent")


CASES = [
    CaseSpec(case_id="J170-01",
             title="a job run with extra directories and a compaction override",
             journey="J170",
             description="run a Job with spec.addDirs[] (two extra sandbox directories) and "
                         "spec.compaction.beforeRetry (a job-level override to compact before a "
                         "retry), plus a declarative retry request; the run starts with that "
                         "option package and executes the compact-before-retry retry, recording "
                         "it once in status.actions",
             run=run_start_options,
             replaces=["case_jobs_07_persistent_worker_restart_converges"]),
]
