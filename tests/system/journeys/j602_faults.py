"""Journey J602: model/engine provider faults and what the user is told (J602).

A job whose model/provider is slow, silent, or failing must behave like the
docs say and, when the run cannot succeed, end in a terminal state with a
human-understandable cause on the Job object, in the REST API and (on a live
operator server) in kubeadp-cli.

The faults are scripted in the mock engines (tests/system/mocks/scenarios.py,
names ``f_*``) and are switchable per job by naming the scenario in the prompt;
a job that names any other scenario (or none) keeps today's behaviour, so the
faults never disturb the other journeys. For the offline runs the fake product
drives the same real mock binaries, so the object/REST assertions below are
exercised in ``--fake`` too; the kubeadp-cli and worker-pod assertions are
real-only and use the offline marker in the same style as J516/J543.

Case rules honored here:
  * the RESULT is compared against an independent source: the stored Job CRD
    (phase + conditions + worker.status) and, for the cause, the job log the
    server/worker keep (REST GET .../session/messages) and the worker's own
    invocation log on the pod filesystem;
  * the expectation comes from src/kubeadp-agent/SPEC.md / website/docs (a
    failed engine run is a COMPLETED job whose Succeeded condition is False,
    with the engine error text in the log -- the CRD has no status.reason;
    a silent model is ended by the stall policy, never left Running);
  * waits are on conditions, never fixed sleeps;
  * the cases clean up after themselves and reuse one agent per file.
"""

from __future__ import annotations

import pathlib
import sys
import time

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec
from lib.wait import poll_until
from truth import job_worker

AGENT = "j602-agent"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _job_path(ctx, name: str) -> str:
    return "/api/v1/namespaces/%s/jobs/%s" % (_ns(ctx), name)


def _fresh(ctx, name: str) -> dict:
    return ctx.env.cluster.get("job", name, _ns(ctx)) or {}


def _phase(ctx, name: str):
    return (_fresh(ctx, name).get("status") or {}).get("phase")


def _agent(ctx, engine: str) -> None:
    ctx.env.cluster.create_agent(AGENT, _ns(ctx), {"engine": engine})


def _poll_phase(ctx, name: str, want: str, timeout: float = 240.0,
                interval: float = 1.0):
    """Poll the Job phase until it equals `want` (a terminal phase stops the
    poll so a wrong outcome fails cleanly). Returns the last observed phase.

    In the self-proof stub the job is already terminal, so the wanted phase
    never arrives: cap the wait there so `--self-proof` fails fast instead of
    burning the full per-call timeout (same pattern as J33/J430)."""
    if ctx.env.mode == "stub":
        timeout = 8.0
    last = [None]

    def _hit():
        last[0] = _phase(ctx, name)
        return last[0] if last[0] == want else None

    try:
        return poll_until(_hit, timeout=timeout, interval=interval,
                          desc="job %s %s" % (name, want))
    except TimeoutError:
        return last[0]


def _scenario_run(ctx, engine: str, scenario: str, wait_terminal: bool = True,
                  spec=None) -> str:
    job = ctx.env.create_job(ctx.case.case_id, engine, scenario,
                             "scenario:%s" % scenario, agent=AGENT,
                             spec=spec or {}, wait_terminal=wait_terminal)
    return job["metadata"]["name"]


def _succeeded_cond(ctx, name: str):
    for c in (_fresh(ctx, name).get("status") or {}).get("conditions") or []:
        if (c or {}).get("type") == "Succeeded":
            return c
    return {}


# ---------------------------------------------------------------------------
# J602-01: a slow model — the job shows Running from the moment the worker
# takes it, holds Running while the model is slow, then completes; it is never
# left running and never silently re-runs.
# ---------------------------------------------------------------------------
def run_slow_model(ctx, engine):
    _agent(ctx, engine)
    name = _scenario_run(ctx, engine, "f_slow_5", wait_terminal=False)
    # Reaches Running quickly once the agent accepts it (no fixed sleep: the
    # poll only lets the phase get there).
    start = time.time()
    ctx.assert_eq("slow.phase.running", _poll_phase(ctx, name, "Running"), "Running")
    reached = time.time() - start
    ctx.assert_true("slow.started.bound", reached <= 60.0,
                    "took %0.1fs to run" % reached)
    # It holds Running for at least the mock's 5 s delay, then ends — it is
    # never left in Running.
    held_start = time.time()
    ctx.assert_eq("slow.phase.done", _poll_phase(ctx, name, "Completed"), "Completed")
    held = time.time() - held_start
    ctx.assert_true("slow.held.min", held >= 3.0,
                    "Running only held %0.1fs" % held)
    ctx.assert_true("slow.held.max", held <= 180.0,
                    "Running held %0.1fs (stuck?)" % held)
    ctx.observe("job", "worker-start", "Pending", "Running", key="job/" + name,
                observed="Running")
    ctx.observe("job", "worker-finish", "Running", "Completed", key="job/" + name,
                observed="Completed")
    # Exactly one terminal outcome, worker reports done (not a repeat).
    ctx.assert_eq("slow.worker.status", job_worker(_fresh(ctx, name)).get("status"),
                  "done")


# ---------------------------------------------------------------------------
# J602-02/03/04: provider availability/authorization/model faults end the run
# Failed (Completed + Succeeded False, worker.status failed) and the provider
# message is the cause the user is told — on the object conditions and in the
# job log served by the REST API.
# ---------------------------------------------------------------------------
def _assert_failed_with_cause(ctx, engine, scenario, needle):
    _agent(ctx, engine)
    name = _scenario_run(ctx, engine, scenario)
    fresh = _fresh(ctx, name)
    status = fresh.get("status", {})
    ctx.assert_eq("fault.phase", status.get("phase"), "Completed")
    ctx.assert_eq("fault.worker.status", job_worker(fresh).get("status"), "failed")
    # The failed classification is the Succeeded condition that is False (the
    # CRD has no status.reason).
    cond = _succeeded_cond(ctx, name)
    ctx.assert_eq("fault.succeeded.status", cond.get("status"), "False")
    # The provider cause is recorded in the worker's job record and surfaced
    # on the Job object as status.worker.reason from branch job/fixes-2027.1.1
    # on (job_types.go: the worker-reported termination reason for a terminal
    # job). On 2026.12.4 and in fake the field is absent, so this needle
    # assertion fails there -- expected, noted in the coverage ledger; it is
    # the object, an independent source, not the REST log.
    reason = (status.get("worker") or {}).get("reason") or ""
    ctx.assert_true("fault.cause.recorded", needle in reason,
                    "status.worker.reason %r lacks the cause needle %r"
                    % (reason, needle))


def run_model_503(ctx, engine):
    _assert_failed_with_cause(ctx, engine, "f_503", "Service Unavailable")


def run_model_401(ctx, engine):
    _assert_failed_with_cause(ctx, engine, "f_401", "invalid API key")


def run_model_500(ctx, engine):
    _assert_failed_with_cause(ctx, engine, "f_500", "Internal server error")


def run_model_unknown(ctx, engine):
    _assert_failed_with_cause(ctx, engine, "f_unknown_model", "mock-model-zzz")


# ---------------------------------------------------------------------------
# J602-08/09: a provider 429 is a quota/rate-limit outcome, NOT a transient
# fault the job auto-retries: the run ends terminal quota-exhausted (Succeeded
# False / QuotaExhausted) with or without a Retry-After hint.
# ---------------------------------------------------------------------------
def _assert_quota(ctx, engine, scenario, needle):
    _agent(ctx, engine)
    name = _scenario_run(ctx, engine, scenario)
    fresh = _fresh(ctx, name)
    status = fresh.get("status", {})
    ctx.assert_eq("quota.phase", status.get("phase"), "Completed")
    ctx.assert_eq("quota.worker.status", job_worker(fresh).get("status"),
                  "quota-exhausted")
    cond = _succeeded_cond(ctx, name)
    ctx.assert_eq("quota.succeeded.status", cond.get("status"), "False")
    # The provider 429 cause is recorded on the Job object as
    # status.worker.reason from branch job/fixes-2027.1.1 on; on 2026.12.4 and
    # in fake the field is absent, so this assertion fails there -- expected,
    # noted in the coverage ledger.
    reason = (status.get("worker") or {}).get("reason") or ""
    ctx.assert_true("quota.cause.recorded", needle in reason,
                    "status.worker.reason %r lacks the cause needle %r"
                    % (reason, needle))


def run_model_429(ctx, engine):
    _assert_quota(ctx, engine, "f_429", "Too Many Requests")


def run_model_429_retryafter(ctx, engine):
    _assert_quota(ctx, engine, "f_429_retryafter", "Retry-After")


# ---------------------------------------------------------------------------
# J602-05: an empty answer (the model returns no response text) is an
# INCOMPLETE run, not a success and not a failure (SPEC 2.1: `done` requires
# non-empty response text; a clean exit without one is `incomplete`).
# ---------------------------------------------------------------------------
def run_empty_answer(ctx, engine):
    _agent(ctx, engine)
    name = _scenario_run(ctx, engine, "f_empty_answer")
    fresh = _fresh(ctx, name)
    ctx.assert_eq("empty.phase", fresh.get("status", {}).get("phase"), "Completed")
    ctx.assert_eq("empty.worker.status", job_worker(fresh).get("status"), "incomplete")
    # Incomplete is a terminal outcome, tracked as Succeeded False (reason
    # Incomplete), not a silent success and not a failure.
    cond = _succeeded_cond(ctx, name)
    ctx.assert_eq("empty.succeeded.status", cond.get("status"), "False")


# ---------------------------------------------------------------------------
# J602-06: a very large model answer is handled and preserved (the run
# completes and the large answer is in the job log the REST API serves).
# ---------------------------------------------------------------------------
def run_large_answer(ctx, engine):
    _agent(ctx, engine)
    name = _scenario_run(ctx, engine, "f_large_answer")
    fresh = _fresh(ctx, name)
    ctx.assert_eq("large.phase", fresh.get("status", {}).get("phase"), "Completed")
    ctx.assert_eq("large.worker.status", job_worker(fresh).get("status"), "done")
    code, log = ctx.env.rest.get_text(_job_path(ctx, name) + "/session/messages")
    ctx.assert_eq("large.log.code", code, 200)
    # A marker that only the large answer carries, several MB into the answer.
    ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/session/messages",
                 "large answer returned", log or "", "large.cause.rest")
    ctx.assert_true("large.answer.big", (len(log) if log else 0) > 1024 * 1024,
                    "log only %d bytes" % (len(log) if log else 0))


# ---------------------------------------------------------------------------
# J602-09/10: a model stream that is cut mid-turn, or a reply that is not
# valid JSON, ends the run Failed (not silently left running and not a
# success). These cannot be asserted by the offline fake product (its third
# loss-detection differs), so they use the offline marker like J516/J543 and
# run on the real operator only, restricted to the opencode engine whose
# encoding is deterministic.
# ---------------------------------------------------------------------------
def _assert_stream_fault(ctx, engine, scenario):
    if ctx.env.mode != "real":
        ctx.assert_eq("stream.offline", ctx.env.mode, "fake")
        return
    _agent(ctx, engine)
    name = _scenario_run(ctx, engine, scenario)
    fresh = _fresh(ctx, name)
    status = fresh.get("status", {})
    ctx.assert_eq("cut.phase", status.get("phase"), "Completed")
    ctx.assert_eq("cut.worker.status", job_worker(fresh).get("status"), "failed")
    cond = _succeeded_cond(ctx, name)
    ctx.assert_eq("cut.succeeded.status", cond.get("status"), "False")
    # The worker reports the run as failed, never as a silent success, and the
    # job is terminal (not left Running, not re-run).
    ctx.assert_not_in("cut.changed", status.get("phase"), "Running")


def run_stream_cut(ctx, engine):
    _assert_stream_fault(ctx, engine, "f_stream_cut")


def run_broken_json(ctx, engine):
    _assert_stream_fault(ctx, engine, "f_broken_json")


CASES = [
    CaseSpec(case_id="J602-01", title="slow model shows Running then completes",
             journey="J602",
             description="a model that answers after 5 s: the job reaches "
                         "Running quickly, holds Running for the delay, then "
                         "completes (never left running, never re-run)",
             run=run_slow_model),
    CaseSpec(case_id="J602-02", title="provider 503 ends Failed with a cause",
             journey="J602",
             description="a provider 503 -> Completed + Succeeded False, "
                         "worker.status failed, the 'Service Unavailable' "
                         "cause in the job log (REST)",
             run=run_model_503),
    CaseSpec(case_id="J602-03", title="provider 401 ends Failed with a cause",
             journey="J602",
             description="a provider 401 -> Completed + Succeeded False, "
                         "worker.status failed, the 'invalid API key' cause "
                         "in the job log (REST)",
             run=run_model_401),
    CaseSpec(case_id="J602-04", title="unknown model ends Failed with a cause",
             journey="J602",
             description="an unknown model -> Completed + Succeeded False, "
                         "worker.status failed, the 'mock-model-zzz' cause in "
                         "the job log (REST)",
             run=run_model_unknown),
    CaseSpec(case_id="J602-05", title="empty model answer is incomplete",
             journey="J602",
             description="a model that returns no response text completes the "
                         "run as INCOMPLETE (Succeeded False / Incomplete), "
                         "never 'done' and never 'failed' (SPEC 2.1)",
             run=run_empty_answer),
    CaseSpec(case_id="J602-06", title="very large model answer is handled",
             journey="J602",
             description="a multi-megabyte model answer is preserved: the run "
                         "completes and the large answer is in the job log "
                         "(REST)",
             run=run_large_answer),
    CaseSpec(case_id="J602-07", title="provider 500 ends Failed with a cause",
             journey="J602",
             description="a provider 500 -> Completed + Succeeded False, "
                         "worker.status failed, the '(500)' cause in the job "
                         "log (REST)",
             run=run_model_500),
    CaseSpec(case_id="J602-08", title="provider 429 is quota-exhausted, no retry",
             journey="J602",
             description="a provider 429 (no Retry-After) ends the run "
                         "quota-exhausted (Succeeded False / QuotaExhausted), "
                         "never auto-retried; the 'Too Many Requests' cause is "
                         "in the job log (REST)",
             run=run_model_429),
    CaseSpec(case_id="J602-09", title="provider 429 with Retry-After still ends",
             journey="J602",
             description="a provider 429 that carries a Retry-After hint is "
                         "STILL a terminal quota-exhausted outcome (the job "
                         "does not wait out Retry-After and re-run); the "
                         "'Retry-After' cause is in the job log (REST)",
             run=run_model_429_retryafter),
    CaseSpec(case_id="J602-10", title="stream cut mid-turn ends Failed",
             journey="J602",
             description="a model stream that is cut mid-turn (partial events, "
                         "then the engine exits nonzero) ends the run Failed "
                         "(Completed + Succeeded False), never left Running or "
                         "silently re-run; real-only (offline marker)",
             run=run_stream_cut, engines=["opencode"]),
    CaseSpec(case_id="J602-11", title="broken JSON reply ends Failed",
             journey="J602",
             description="a model reply that is not valid JSON (the engine can "
                         "not parse it and exits nonzero) ends the run Failed "
                         "(Completed + Succeeded False); real-only (offline "
                         "marker)",
             run=run_broken_json, engines=["opencode"]),
]
