"""Journey J459: what follows a retry of a finished run.

A retried run goes back to Queued (internal/controller/job_actions.go
resetForRetry) and the next thing that happens to it is one of the queue
transitions: the agent's worker restarts and the run is requeued
(Queued--agent-restart-->Queued, job_state.go boot change), or the user kills
or stops it while it waits (Queued--kill/stop-->Completed). The pairs proven
here start from a Failed run and from a Completed run.
"""

from __future__ import annotations

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until
from truth import job_state

ENGINES = ["opencode"]
_BASE = "/api/v1/namespaces/%s/jobs/%s"


def _job_path(ctx, name):
    return _BASE % (ctx.env.namespace, name)


def _phase(ctx, name):
    return job_state(ctx.env.cluster.get("job", name, ctx.env.namespace))


def _poll_phase(ctx, name, want, timeout=120.0):
    last = [""]
    try:
        def _hit():
            last[0] = _phase(ctx, name)
            return last[0] if last[0] == want else None
        return poll_until(_hit, timeout=timeout, interval=2.0,
                          desc="job %s %s" % (name, want))
    except TimeoutError:
        return last[0]


def _post_action(ctx, name, path, payload, action_type, timeout=60.0):
    """POST a run-control action; on a 202 the recorded action is the truth."""
    code, body = ctx.env.rest.post_json(_job_path(ctx, name) + path,
                                        payload or {})
    if code == 202:
        action_id = (body or {}).get("actionId")
        rec = ctx.env.cluster.wait_recorded_action(
            name, ctx.env.namespace, action_type, action_id, timeout)
        return 202, (rec or {}).get("result") or ""
    return code, (body or {}).get("status") or ""


def _retry_queued(ctx, name, from_state, tag):
    """Retry a finished run and observe it land back in Queued."""
    code, body = ctx.env.rest.post_json(
        _job_path(ctx, name) + "/retry",
        {"prompt": "scenario:noop j459 retry of %s" % name})
    ctx.assert_eq("j459.%s.retry.post" % tag, code, 200,
                  detail="the retry was refused: %s" % str(body)[:200])
    ctx.prove('rest', 'POST ' + _job_path(ctx, name) + '/retry',
              (body or {}).get("status"), "retried",
              label="j459.%s.retry.rest" % tag)
    phase = _poll_phase(ctx, name, "Queued", timeout=120.0)
    ctx.assert_eq("j459.%s.queued" % tag, phase, "Queued",
                  detail="the retried run never queued: %r" % phase)
    ctx.observe("job", "retry", from_state, "Queued", key="job/" + name,
                observed=phase)


def _kill(ctx, name, tag):
    code, status = _post_action(ctx, name, "/kill", {}, "kill")
    ctx.assert_in("j459.%s.kill.post" % tag, code, (200, 202),
                  detail="the kill was refused: %s" % str(status)[:200])
    phase = _poll_phase(ctx, name, "Completed", timeout=120.0)
    ctx.assert_eq("j459.%s.killed" % tag, phase, "Completed",
                  detail="the killed run never finished: %r" % phase)
    ctx.observe("job", "kill", "Queued", "Completed", key="job/" + name,
                observed=phase)


def _stop(ctx, name, tag):
    code, status = _post_action(ctx, name, "/stop", {}, "stop")
    ctx.assert_in("j459.%s.stop.post" % tag, code, (200, 202),
                  detail="the stop was refused: %s" % str(status)[:200])
    phase = _poll_phase(ctx, name, "Completed", timeout=120.0)
    ctx.assert_eq("j459.%s.stopped" % tag, phase, "Completed",
                  detail="the stopped run never finished: %r" % phase)
    ctx.observe("job", "stop", "Queued", "Completed", key="job/" + name,
                observed=phase)


def _restart_requeue(ctx, name, tag):
    """Restart the worker serving the run; the queued run is requeued."""
    ctx.env.cluster.restart_worker_job(name, ctx.env.namespace, persist=False)
    phase = _phase(ctx, name)
    ctx.assert_eq("j459.%s.restarted" % tag, phase, "Queued",
                  detail="the run left the queue over the restart: %r" % phase)
    ctx.observe("job", "agent-restart", "Queued", "Queued", key="job/" + name,
                observed=phase)


def _make_capped_agent(ctx, engine, case_tag, cleanup):
    """Create a dedicated maxConcurrentJobs=1 agent so retried runs stay
    Queued behind a j5_stall holder until acted on."""
    ns = ctx.env.namespace
    cap = "sys-%s-%s" % (case_tag, engine)
    cluster = ctx.env.cluster
    cleanup.add(lambda: cluster.delete_agent(cap, ns), "delete agent " + cap)
    cluster.create_agent(cap, ns, {"maxConcurrentJobs": 1})
    return cap


def _hold_slot(ctx, engine, case_id, cap, cleanup):
    """Start a j5_stall holder on a maxConcurrentJobs=1 agent and wait for
    Running so the next retried job stays in Queued."""
    ns = ctx.env.namespace
    holder = ctx.env.create_job(
        case_id, engine, "j5_stall", "scenario:j5_stall", agent=cap,
        wait_terminal=False)["metadata"]["name"]
    cleanup.add(lambda n=holder: ctx.env.cluster.delete_job(n, ns),
                "delete job " + holder)
    _poll_phase(ctx, holder, "Running", timeout=240.0)
    return holder


def run_failed_retry(ctx, engine):
    """A failed run retries, then the worker restarts; another one retries
    and is killed while it waits."""
    with CleanupStack() as cleanup:
        cap = _make_capped_agent(ctx, engine, "j459-01", cleanup)
        failed_a = ctx.env.create_job(
            "J459-01", engine, "j5_model_error", "scenario:j5_model_error",
            agent=cap, wait_terminal=True)["metadata"]["name"]
        cleanup.add(lambda n=failed_a: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + failed_a)
        _st = (ctx.env.cluster.get("job", failed_a, ctx.env.namespace) or {}).get("status") or {}
        ctx.assert_eq("j459.failed-a.phase", _phase(ctx, failed_a), "Failed",
                      detail="the fault run did not fail (phase=%r worker.status=%r; truth.py:1383-1391)"
                             % (_st.get("phase"), (_st.get("worker") or {}).get("status")))

        failed_b = ctx.env.create_job(
            "J459-01", engine, "j5_model_error", "scenario:j5_model_error",
            agent=cap, wait_terminal=True)["metadata"]["name"]
        cleanup.add(lambda n=failed_b: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + failed_b)
        ctx.assert_eq("j459.failed-b.phase", _phase(ctx, failed_b), "Failed",
                      detail="the fault run did not fail")

        _hold_slot(ctx, engine, "J459-01", cap, cleanup)
        _retry_queued(ctx, failed_b, "Failed", "fb")
        _kill(ctx, failed_b, "fb")

        _retry_queued(ctx, failed_a, "Failed", "fa")
        _restart_requeue(ctx, failed_a, "fa")
        _kill(ctx, failed_a, "fa")


def run_completed_retry(ctx, engine):
    """A finished run retries; the restart, the kill and the stop each
    follow a retry while it waits in the queue."""
    with CleanupStack() as cleanup:
        cap = _make_capped_agent(ctx, engine, "j459-02", cleanup)
        names = {}
        for tag in ("ca", "cb", "cc"):
            job = ctx.env.create_job(
                "J459-02", engine, "noop", "scenario:noop",
                agent=cap, wait_terminal=True)["metadata"]["name"]
            names[tag] = job
            cleanup.add(lambda n=job: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                        "delete job " + job)
            ctx.assert_eq("j459.done-%s.phase" % tag, _phase(ctx, job),
                          "Completed",
                          detail="the run did not finish")

        _hold_slot(ctx, engine, "J459-02", cap, cleanup)
        _retry_queued(ctx, names["cb"], "Completed", "cb")
        _kill(ctx, names["cb"], "cb")

        _retry_queued(ctx, names["cc"], "Completed", "cc")
        _stop(ctx, names["cc"], "cc")

        _retry_queued(ctx, names["ca"], "Completed", "ca")
        _restart_requeue(ctx, names["ca"], "ca")
        _kill(ctx, names["ca"], "ca")


CASES = [
    CaseSpec("J459-01", "a failed run retries into the queue",
             "corrections", "the restart and the kill follow the retry",
             run=run_failed_retry),
    CaseSpec("J459-02", "a finished run retries into the queue",
             "corrections", "restart, kill and stop follow the retry",
             run=run_completed_retry),
]
