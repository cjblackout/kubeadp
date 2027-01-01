"""Journey J4: capacity / queueing.

An Agent with ``spec.maxConcurrentJobs`` keeps at most that many Jobs in
``Running``; the rest wait ``Queued`` (reason ``AgentAtCapacity``) and are
admitted FIFO when a slot frees. A retry submitted while the Agent is full is
held (``ActionQueued`` / ``WaitingForCapacity``), NOT executed and NOT expired
(Vikunja KA-117); it runs once capacity frees, and a kill cancels a still-held
retry. A long-running Job outlives ``spec.timeout`` and is stopped
(``Stopped`` / ``Timeout``).

Every case drives a real (fake) product and asserts the outcome against the Job
CRD (phase + conditions + worker status). The scripted ``j4_busy`` scenario
stays Running (holds its slot); ``j4_timeout`` goes silent and outlives the
timeout.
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
from truth import job_worker

BUSY = "j4_busy"
TIMEOUT = "j4_timeout"
EDIT = "j1_edit"
RETRY = "j1_edit_retry"
RETRY_RESULT = "Retry completed: appended step four (retry)."
CAP_AGENT = "j4-cap-agent"


def _job_path(ctx, name: str) -> str:
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


def _cond(conds, ctype, reason=None) -> bool:
    for c in conds or []:
        if (c or {}).get("type") == ctype and (
                reason is None or (c or {}).get("reason") == reason):
            return True
    return False


def _fresh(ctx, name: str) -> dict:
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def _poll_phase(ctx, name: str, phase: str, timeout_s: float = 120.0) -> dict:
    """Wait for a job to reach `phase` (admission is asynchronous in real mode:
    a job Queued behind a full Agent only runs once a slot frees). In fake and
    self-proof the state is synchronous, so a single check suffices (a poll
    against the stub would otherwise run the full timeout for nothing)."""
    cur = _fresh(ctx, name)
    if ctx.env.mode != "real":
        return cur
    last = [cur]

    def _check():
        c = _fresh(ctx, name)
        last[0] = c
        p = (c.get("status", {}) or {}).get("phase")
        if p == phase or p in ("Completed", "Failed"):
            return c
        return None

    try:
        return poll_until(_check, timeout=timeout_s, interval=2.0, desc=f"job {name} phase={phase}")
    except TimeoutError:
        return last[0]


def _poll_condition(ctx, name: str, ctype: str, reason: str = None, timeout_s: float = 60.0) -> dict:
    """Wait for a condition (the controller records it asynchronously in real
    mode; a single check otherwise -- a poll against the stub would run the
    full timeout for nothing)."""
    cur = _fresh(ctx, name)
    if ctx.env.mode != "real":
        return cur
    last = [cur]

    def _check():
        c = _fresh(ctx, name)
        last[0] = c
        if _cond((c.get("status", {}) or {}).get("conditions"), ctype, reason):
            return c
        return None

    try:
        return poll_until(_check, timeout=timeout_s, interval=2.0, desc=f"job {name} condition {ctype}")
    except TimeoutError:
        return last[0]


# ---------------------------------------------------------------------------
# J4-01 queueing order: two jobs wait while one runs, the first queued is
# admitted first (FIFO) when the running job frees its slot
# ---------------------------------------------------------------------------
def run_queueing_order(ctx, engine):
    ns = ctx.env.namespace
    agent = ctx.env.cluster.create_agent(CAP_AGENT, ns, {"maxConcurrentJobs": 1})
    j1 = ctx.env.create_job(ctx.case.case_id, engine, BUSY, "scenario:%s" % BUSY, agent=CAP_AGENT,
                            wait_terminal=False)
    j2 = ctx.env.create_job(ctx.case.case_id, engine, BUSY, "scenario:%s" % BUSY, agent=CAP_AGENT,
                            wait_terminal=False)
    j3 = ctx.env.create_job(ctx.case.case_id, engine, BUSY, "scenario:%s" % BUSY, agent=CAP_AGENT,
                            wait_terminal=False)
    n1, n2, n3 = (j["metadata"]["name"] for j in (j1, j2, j3))
    # While the first job holds the only slot, the other two must wait.
    # Admission is asynchronous in real mode: j1 may still be coming up when
    # the first two Queued jobs are already placed behind it, so wait for j1 to
    # actually run before asserting the queue.
    j1 = _poll_phase(ctx, n1, "Running", timeout_s=120)
    ctx.assert_eq("j1.phase", j1.get("status", {}).get("phase"), "Running")
    ctx.assert_eq("j2.phase", _fresh(ctx, n2).get("status", {}).get("phase"), "Queued")
    ctx.assert_true("j2.queued.cond", _cond(_fresh(ctx, n2).get("status", {}).get("conditions"),
                                            "Queued", "AgentAtCapacity"),
                    "j2 conds=%r" % _fresh(ctx, n2).get("status", {}).get("conditions"))
    observe.prove_outcome(ctx, "job", n2,
                          events=["Queued"],
                          conditions=[("Queued", "True", "AgentAtCapacity")],
                          label="j4.outcome")
    # WorkerJobFinalizer is added when the job is submitted to a worker
    # (internal/controller/job_lifecycle.go:58-61), so check it on running n1.
    observe.prove_outcome(ctx, "job", n1,
                          finalizers=["kubeadp.io/worker-job"],
                          label="j4.outcome.n1")
    ctx.assert_eq("j3.phase", _fresh(ctx, n3).get("status", {}).get("phase"), "Queued")
    # Free the running job's slot; the FIRST queued job is admitted (FIFO).
    ctx.env.cluster.free_job(n1, ns)
    ctx.env.cluster.dequeue(ns, CAP_AGENT)
    ctx.assert_eq("j2.admitted.running", _fresh(ctx, n2).get("status", {}).get("phase"), "Running")
    # The second queued job is still waiting behind the admitted one.
    ctx.assert_eq("j3.still.queued", _fresh(ctx, n3).get("status", {}).get("phase"), "Queued")


# ---------------------------------------------------------------------------
# J4-02 retry while full: the retry is held (ActionQueued/WaitingForCapacity),
# NOT executed and NOT expired
# ---------------------------------------------------------------------------
def run_retry_while_full(ctx, engine):
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(CAP_AGENT, ns, {"maxConcurrentJobs": 1})
    j_done = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=CAP_AGENT)
    orig_result = job_worker(j_done).get("result")
    # The slot-holder stays Running (the scripted mock holds it) so the Agent is
    # full when the retry is submitted: the retry is held, not admitted.
    ctx.env.create_job(ctx.case.case_id, engine, BUSY, "scenario:%s" % BUSY, agent=CAP_AGENT,
                       wait_terminal=False)
    name = j_done["metadata"]["name"]
    code, _body = ctx.env.rest.post_json(_job_path(ctx, name) + "/retry",
                                          {"prompt": "scenario:%s" % RETRY})
    # A held retry is NOT executed (it waits for capacity), so the operator
    # answers 202 queued; it is 200 only when execution is recorded at once.
    ctx.assert_in("retry.status.code", code, (200, 202))
    _poll_condition(ctx, name, "ActionQueued", "WaitingForCapacity")
    fresh = _fresh(ctx, name)
    # Held: the ActionQueued/WaitingForCapacity condition is set.
    ctx.assert_true("held.actionqueued.cond",
                    _cond(fresh.get("status", {}).get("conditions"),
                          "ActionQueued", "WaitingForCapacity"),
                    "conds=%r" % fresh.get("status", {}).get("conditions"))
    # Nothing of the retry ran: first run's result is unchanged, no retry action recorded.
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/retry",
              job_worker(fresh).get("result"), orig_result, "held.not.executed.result")
    retry_actions = [a for a in (fresh.get("status", {}).get("actions") or [])
                     if (a or {}).get("type") == "retry"]
    ctx.assert_eq("held.no.retry.action", retry_actions, [])
    ctx.assert_true("held.phase.waiting",
                    fresh.get("status", {}).get("phase") == "Completed",
                    "phase=%r expected='Completed' conds=%r actions=%r" % (
                        fresh.get("status", {}).get("phase"),
                        fresh.get("status", {}).get("conditions"),
                        fresh.get("status", {}).get("actions")))


# ---------------------------------------------------------------------------
# J4-03 cancel a queued retry: a kill cancels the still-held retry (recorded
# as 'cancelled: the Job was killed', the controller's cancelWaiting string),
# the job does not run
# ---------------------------------------------------------------------------
def run_cancel_queued_retry(ctx, engine):
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(CAP_AGENT, ns, {"maxConcurrentJobs": 1})
    j_done = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=CAP_AGENT)
    orig_result = job_worker(j_done).get("result")
    # The slot-holder stays Running (the scripted mock holds it) so the Agent is
    # full when the retry is submitted: the retry is held, not admitted.
    ctx.env.create_job(ctx.case.case_id, engine, BUSY, "scenario:%s" % BUSY, agent=CAP_AGENT,
                       wait_terminal=False)
    name = j_done["metadata"]["name"]
    _c, _b = ctx.env.rest.post_json(_job_path(ctx, name) + "/retry",
                                    {"prompt": "scenario:%s" % RETRY})
    _poll_condition(ctx, name, "ActionQueued", "WaitingForCapacity")
    fresh = _fresh(ctx, name)
    ctx.assert_true("held.actionqueued.cond",
                    _cond(fresh.get("status", {}).get("conditions"),
                          "ActionQueued", "WaitingForCapacity"),
                    "conds=%r" % fresh.get("status", {}).get("conditions"))
    code, body = ctx.env.rest.post_json(_job_path(ctx, name) + "/kill", {})
    ctx.assert_eq("kill.status.code", code, 200)
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/kill",
              (body or {}).get("status"), "killed", "kill.status")
    after = _fresh(ctx, name)
    ctx.assert_true("after.phase",
                    after.get("status", {}).get("phase") == "Completed",
                    "phase=%r expected='Completed' conds=%r actions=%r" % (
                        after.get("status", {}).get("phase"),
                        after.get("status", {}).get("conditions"),
                        after.get("status", {}).get("actions")))
    cancelled = [a for a in (after.get("status", {}).get("actions") or [])
                 if (a or {}).get("type") == "retry"
                  and (a or {}).get("error") == "cancelled: the Job was killed"]
    ctx.assert_true("after.retry.cancelled.recorded", len(cancelled) >= 1,
                    "actions=%r" % after.get("status", {}).get("actions"))
    # A cancelled retry never ran: first run's result is unchanged.
    ctx.assert_eq("after.not.executed.result", job_worker(after).get("result"), orig_result)


# ---------------------------------------------------------------------------
# J4-04 timeout: a job that outlives spec.timeout is stopped (Stopped/Timeout)
# ---------------------------------------------------------------------------
def run_timeout(ctx, engine):
    # spec.timeout is a DURATION STRING in the CRD; it must leave the submit Pod
    # time to start, or no worker job exists to be killed. The scripted
    # run (a held mock) outlives it, so the controller stops it (handleTimeout:
    # killWorkerJob -> worker "killed" + Stopped/Timeout) after create returns.
    job = ctx.env.create_job(ctx.case.case_id, engine, TIMEOUT, "scenario:%s" % TIMEOUT,
                              agent="mock-agent", spec={"timeout": "30s"}, max_runtime=30,
                              wait_terminal=False)
    name = job["metadata"]["name"]
    fresh = _poll_phase(ctx, name, "Completed", timeout_s=120)
    ctx.assert_eq("timeout.phase", fresh.get("status", {}).get("phase"), "Completed")
    ctx.assert_true("timeout.stopped.cond", _cond(fresh.get("status", {}).get("conditions"),
                                                   "Stopped", "Timeout"),
                     "conds=%r" % fresh.get("status", {}).get("conditions"))
    # The run was cut short by the controller (killWorkerJob), not completed by
    # the engine.
    ctx.assert_eq("timeout.worker.status", job_worker(fresh).get("status"), "killed")


# ---------------------------------------------------------------------------
# J4-05 (KA-117) a queued retry WAITS without expiring, then runs the retry
# prompt once capacity frees
# ---------------------------------------------------------------------------
def run_queued_retry_waits_without_expiring(ctx, engine):
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(CAP_AGENT, ns, {"maxConcurrentJobs": 1})
    j_done = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=CAP_AGENT)
    orig_result = job_worker(j_done).get("result")
    j_busy = ctx.env.create_job(ctx.case.case_id, engine, BUSY, "scenario:%s" % BUSY, agent=CAP_AGENT,
                                wait_terminal=False)
    name = j_done["metadata"]["name"]
    busy_name = j_busy["metadata"]["name"]
    code, _body = ctx.env.rest.post_json(_job_path(ctx, name) + "/retry",
                                          {"prompt": "scenario:%s" % RETRY})
    # A held retry is NOT executed (it waits for capacity), so the operator
    # answers 202 queued; it is 200 only when execution is recorded at once.
    ctx.assert_in("retry.status.code", code, (200, 202))
    _poll_condition(ctx, name, "ActionQueued", "WaitingForCapacity")
    fresh = _fresh(ctx, name)
    # Held and waiting (not expired).
    ctx.assert_true("held.actionqueued.cond",
                    _cond(fresh.get("status", {}).get("conditions"),
                          "ActionQueued", "WaitingForCapacity"),
                    "conds=%r" % fresh.get("status", {}).get("conditions"))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/retry",
              job_worker(fresh).get("result"), orig_result, "held.not.executed.result")
    retry_actions = [a for a in (fresh.get("status", {}).get("actions") or [])
                     if (a or {}).get("type") == "retry"]
    ctx.assert_eq("held.no.retry.action", retry_actions, [])
    # Capacity frees: the slot-holding job finishes, then the held retry runs.
    ctx.env.cluster.free_job(busy_name, ns)
    ctx.env.cluster.promote_retry(_fresh(ctx, name))
    ran = _fresh(ctx, name)
    ran_conds = (ran.get("status", {}).get("conditions") or [])
    ctx.assert_true("after.no.actionqueued.cond",
                    not any((c or {}).get("type") == "ActionQueued" and (c or {}).get("status") == "True"
                            for c in ran_conds),
                    "conds=%r" % ran_conds)
    ctx.assert_eq("after.phase", ran.get("status", {}).get("phase"), "Completed")
    ctx.assert_eq("after.worker.status", job_worker(ran).get("status"), "done")
    # It ran the retry prompt, not the original job description.
    ctx.assert_eq("after.retry.result", job_worker(ran).get("result"), RETRY_RESULT)


CASES = [
    CaseSpec(case_id="J4-01", title="queueing order (FIFO)", journey="J4",
             description="two jobs wait Queued/AgentAtCapacity while one runs; the first queued is admitted first when the slot frees",
             run=run_queueing_order),
    CaseSpec(case_id="J4-02", title="retry while full is held", journey="J4",
             description="a retry submitted while the Agent is full is held ActionQueued/WaitingForCapacity, not executed and not expired",
             run=run_retry_while_full),
    CaseSpec(case_id="J4-03", title="cancel a queued retry", journey="J4",
              description="a kill cancels a still-held retry, recorded as 'cancelled: the Job was killed', the job does not run",
             run=run_cancel_queued_retry),
    CaseSpec(case_id="J4-04", title="timeout stops a long-running job", journey="J4",
              description="a job that outlives spec.timeout is killed by the controller with a Stopped/Timeout condition",
              run=run_timeout),
    CaseSpec(case_id="J4-05", title="queued retry waits without expiring (KA-117)", journey="J4",
             description="a held retry stays ActionQueued, then runs the retry prompt once capacity frees (it did not time out)",
             run=run_queued_retry_waits_without_expiring),
]
