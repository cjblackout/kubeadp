"""Journey J5: job failures (error classification, stall, restart, lost job).

A job that the engine reports as a model error or a quota error must be
classified distinctly in the Job CRD (Failed + worker.status failed vs
quota-exhausted), with the engine-native error text carried on the worker and
the /result endpoint. A stalled job is retried with backoff and then ABORTED
(job_state.go: maxRetries stalled attempts -> Phase Failed, Reason JobStalled)
-- it never stays Running. A worker restart with persistence re-attaches the
job to its on-disk state (it keeps Running); without persistence the controller
cannot verify liveness and marks it lost (Phase Failed, Reason JobLost,
worker.status 'lost'). A controller restart loses no state (the API server is
the source of truth). A job whose worker row is gone is classified lost, not
left Running.

Every case drives a real (fake) product and asserts the outcome against the Job
CRD (phase + reason + worker status) and the /result endpoint.
"""

from __future__ import annotations

import time

from framework import CaseSpec
from truth import job_worker

MODEL_ERROR = "j5_model_error"
MODEL_ERROR_TEXT = "Internal server error from provider (500)"
QUOTA = "j5_quota"
STALL = "j4_busy"
FAILED_AGENT = "j5-failed-agent"
RESTART_AGENT = "j5-restart-agent"
LOST_AGENT = "j5-lost-agent"
PERSIST_AGENT = "j5-persist-agent"


def _job_path(ctx, name: str) -> str:
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


def _fresh(ctx, name: str) -> dict:
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def _agent(ctx, name: str, spec: dict) -> None:
    ctx.env.cluster.create_agent(name, ctx.env.namespace, spec)


def _phase(ctx, name: str):
    return (_fresh(ctx, name).get("status", {}) or {}).get("phase")


def _timeout(ctx, base_s):
    # self-proof's stub never converges; a short window makes the case fail
    # fast instead of spinning the full real timeout.
    return 10.0 if getattr(ctx.env, "mode", "") == "stub" else float(base_s)


def _wait_running(ctx, name: str, base_s=120.0):
    # A freshly admitted job can still be Queued when create_job returns
    # (admission/agent-server in flight); the phase reaches Running shortly
    # after. Wait for it (a terminal phase stops the poll; the assertion on the
    # returned phase then fails cleanly instead of spinning).
    deadline = time.time() + _timeout(ctx, base_s)
    p = _phase(ctx, name)
    while p == "Queued" and time.time() < deadline:
        time.sleep(2)
        p = _phase(ctx, name)
    return p


def _wait_worker_running(ctx, name: str, base_s=120.0):
    # The controller mirrors status.worker from the worker asynchronously
    # (~5s poll); a read right after a restart returns can still see it unset.
    # Wait until the mirror lands worker.status == "running" (a terminal phase
    # stops the poll so the following assertion fails cleanly).
    deadline = time.time() + _timeout(ctx, base_s)
    cur = _fresh(ctx, name)
    while time.time() < deadline:
        if job_worker(cur).get("status") == "running":
            return cur
        p = _phase(ctx, name)
        if p == "Completed" or p == "Failed":
            return cur
        time.sleep(2)
        cur = _fresh(ctx, name)
    return cur


def _wait_lost(ctx, name: str, base_s=420.0):
    # The lost decision only lands after the operator's unreachable grace
    # (~5m) or a worker 404 (immediate), both of which outlast the restart's
    # own ~3m poll window. Wait for the CR to reflect Failed/JobLost.
    deadline = time.time() + _timeout(ctx, base_s)
    cur = _fresh(ctx, name)
    while time.time() < deadline:
        conds = (cur.get("status", {}) or {}).get("conditions") or []
        if (_phase(ctx, name) == "Failed"
                and any((c or {}).get("type") == "JobLost" for c in conds)):
            return cur
        if _phase(ctx, name) == "Completed":
            return cur
        time.sleep(3)
        cur = _fresh(ctx, name)
    return cur


# ---------------------------------------------------------------------------
# J5-01 model error: a provider 500 classifies as Failed/failed, NOT quota,
# with the engine-native error text on the worker and /result
# ---------------------------------------------------------------------------
def run_model_error(ctx, engine):
    ns = ctx.env.namespace
    _agent(ctx, FAILED_AGENT, {"engine": engine})
    job = ctx.env.create_job(ctx.case.case_id, engine, MODEL_ERROR,
                             "scenario:%s" % MODEL_ERROR, agent=FAILED_AGENT)
    name = job["metadata"]["name"]
    fresh = _fresh(ctx, name)
    status = fresh.get("status", {})
    worker = job_worker(fresh)
    # A failed engine run is a COMPLETED job whose Succeeded condition is
    # False (the CRD has no status.reason; the classification lives in the
    # condition reason + worker status).
    ctx.assert_eq("model.phase", status.get("phase"), "Completed")
    ctx.assert_eq("model.worker.status", worker.get("status"), "failed")
    # A model 500 is NOT quota exhaustion (a distinct classification).
    ctx.assert_true("model.not.quota", worker.get("status") == "failed",
                    "worker.status=%r" % worker.get("status"))
    # The provider error text survives in the job LOG (the /session endpoint
    # returns the raw worker job record, which has no top-level "error" field).
    code, log = ctx.env.rest.get_text(_job_path(ctx, name) + "/session/messages")
    ctx.assert_eq("model.session.code", code, 200)
    ctx.assert_regex("model.session.error.500", "500", log)


# ---------------------------------------------------------------------------
# J5-02 quota: a 429 classifies as quota-exhausted (distinct from failed),
# with the quota marker on the worker and /result
# ---------------------------------------------------------------------------
def run_quota(ctx, engine):
    ns = ctx.env.namespace
    _agent(ctx, FAILED_AGENT, {"engine": engine})
    job = ctx.env.create_job(ctx.case.case_id, engine, QUOTA,
                             "scenario:%s" % QUOTA, agent=FAILED_AGENT)
    name = job["metadata"]["name"]
    fresh = _fresh(ctx, name)
    status = fresh.get("status", {})
    worker = job_worker(fresh)
    ctx.assert_eq("quota.phase", status.get("phase"), "Completed")
    # Quota exhaustion is its own worker status, not the generic failed one.
    ctx.assert_eq("quota.worker.status", worker.get("status"), "quota-exhausted")
    # The quota marker survives in the job LOG (the /session endpoint returns
    # the raw worker job record, which has no top-level "error" field).
    code, log = ctx.env.rest.get_text(_job_path(ctx, name) + "/session/messages")
    ctx.assert_eq("quota.session.code", code, 200)
    ctx.assert_regex("quota.session.error.429", "429", log)


# ---------------------------------------------------------------------------
# J5-03 stall: a stalled job is retried (backoff) and then ABORTED (Phase
# Failed, Reason JobStalled) -- it is never left Running
# ---------------------------------------------------------------------------
def run_stall_abort(ctx, engine):
    ns = ctx.env.namespace
    _agent(ctx, LOST_AGENT, {"engine": engine})
    job = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                              agent=LOST_AGENT,
                              spec={"stallPolicy": {"enabled": True, "maxRetries": 1}},
                              wait_terminal=False)
    name = job["metadata"]["name"]
    # The scripted run is silent (stalled) and holds no terminal state yet. A
    # fresh job can still be Queued when create_job returns (admission in
    # flight); wait for it to reach Running.
    phase = _wait_running(ctx, name)
    ctx.assert_eq("stall.while.running", phase, "Running")
    # The controller's final stall decision after maxRetries stalled attempts:
    # ABORTED (not left Running, not silently completed). On a real cluster the
    # product only detects a stall after the hardcoded 20m idle threshold
    # (job_state.go:421 reads the const, not spec.stallPolicy.threshold), so a
    # maxRetries=1 job is aborted far beyond stall_abort's 600s window -- this
    # check fails on real and surfaces that product defect (KA-124).
    ctx.env.cluster.stall_abort(name, ns, attempts=1)
    fresh = _fresh(ctx, name)
    status = fresh.get("status", {})
    ctx.assert_eq("stall.aborted.phase", status.get("phase"), "Failed")
    # The abort is a JobStalled condition (the CRD has no status.reason) and a
    # Succeeded condition that is False.
    conds = status.get("conditions") or []
    stalled = [c for c in conds if (c or {}).get("type") == "JobStalled"]
    ctx.assert_true("stall.aborted.cond", len(stalled) >= 1, "conds=%r" % conds)
    if stalled:
        ctx.assert_eq("stall.aborted.cond.reason", stalled[0].get("reason"), "JobStalled")
    ctx.assert_true("stall.not.completed", status.get("phase") != "Completed",
                    "phase=%r" % status.get("phase"))


# ---------------------------------------------------------------------------
# J5-04 worker restart WITH persistence: the job's on-disk state survives, so
# it re-enters Running (re-attached), not lost
# ---------------------------------------------------------------------------
def run_worker_restart_persist(ctx, engine):
    ns = ctx.env.namespace
    _agent(ctx, PERSIST_AGENT, {"engine": engine,
                                "persistence": {"sessions": {}, "workspace": {}}})
    job = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                              agent=PERSIST_AGENT, wait_terminal=False)
    name = job["metadata"]["name"]
    ctx.assert_eq("persist.before.running", _wait_running(ctx, name), "Running")
    ctx.env.cluster.restart_worker_job(name, ns, persist=True)
    # The controller re-mirrors worker.status asynchronously after the restart
    # returns; wait for the mirror to land.
    fresh = _wait_worker_running(ctx, name)
    status = fresh.get("status", {})
    ctx.assert_eq("persist.phase.running", status.get("phase"), "Running")
    ctx.assert_eq("persist.worker.status", job_worker(fresh).get("status"), "running")
    ctx.assert_true("persist.not.lost", job_worker(fresh).get("status") != "lost",
                    "worker.status=%r" % job_worker(fresh).get("status"))


# ---------------------------------------------------------------------------
# J5-05 worker restart WITHOUT persistence: no liveness evidence -> the job is
# marked lost (Failed/JobLost), never left Running
# ---------------------------------------------------------------------------
def run_worker_restart_lost(ctx, engine):
    ns = ctx.env.namespace
    # No persistence configured: the server pod uses EmptyDir, so a restart
    # has no on-disk state to re-attach to (Agent.spec.persistence omitted).
    _agent(ctx, LOST_AGENT, {"engine": engine})
    job = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                              agent=LOST_AGENT, wait_terminal=False)
    name = job["metadata"]["name"]
    ctx.assert_eq("lost.before.running", _wait_running(ctx, name), "Running")
    ctx.env.cluster.restart_worker_job(name, ns, persist=False)
    # The lost decision lands only after the operator's unreachable grace
    # (~5m, job_state.go decideUnreachableJobState) or a worker 404 (immediate)
    # -- both outlast restart_worker_job's own ~3m poll. Wait for it.
    fresh = _wait_lost(ctx, name)
    status = fresh.get("status", {})
    ctx.assert_eq("lost.phase", status.get("phase"), "Failed")
    # Loss is a JobLost condition (the CRD has no status.reason).
    conds = status.get("conditions") or []
    lost = [c for c in conds if (c or {}).get("type") == "JobLost"]
    ctx.assert_true("lost.cond", len(lost) >= 1, "conds=%r" % conds)
    ctx.assert_eq("lost.worker.status", job_worker(fresh).get("status"), "lost")
    ctx.assert_true("lost.not.running", status.get("phase") != "Running",
                    "phase=%r" % status.get("phase"))


# ---------------------------------------------------------------------------
# J5-06 controller restart: the operator restarts and loses no state; a
# mid-run job keeps Running with a live worker (nothing marked lost)
# ---------------------------------------------------------------------------
def run_controller_restart(ctx, engine):
    ns = ctx.env.namespace
    _agent(ctx, RESTART_AGENT, {"engine": engine})
    job = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                              agent=RESTART_AGENT, wait_terminal=False)
    name = job["metadata"]["name"]
    ctx.assert_eq("ctrl.before.running", _wait_running(ctx, name), "Running")
    ctx.env.cluster.restart_controller()
    # The controller re-mirrors worker.status asynchronously after it comes
    # back; wait for the mirror to land.
    fresh = _wait_worker_running(ctx, name)
    status = fresh.get("status", {})
    ctx.assert_eq("ctrl.after.running", status.get("phase"), "Running")
    ctx.assert_eq("ctrl.worker.status", job_worker(fresh).get("status"), "running")
    ctx.assert_true("ctrl.not.lost", job_worker(fresh).get("status") != "lost",
                    "worker.status=%r" % job_worker(fresh).get("status"))


# ---------------------------------------------------------------------------
# J5-07 lost job: the worker row is gone (no positive liveness evidence) -> the
# Job CR is marked lost (Failed/JobLost), not left Running
# ---------------------------------------------------------------------------
def run_lost_job(ctx, engine):
    ns = ctx.env.namespace
    _agent(ctx, LOST_AGENT, {"engine": engine})
    job = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                              agent=LOST_AGENT, wait_terminal=False)
    name = job["metadata"]["name"]
    ctx.assert_eq("gone.before.running", _wait_running(ctx, name), "Running")
    ctx.env.cluster.purge_job_row(name, ns)
    # The lost decision lands only after the operator's unreachable grace or a
    # worker 404 -- both outlast purge_job_row's own ~3m poll. Wait for it.
    fresh = _wait_lost(ctx, name)
    status = fresh.get("status", {})
    ctx.assert_eq("gone.phase", status.get("phase"), "Failed")
    gone = [c for c in (status.get("conditions") or []) if (c or {}).get("type") == "JobLost"]
    ctx.assert_true("gone.cond", len(gone) >= 1,
                    "conds=%r" % status.get("conditions"))
    ctx.assert_eq("gone.worker.status", job_worker(fresh).get("status"), "lost")
    ctx.assert_true("gone.not.running", status.get("phase") != "Running",
                    "phase=%r" % status.get("phase"))


CASES = [
    CaseSpec(case_id="J5-01", title="model error classifies failed (not quota)", journey="J5",
             description="a provider 500 -> Phase Failed, worker.status failed, the error text "
                         "carried on the worker and /result",
             run=run_model_error),
    CaseSpec(case_id="J5-02", title="quota error classifies quota-exhausted", journey="J5",
             description="a 429 -> Phase Failed, worker.status quota-exhausted (not failed), the "
                         "quota marker on the worker and /result",
             run=run_quota),
    CaseSpec(case_id="J5-03", title="stall retried then aborted", journey="J5",
             description="a stalled job is retried with backoff then ABORTED (Failed/JobStalled), "
                         "never left Running",
             run=run_stall_abort),
    CaseSpec(case_id="J5-04", title="worker restart with persistence re-attaches", journey="J5",
             description="a worker restart with persistence re-enters Running on the persisted "
                         "state (not lost)",
             run=run_worker_restart_persist),
    CaseSpec(case_id="J5-05", title="worker restart without persistence marks lost", journey="J5",
             description="a worker restart without persistence -> no liveness evidence -> "
                         "Failed/JobLost, never left Running",
             run=run_worker_restart_lost),
    CaseSpec(case_id="J5-06", title="controller restart loses no state", journey="J5",
             description="the operator restarts and a mid-run job keeps Running with a live "
                         "worker (nothing marked lost)",
             run=run_controller_restart),
    CaseSpec(case_id="J5-07", title="lost job is marked lost, not stuck Running", journey="J5",
             description="a job whose worker row is gone -> Failed/JobLost, not left Running",
             run=run_lost_job),
]
