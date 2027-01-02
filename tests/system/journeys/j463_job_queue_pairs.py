"""Journey J463: the queue chains after a retry and under a worker restart.

A retried run waits in Queued until a slot frees (Queued--worker-start) or
the user stops it (Queued--stop). A queued run is requeued when the agent's
worker restarts (Queued--agent-restart, job_state.go boot change), twice in
a row if the worker restarts again, and the user can kill it while it waits.
"""

from __future__ import annotations

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until
from truth import job_state

ENGINES = ["opencode"]
_BASE = "/api/v1/namespaces/%s/jobs/%s"


def _phase(ctx, name):
    return job_state(ctx.env.cluster.get("job", name, ctx.env.namespace))


def _poll_phase(ctx, name, want, timeout=180.0):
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
    code, body = ctx.env.rest.post_json(_BASE % (ctx.env.namespace, name) + path,
                                        payload or {})
    if code == 202:
        action_id = (body or {}).get("actionId")
        rec = ctx.env.cluster.wait_recorded_action(
            name, ctx.env.namespace, action_type, action_id, timeout)
        return 202, (rec or {}).get("result") or ""
    return code, (body or {}).get("status") or ""


def _retry_queued(ctx, name, tag):
    """Retry a failed run and observe it land back in Queued."""
    code, body = ctx.env.rest.post_json(
        _BASE % (ctx.env.namespace, name) + "/retry",
        {"prompt": "scenario:noop j463 retry of %s" % name})
    ctx.assert_eq("j463.%s.retry.post" % tag, code, 200,
                  detail="the retry was refused: %s" % str(body)[:200])
    ctx.prove("rest", "POST " + _BASE % (ctx.env.namespace, name) + "/retry",
              (body or {}).get("status"), "retried",
              label="j463.%s.retry.rest" % tag)
    phase = _poll_phase(ctx, name, "Queued", timeout=120.0)
    ctx.assert_eq("j463.%s.queued" % tag, phase, "Queued",
                  detail="the retried run never queued: %r" % phase)
    ctx.observe("job", "retry", "Failed", "Queued", key="job/" + name,
                observed=phase)


def run_failed_retry_queue(ctx, engine):
    """The retried run is stopped while it waits, and another one starts
    once the queue is drained."""
    ns = ctx.env.namespace
    cap = "sys-j463-q-%s" % engine
    cluster = ctx.env.cluster
    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_agent(cap, ns), "delete agent " + cap)
        cluster.create_agent(cap, ns, {"maxConcurrentJobs": 1})
        stopped = ctx.env.create_job(
            "J463", engine, "j5_model_error", "scenario:j5_model_error",
            agent=cap, wait_terminal=True)["metadata"]["name"]
        cleanup.add(lambda n=stopped: cluster.delete_job(n, ns),
                    "delete job " + stopped)
        ctx.assert_eq("j463.stopped.failed", _phase(ctx, stopped), "Failed",
                      detail="the fault run did not fail")
        started = ctx.env.create_job(
            "J463", engine, "j5_model_error", "scenario:j5_model_error",
            agent=cap, wait_terminal=True)["metadata"]["name"]
        cleanup.add(lambda n=started: cluster.delete_job(n, ns),
                    "delete job " + started)
        ctx.assert_eq("j463.started.failed", _phase(ctx, started), "Failed",
                      detail="the fault run did not fail")

        holder = ctx.env.create_job(
            "J463", engine, "j5_stall", "scenario:j5_stall", agent=cap,
            wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=holder: cluster.delete_job(n, ns),
                    "delete job " + holder)
        _poll_phase(ctx, holder, "Running", timeout=240.0)

        _retry_queued(ctx, stopped, "stop")
        code, status = _post_action(ctx, stopped, "/stop", {}, "stop")
        ctx.assert_eq("j463.stop.post", code, 200,
                      detail="the stop was refused: %s" % str(status)[:200])
        phase = _poll_phase(ctx, stopped, "Completed")
        ctx.assert_eq("j463.stop.done", phase, "Completed",
                      detail="the stopped run ended as %r" % phase)
        ctx.observe("job", "stop", "Queued", "Completed", key="job/" + stopped,
                    observed=phase)

        _retry_queued(ctx, started, "start")
        cluster.free_job(holder, ns)
        _poll_phase(ctx, holder, "Completed", timeout=180.0)
        cluster.dequeue(ns, cap)
        phase = _poll_phase(ctx, started, "Running")
        ctx.assert_eq("j463.start.running", phase, "Running",
                      detail="the retried run never started: %r" % phase)
        ctx.observe("job", "worker-start", "Queued", "Running",
                    key="job/" + started, observed=phase)
        code, status = _post_action(ctx, started, "/kill", {}, "kill")
        ctx.assert_eq("j463.start.kill", code, 200,
                      detail="the cleanup kill was refused: %s" % str(status)[:200])
        _poll_phase(ctx, started, "Completed", timeout=120.0)


def run_restart_chain(ctx, engine):
    """A queued run is requeued by two worker restarts in a row, then killed."""
    ns = ctx.env.namespace
    cap = "sys-j463-agent-%s" % engine
    cluster = ctx.env.cluster
    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_agent(cap, ns),
                    "delete agent " + cap)
        cluster.create_agent(cap, ns, {"maxConcurrentJobs": 1})
        holder = ctx.env.create_job(
            "J463", engine, "j5_stall", "scenario:j5_stall", agent=cap,
            wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=holder: cluster.delete_job(n, ns),
                    "delete job " + holder)
        _poll_phase(ctx, holder, "Running", timeout=240.0)
        queued = ctx.env.create_job(
            "J463", engine, "noop", "scenario:noop", agent=cap,
            wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=queued: cluster.delete_job(n, ns),
                    "delete job " + queued)
        phase = _poll_phase(ctx, queued, "Queued", timeout=120.0)
        ctx.assert_eq("j463.capacity.queued", phase, "Queued",
                      detail="the run never queued behind the holder: %r" % phase)
        ctx.observe("job", "capacity", "Pending", "Queued", key="job/" + queued,
                    observed=phase)

        for rnd in ("first", "second"):
            cluster.restart_worker_job(queued, ns, persist=False)
            try:
                def _ready():
                    obj = cluster.get("agent", cap, ns) or {}
                    return obj if (obj.get("status") or {}).get("ready") is True else None
                poll_until(_ready, timeout=240.0, interval=5.0,
                           desc="agent %s ready after the %s restart" % (cap, rnd))
            except TimeoutError:
                ctx.fail("j463.%s.ready" % rnd,
                         "the agent never came back after the restart")
                return
            phase = _phase(ctx, queued)
            ctx.assert_eq("j463.%s.requeued" % rnd, phase, "Queued",
                          detail="the run left the queue: %r" % phase)
            ctx.observe("job", "agent-restart", "Queued", "Queued",
                        key="job/" + queued, observed=phase)

        code, status = _post_action(ctx, queued, "/kill", {}, "kill")
        ctx.assert_in("j463.kill.post", code, (200, 202),
                      detail="the kill was refused: %s" % str(status)[:200])
        phase = _poll_phase(ctx, queued, "Completed")
        ctx.assert_eq("j463.kill.done", phase, "Completed",
                      detail="the killed run ended as %r" % phase)
        ctx.observe("job", "kill", "Queued", "Completed", key="job/" + queued,
                    observed=phase)
        # Free the holder slot and end the holder.
        cluster.free_job(holder, ns)
        _poll_phase(ctx, holder, "Completed", timeout=180.0)


CASES = [
    CaseSpec("J463-01", "the retried run waits in the queue",
             "corrections", "the stop and the worker-start follow the retry",
             run=run_failed_retry_queue),
    CaseSpec("J463-02", "the queued run over two worker restarts",
             "corrections", "requeued twice, then killed while waiting",
             run=run_restart_chain),
]
