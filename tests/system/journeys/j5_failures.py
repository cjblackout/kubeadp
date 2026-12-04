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
    ctx.assert_eq("model.phase", status.get("phase"), "Failed")
    ctx.assert_eq("model.worker.status", worker.get("status"), "failed")
    # A model 500 is NOT quota exhaustion (a distinct classification).
    ctx.assert_true("model.not.quota", worker.get("status") == "failed",
                    "worker.status=%r" % worker.get("status"))
    # The provider error text survives to the worker and the /result endpoint.
    ctx.assert_regex("model.worker.error.500", "500", worker.get("error", ""))
    code, body = ctx.env.rest.get_json(_job_path(ctx, name) + "/result")
    ctx.assert_eq("model.result.code", code, 200)
    ctx.assert_eq("model.result.status", (body or {}).get("status"), "failed")
    ctx.assert_regex("model.result.error.500", "500", (body or {}).get("error", ""))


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
    ctx.assert_eq("quota.phase", status.get("phase"), "Failed")
    # Quota exhaustion is its own worker status, not the generic failed one.
    ctx.assert_eq("quota.worker.status", worker.get("status"), "quota-exhausted")
    ctx.assert_regex("quota.worker.error.429", "429", worker.get("error", ""))
    code, body = ctx.env.rest.get_json(_job_path(ctx, name) + "/result")
    ctx.assert_eq("quota.result.code", code, 200)
    ctx.assert_eq("quota.result.status", (body or {}).get("status"), "quota-exhausted")
    ctx.assert_regex("quota.result.error.429", "429", (body or {}).get("error", ""))


# ---------------------------------------------------------------------------
# J5-03 stall: a stalled job is retried (backoff) and then ABORTED (Phase
# Failed, Reason JobStalled) -- it is never left Running
# ---------------------------------------------------------------------------
def run_stall_abort(ctx, engine):
    ns = ctx.env.namespace
    _agent(ctx, LOST_AGENT, {"engine": engine})
    job = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                             agent=LOST_AGENT,
                             spec={"stallPolicy": {"enabled": True, "maxRetries": 1}})
    name = job["metadata"]["name"]
    # The scripted run is silent (stalled) and holds no terminal state yet.
    ctx.assert_eq("stall.while.running", _fresh(ctx, name).get("status", {}).get("phase"),
                  "Running")
    # The controller's final stall decision after maxRetries stalled attempts:
    # ABORTED (not left Running, not silently completed).
    ctx.env.cluster.stall_abort(name, ns, attempts=1)
    fresh = _fresh(ctx, name)
    status = fresh.get("status", {})
    ctx.assert_eq("stall.aborted.phase", status.get("phase"), "Failed")
    ctx.assert_eq("stall.aborted.reason", status.get("reason"), "JobStalled")
    ctx.assert_eq("stall.aborted.worker.status", job_worker(fresh).get("status"), "stalled")
    # The job did NOT reach a terminal-by-completion state.
    ctx.assert_true("stall.not.completed", status.get("phase") != "Completed",
                    "phase=%r" % status.get("phase"))


# ---------------------------------------------------------------------------
# J5-04 worker restart WITH persistence: the job's on-disk state survives, so
# it re-enters Running (re-attached), not lost
# ---------------------------------------------------------------------------
def run_worker_restart_persist(ctx, engine):
    ns = ctx.env.namespace
    _agent(ctx, PERSIST_AGENT, {"engine": engine, "persistence": True})
    job = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                             agent=PERSIST_AGENT)
    name = job["metadata"]["name"]
    ctx.assert_eq("persist.before.running", _fresh(ctx, name).get("status", {}).get("phase"),
                  "Running")
    ctx.env.cluster.restart_worker_job(name, ns, persist=True)
    fresh = _fresh(ctx, name)
    status = fresh.get("status", {})
    ctx.assert_eq("persist.phase.running", status.get("phase"), "Running")
    ctx.assert_eq("persist.worker.status", job_worker(fresh).get("status"), "running")
    ctx.assert_eq("persist.reason.cleared", status.get("reason"), None)


# ---------------------------------------------------------------------------
# J5-05 worker restart WITHOUT persistence: no liveness evidence -> the job is
# marked lost (Failed/JobLost), never left Running
# ---------------------------------------------------------------------------
def run_worker_restart_lost(ctx, engine):
    ns = ctx.env.namespace
    _agent(ctx, LOST_AGENT, {"engine": engine, "persistence": False})
    job = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                             agent=LOST_AGENT)
    name = job["metadata"]["name"]
    ctx.assert_eq("lost.before.running", _fresh(ctx, name).get("status", {}).get("phase"),
                  "Running")
    ctx.env.cluster.restart_worker_job(name, ns, persist=False)
    fresh = _fresh(ctx, name)
    status = fresh.get("status", {})
    ctx.assert_eq("lost.phase", status.get("phase"), "Failed")
    ctx.assert_eq("lost.reason", status.get("reason"), "JobLost")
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
                             agent=RESTART_AGENT)
    name = job["metadata"]["name"]
    ctx.assert_eq("ctrl.before.running", _fresh(ctx, name).get("status", {}).get("phase"),
                  "Running")
    ctx.env.cluster.restart_controller()
    fresh = _fresh(ctx, name)
    status = fresh.get("status", {})
    ctx.assert_eq("ctrl.after.running", status.get("phase"), "Running")
    ctx.assert_eq("ctrl.worker.status", job_worker(fresh).get("status"), "running")
    ctx.assert_eq("ctrl.reason", status.get("reason"), None)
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
                             agent=LOST_AGENT)
    name = job["metadata"]["name"]
    ctx.assert_eq("gone.before.running", _fresh(ctx, name).get("status", {}).get("phase"),
                  "Running")
    ctx.env.cluster.purge_job_row(name, ns)
    fresh = _fresh(ctx, name)
    status = fresh.get("status", {})
    ctx.assert_eq("gone.phase", status.get("phase"), "Failed")
    ctx.assert_eq("gone.reason", status.get("reason"), "JobLost")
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
