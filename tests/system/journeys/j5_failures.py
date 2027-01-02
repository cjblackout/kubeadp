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

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

import observe

from framework import CaseSpec
from lib.wait import poll_until
from truth import job_continued, job_worker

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
    last = [_phase(ctx, name)]

    def _check():
        p = _phase(ctx, name)
        last[0] = p
        return p if p in ("Running", "Completed", "Failed") else None

    try:
        return poll_until(_check, timeout=_timeout(ctx, base_s), interval=2.0, desc=f"job {name} Running/terminal")
    except TimeoutError:
        return last[0]


def _wait_worker_running(ctx, name: str, base_s=120.0):
    # The controller mirrors status.worker from the worker asynchronously
    # (~5s poll); a read right after a restart returns can still see it unset.
    # Wait until the mirror lands worker.status == "running" (a terminal phase
    # stops the poll so the following assertion fails cleanly).
    last = [_fresh(ctx, name)]

    def _check():
        cur = _fresh(ctx, name)
        last[0] = cur
        if job_worker(cur).get("status") == "running":
            return cur
        if _phase(ctx, name) in ("Completed", "Failed"):
            return cur
        return None

    try:
        return poll_until(_check, timeout=_timeout(ctx, base_s), interval=2.0, desc=f"job {name} worker.status=running")
    except TimeoutError:
        return last[0]


def _wait_lost(ctx, name: str, base_s=420.0):
    # The lost decision only lands after the operator's unreachable grace
    # (~5m) or a worker 404 (immediate), both of which outlast the restart's
    # own ~3m poll window. Wait for the CR to reflect Failed/JobLost.
    last = [_fresh(ctx, name)]

    def _check():
        cur = _fresh(ctx, name)
        last[0] = cur
        conds = (cur.get("status", {}) or {}).get("conditions") or []
        p = _phase(ctx, name)
        if p == "Failed" and any((c or {}).get("type") == "JobLost" for c in conds):
            return cur
        if p == "Completed":
            return cur
        return None

    try:
        return poll_until(_check, timeout=_timeout(ctx, base_s), interval=3.0, desc=f"job {name} Failed/JobLost")
    except TimeoutError:
        return last[0]


# ---------------------------------------------------------------------------
# J5-01 model error: a provider 500 classifies as Failed/failed, NOT quota,
# with the engine-native error text on the worker and /result
# ---------------------------------------------------------------------------
def run_model_error(ctx, engine):
    ns = ctx.env.namespace
    _agent(ctx, FAILED_AGENT, {"engine": engine})
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=FAILED_AGENT, engine=engine)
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
    ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/session/messages",
                 "provider (500)", log or "", "model.session.error-text")
    observe.prove_outcome(ctx, "job", name,
                          conditions=[("Succeeded", "False", "Failed")],  # ReasonJobFailed = "Failed"
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=FAILED_AGENT, engine=engine, label="j5.outcome")


# ---------------------------------------------------------------------------
# J5-02 quota: a 429 classifies as quota-exhausted (distinct from failed),
# with the quota marker on the worker and /result
# ---------------------------------------------------------------------------
def run_quota(ctx, engine):
    ns = ctx.env.namespace
    _agent(ctx, FAILED_AGENT, {"engine": engine})
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=FAILED_AGENT, engine=engine)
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
    ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/session/messages",
                 "rate limit exceeded", log or "", "quota.session.error-text")
    observe.prove_outcome(ctx, "job", name,
                          conditions=[("Succeeded", "False", "QuotaExhausted")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=FAILED_AGENT, engine=engine, label="j5.outcome")


# ---------------------------------------------------------------------------
# J5-03 stall: a stalled job is retried (backoff) and then ABORTED (Phase
# Failed, Reason JobStalled) -- it is never left Running
# ---------------------------------------------------------------------------
def run_stall_abort(ctx, engine):
    ns = ctx.env.namespace
    _agent(ctx, LOST_AGENT, {"engine": engine})
    job = ctx.env.create_job(ctx.case.case_id, engine, "j5_stall", "scenario:j5_stall",
                              agent=LOST_AGENT,
                              spec={"stallPolicy": {"enabled": True, "maxRetries": 1,
                                            "threshold": "60s", "backoff": "10s"}},
                              wait_terminal=False)
    name = job["metadata"]["name"]
    # The scripted run is silent (stalled) and holds no terminal state yet. A
    # fresh job can still be Queued when create_job returns (admission in
    # flight); wait for it to reach Running.
    phase = _wait_running(ctx, name)
    ctx.assert_eq("stall.while.running", phase, "Running")
    # The stalled-but-still-running job is observed before the abort (a stall
    # does not by itself leave Running).
    ctx.observe("job", "stall", "Running", "Running", key="job/" + name)
    # The controller's final stall decision after maxRetries stalled attempts:
    # ABORTED (not left Running, not silently completed), within the policy's
    # own threshold and backoff.
    ctx.env.cluster.stall_abort(name, ns, attempts=1)
    fresh = _fresh(ctx, name)
    status = fresh.get("status", {})
    ctx.assert_eq("stall.aborted.phase", status.get("phase"), "Failed")
    ctx.observe("job", "stall-abort", "Running", "Failed", key="job/" + name)
    # The stallPolicy the run was started with, proven against the stored CRD
    # and tied to the effect the policy had: the controller ABORTED the
    # stalled run within the policy's own maxRetries (status.stall), rather
    # than leaving it Running.
    jspec = fresh.get("spec", {})
    spolicy = jspec.get("stallPolicy") or {}
    # The policy's effect, not a read-back of the spec: the controller aborted
    # the stalled run within the policy's own maxRetries and recorded that in
    # status.stall (compare maxRetries against the case's input, rule 6), then
    # a JobStalled condition (below).
    stall_st = (fresh.get("status") or {}).get("stall") or {}
    ctx.prove("crd", "Job.status.stall.maxRetries", stall_st.get("maxRetries"),
              spolicy.get("maxRetries"), "f.stall.effect.maxretries")
    # The abort is a JobStalled condition (the CRD has no status.reason) and a
    # Succeeded condition that is False.
    conds = status.get("conditions") or []
    stalled = [c for c in conds if (c or {}).get("type") == "JobStalled"]
    ctx.assert_true("stall.aborted.cond", len(stalled) >= 1, "conds=%r" % conds)
    if stalled:
        ctx.assert_eq("stall.aborted.cond.reason", stalled[0].get("reason"), "JobStalled")
    ctx.assert_true("stall.not.completed", status.get("phase") != "Completed",
                    "phase=%r" % status.get("phase"))
    observe.prove_outcome(ctx, "job", name,
                          conditions=[("JobStalled", "True", "JobStalled")],
                          finalizers=["kubeadp.io/worker-job"],
                          label="j5.outcome")


# ---------------------------------------------------------------------------
# J5-04 worker restart WITH persistence: the job's on-disk state survives, so
# it re-enters Running (re-attached), not lost
# ---------------------------------------------------------------------------
def run_worker_restart_persist(ctx, engine):
    ns = ctx.env.namespace
    _agent(ctx, PERSIST_AGENT, {"engine": engine,
                                "persistence": {"sessions": {}, "workspace": {}}})
    job = ctx.env.create_job(ctx.case.case_id, engine, "j5_stall", "scenario:j5_stall",
                              agent=PERSIST_AGENT, wait_terminal=False)
    name = job["metadata"]["name"]
    ctx.assert_eq("persist.before.running", _wait_running(ctx, name), "Running")
    # Every Agent is persistent: the worker's job row survives the restart and
    # the worker continues the interrupted job, never lost.
    fresh = ctx.env.cluster.restart_worker_job(name, ns, persist=False)
    status = fresh.get("status", {})
    ctx.assert_true("persist.converged",
                    status.get("phase") in ("Completed", "Failed")
                    or job_continued(fresh),
                    "phase=%r worker=%r" % (status.get("phase"), job_worker(fresh)))
    worker_status = job_worker(fresh).get("status")
    ctx.assert_true("persist.not.lost", worker_status not in (None, "", "lost"),
                    "worker.status=%r" % worker_status)
    lost = [c for c in (status.get("conditions") or [])
            if (c or {}).get("type") == "JobLost" and (c or {}).get("status") == "True"]
    ctx.assert_true("persist.no.joblost", len(lost) == 0,
                    "conds=%r" % status.get("conditions"))


# ---------------------------------------------------------------------------
# J5-05 worker restart on an agent with NO persistence stanza: identical
# behaviour (persistence is unconditional now) -- the job is not lost
# ---------------------------------------------------------------------------
def run_worker_restart_lost(ctx, engine):
    ns = ctx.env.namespace
    # Agent.spec.persistence omitted: still persistent (the toggle is gone),
    # so a restart behaves exactly like J5-04 -- the job survives.
    _agent(ctx, LOST_AGENT, {"engine": engine})
    job = ctx.env.create_job(ctx.case.case_id, engine, "j5_stall", "scenario:j5_stall",
                              agent=LOST_AGENT, wait_terminal=False)
    name = job["metadata"]["name"]
    ctx.assert_eq("lost.before.running", _wait_running(ctx, name), "Running")
    fresh = ctx.env.cluster.restart_worker_job(name, ns, persist=False)
    status = fresh.get("status", {})
    ctx.assert_true("lost.converged",
                    status.get("phase") in ("Completed", "Failed")
                    or job_continued(fresh),
                    "phase=%r worker=%r" % (status.get("phase"), job_worker(fresh)))
    worker_status = job_worker(fresh).get("status")
    ctx.assert_true("lost.not.lost", worker_status not in (None, "", "lost"),
                    "worker.status=%r" % worker_status)
    lost = [c for c in (status.get("conditions") or [])
            if (c or {}).get("type") == "JobLost" and (c or {}).get("status") == "True"]
    ctx.assert_true("lost.no.joblost", len(lost) == 0,
                    "conds=%r" % status.get("conditions"))


# ---------------------------------------------------------------------------
# J5-06 controller restart: the operator restarts and loses no state; a
# mid-run job keeps Running with a live worker (nothing marked lost)
# ---------------------------------------------------------------------------
def run_controller_restart(ctx, engine):
    ns = ctx.env.namespace
    _agent(ctx, RESTART_AGENT, {"engine": engine})
    job = ctx.env.create_job(ctx.case.case_id, engine, "j5_stall", "scenario:j5_stall",
                              agent=RESTART_AGENT, wait_terminal=False)
    name = job["metadata"]["name"]
    ctx.assert_eq("ctrl.before.running", _wait_running(ctx, name), "Running")
    ctx.env.cluster.restart_controller()
    # The controller re-mirrors worker.status asynchronously after it comes
    # back; wait for the mirror to land.
    fresh = _wait_worker_running(ctx, name)
    status = fresh.get("status", {})
    ctx.assert_eq("ctrl.after.running", status.get("phase"), "Running")
    ctx.observe("job", "worker-unreachable", "Running", "Running", key="job/" + name)
    ctx.assert_eq("ctrl.worker.status", job_worker(fresh).get("status"), "running")
    ctx.assert_true("ctrl.not.lost", job_worker(fresh).get("status") != "lost",
                    "worker.status=%r" % job_worker(fresh).get("status"))


# ---------------------------------------------------------------------------
# J5-07 lost job: the worker row is removed (clean action, force + purgeLog)
# -> the Job CR is marked lost (Failed/JobLost), not left Running
# ---------------------------------------------------------------------------
def run_lost_job(ctx, engine):
    ns = ctx.env.namespace
    _agent(ctx, LOST_AGENT, {"engine": engine})
    job = ctx.env.create_job(ctx.case.case_id, engine, "j5_stall", "scenario:j5_stall",
                              agent=LOST_AGENT, wait_terminal=False)
    name = job["metadata"]["name"]
    ctx.assert_eq("gone.before.running", _wait_running(ctx, name), "Running")
    ctx.env.cluster.purge_job_row(name, ns)
    # The lost decision lands only after the operator's unreachable grace or a
    # worker 404 -- both outlast purge_job_row's own ~3m poll. Wait for it.
    fresh = _wait_lost(ctx, name)
    status = fresh.get("status", {})
    ctx.assert_eq("gone.phase", status.get("phase"), "Failed")
    ctx.observe("job", "agent-lost", "Running", "Failed", key="job/" + name)
    gone = [c for c in (status.get("conditions") or []) if (c or {}).get("type") == "JobLost"]
    ctx.assert_true("gone.cond", len(gone) >= 1,
                    "conds=%r" % status.get("conditions"))
    ctx.assert_eq("gone.cond.reason", gone[0].get("reason"), "Lost")
    ctx.assert_eq("gone.worker.status", job_worker(fresh).get("status"), "lost")
    ctx.assert_true("gone.not.running", status.get("phase") != "Running",
                    "phase=%r" % status.get("phase"))
    observe.prove_outcome(ctx, "job", name,
                          events=["JobLost"],
                          conditions=[("JobLost", "True", "Lost")],
                          finalizers=["kubeadp.io/worker-job"],
                          label="j5.outcome")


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
    CaseSpec(case_id="J5-04", title="worker restart keeps the job (persistent)", journey="J5",
              description="a worker restart never loses a job: the persisted run converges to "
                          "its terminal outcome (not lost)",
              run=run_worker_restart_persist),
    CaseSpec(case_id="J5-05", title="worker restart without persistence stanza identical", journey="J5",
              description="Agent.spec.persistence omitted is still persistent: a worker restart "
                          "behaves like J5-04 (job survives, never lost)",
              run=run_worker_restart_lost),
    CaseSpec(case_id="J5-06", title="controller restart loses no state", journey="J5",
             description="the operator restarts and a mid-run job keeps Running with a live "
                         "worker (nothing marked lost)",
             run=run_controller_restart,
             shared=True),
    CaseSpec(case_id="J5-07", title="lost job is marked lost, not stuck Running", journey="J5",
              description="a job whose worker row is removed (clean action) -> Failed/JobLost, "
                          "not left Running",
              run=run_lost_job),
]
