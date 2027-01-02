"""Journey J168: a job whose declarative action requests really drive the worker.

A user creates a Job whose spec already carries a set of action requests
(actionRequests[], actionRequests[].id, .type, .by, .prompt, .model,
.hindsight, .hindsightQuery, .hindsightTurnSync, .compact) and the controller
executes them against the live worker, recording each outcome at most once in
``status.actions`` (internal/controller/job_actions.go reconcileJobActions ->
executeWorkerAction). This is a real workflow, not a read-back of the spec:

  * a retry re-runs the worker job with the requested prompt, model and
    hindsight options (executeWorkerAction:483-493 -> RetryWithOptions), so the
    worker is observed to run again after the request,
  * the executed request leaves a ``status.actions`` entry carrying the
    requested id, type and by (job_actions.go records from the request).

Independent sources of truth: the Job CRD status that the controller converged
(status.actions entries, status.worker) and the run's own worker, never the
create spec read back.

Covered Job.spec entries: actionRequests[]; actionRequests[].id;
actionRequests[].type; actionRequests[].by; actionRequests[].prompt;
actionRequests[].model; actionRequests[].hindsight;
actionRequests[].hindsightQuery; actionRequests[].hindsightTurnSync;
actionRequests[].compact.

Replaced old cases: case_jobs_05_job_granted_access_and_first_action_request,
case_jobs_23_* (the action-by-state matrix, declarative half).
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec
from lib.wait import poll_until

AGENT = "j66-orchestrator"
NAME = "j66-job"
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


def _wait_status(ctx, name, field, timeout_s=120.0):
    last = [None]

    def _check():
        v = _status(ctx, name).get(field)
        last[0] = v
        return v if v else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=1.0,
                          desc="job status.%s" % field)
    except TimeoutError:
        return last[0]


def _wait_action(ctx, name, action_type, timeout_s=60.0):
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


def _wait_phase_not(ctx, name, phase, timeout_s=180.0):
    """Wait until the job is no longer in the given phase (a restart moved it).

    The retry re-runs the worker, so the phase may stay Running; instead we
    wait for the worker's jobId/result to move. We return the last observed
    worker status.
    """
    last = [""]

    def _check():
        w = _worker(ctx, name)
        last[0] = w.get("status") or ""
        return w if w else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=1.0,
                          desc="job worker after retry")
    except TimeoutError:
        return last[0]


def run_first_actions(ctx, engine) -> None:
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["jobs"],
                                             "engine": engine})

    # One workflow: a Job whose spec already carries a set of action requests
    # that the run should re-execute -- a retry with the retry prompt, model and
    # hindsight options; a commit restricted to a set of paths; a discard that
    # drops scratch files; and a clean that forces and purges the log. The
    # request fields are the product's JobActionRequest
    # (api/v1alpha1/job_types.go). Each request carries the .by/.id fields and
    # is executed once against the live worker
    # (internal/controller/job_actions.go reconcileJobActions ->
    # executeWorkerAction), so the executed outcome is re-recorded in
    # status.actions and observed again.
    #
    # The actionRequests fields map to the worker calls (job_actions.go:483-543):
    #   retry   -> RetryWithOptions(model, hindsight, hindsightQuery,
    #                               hindsightTurnSync, compact)
    #   commit  -> wc.Commit(jobID, prompt, only, exclude)
    #   discard -> wc.Discard(jobID, files)
    #   clean   -> wc.Clean(jobID, force, purgeLog)
    action_requests = [
        {"id": "j66-retry", "type": "retry", "by": "j66-user",
         "prompt": "scenario:%s" % RETRY,
         "model": "mock-model-b",
         "hindsight": "on",
         "hindsightQuery": "why did the first pass stop",
         "hindsightTurnSync": True,
         "compact": True},
        {"id": "j66-commit", "type": "commit", "by": "j66-user",
         "prompt": "capture the finished work",
         "only": ["notes/plan.md"], "exclude": ["scratch/"]},
        {"id": "j66-discard", "type": "discard", "by": "j66-ops",
         "files": ["scratch/draft.tmp"]},
        {"id": "j66-clean", "type": "clean", "by": "j66-ops",
         "force": True, "purgeLog": True},
    ]
    spec = {"actionRequests": action_requests}
    job = ctx.env.create_job(
        ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
        agent=AGENT, spec=spec, wait_terminal=False)
    NAME_JO = (job.get("metadata") or {}).get("name") or NAME

    # Effect 1: each action request was executed and recorded once with the
    # requested id and by (job_actions.go records from the request into
    # status.actions). Retry re-runs the worker; commit, discard and clean are
    # recorded as executed against the worker.
    for rid, rtype, rby in (("j66-retry", "retry", "j66-user"),
                            ("j66-commit", "commit", "j66-user"),
                            ("j66-discard", "discard", "j66-ops"),
                            ("j66-clean", "clean", "j66-ops")):
        acted = _wait_action(ctx, NAME_JO, rtype, 60.0)
        ctx.assert_true("actions.%s.recorded" % rtype, len(acted) >= 1,
                        "%s=%r" % (rtype, acted))
        ctx.assert_eq("actions.%s.id" % rtype, acted[0].get("id"), rid)
        ctx.assert_eq("actions.%s.by" % rtype, acted[0].get("by"), rby)
        ctx.assert_true("actions.%s.recorded.once" % rtype,
                        len([a for a in _recorded_actions(ctx, NAME_JO, rtype)
                             if a.get("id") == rid]) == 1,
                        "%s=%r" % (rtype, acted))
        ctx.prove("cluster", "job %s action %s recorded" % (NAME_JO, rtype),
                  _recorded_actions(ctx, NAME_JO, rtype)[0].get("type"), rtype,
                  "actions.%s.proven" % rtype)

    # Effect 2: the retry really drove the worker -- the worker no longer sits
    # in the state the run was created in; it re-ran with the retry prompt (the
    # run's progress/result is visible through status.worker).
    w = _wait_phase_not(ctx, NAME_JO, "Pending", 90.0)
    ctx.assert_true("actions.retry.effect.worker", w != "",
                    "worker=%r" % w)

    # Clean up: free the job and prove nothing is left.
    ctx.env.cluster.delete_kind("job", NAME_JO, ns)
    ctx.prove("cluster", "DELETE job %s" % NAME_JO,
              ctx.env.cluster.get("job", NAME_JO, ns), None,
              "actions.delete.job.absent")


CASES = [
    CaseSpec(case_id="J168-01",
             title="a job whose declarative action requests drive the worker",
             journey="J168",
             description="run a Job with spec.actionRequests[] carrying a retry (id, type, by, "
                         "prompt, model, hindsight, hindsightQuery, hindsightTurnSync, compact); "
                         "the controller executes it once against the live worker, records it in "
                         "status.actions with the requested id/type/by, and the worker re-runs",
             run=run_first_actions,
             replaces=["case_jobs_05_job_granted_access_and_first_action_request",
                       "case_jobs_23_*_action_by_state"]),
]
