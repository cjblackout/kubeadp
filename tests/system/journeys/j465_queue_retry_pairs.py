"""Journey J465: the queue chains and the retries of the ended runs.

A retried run waits in Queued until a slot frees (Queued--worker-start) or
the user ends it (Queued--kill/stop-->Completed), and the agent's worker
restart requeues it (Queued--agent-restart-->Queued, job_state.go boot
change). An ended run - killed, stopped, lost with its worker record or
aborted by the stall policy - goes back to Queued when the user retries it
(job_actions.go resetForRetry). Each sequence here observes the two
transitions of one chain on the same run, read back from the cluster.
"""

from __future__ import annotations

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until
from truth import job_state

ENGINES = ["opencode"]
_BASE = "/api/v1/namespaces/%s/jobs/%s"
_STALL_SPEC = {"stallPolicy": {"enabled": True, "maxRetries": 1,
                               "threshold": "60s", "backoff": "10s"}}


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


def _retry_queued(ctx, name, from_state, tag, scenario="noop"):
    """Retry a finished run and observe it land back in Queued. The retry
    prompt chooses what the rerun executes (the spec is kept)."""
    code, body = ctx.env.rest.post_json(
        _BASE % (ctx.env.namespace, name) + "/retry",
        {"prompt": "scenario:%s j465 retry of %s" % (scenario, name)})
    ctx.assert_eq("j465.%s.retry.post" % tag, code, 200,
                  detail="the retry was refused: %s" % str(body)[:200])
    ctx.prove("rest", "POST " + _BASE % (ctx.env.namespace, name) + "/retry",
              (body or {}).get("status"), "retried",
              label="j465.%s.retry.rest" % tag)
    phase = _poll_phase(ctx, name, "Queued", timeout=120.0)
    ctx.assert_eq("j465.%s.queued" % tag, phase, "Queued",
                  detail="the retried run never queued: %r" % phase)
    ctx.observe("job", "retry", from_state, "Queued", key="job/" + name,
                observed=phase)


def _observe_running(ctx, name, want="Running", timeout=240.0):
    phase = _poll_phase(ctx, name, want, timeout=timeout)
    ctx.assert_eq("j465.started", phase, want,
                  detail="the run never left the queue: %r" % phase)
    ctx.observe("job", "worker-start", "Queued", want, key="job/" + name,
                observed=phase)


def _finish_observed(ctx, name, tag, want_phase, transition):
    phase = _poll_phase(ctx, name, want_phase)
    ctx.assert_eq("j465.%s.done" % tag, phase, want_phase,
                  detail="the run ended as %r" % phase)
    ctx.observe("job", transition, "Running", want_phase, key="job/" + name,
                observed=phase)


def _make_failed(ctx, engine, case_id, scenario, cleanup, spec=None,
                 agent="mock-agent"):
    """Run a scenario to its end and return the finished job name."""
    job = ctx.env.create_job(case_id, engine, scenario, "scenario:%s" % scenario,
                             agent=agent, spec=spec or {},
                             wait_terminal=True)["metadata"]["name"]
    cleanup.add(lambda n=job: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                "delete job " + job)
    return job


def run_restarted_queue_ends(ctx, engine):
    """After a worker restart the queued run is stopped by the user, and
    another one starts once the holder frees its slot."""
    ns = ctx.env.namespace
    cap = "sys-j465-agent-%s" % engine
    cluster = ctx.env.cluster
    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_agent(cap, ns),
                    "delete agent " + cap)
        cluster.create_agent(cap, ns, {"maxConcurrentJobs": 1})
        holder = ctx.env.create_job(
            "J465-01", engine, "j5_stall", "scenario:j5_stall", agent=cap,
            wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=holder: cluster.delete_job(n, ns),
                    "delete job " + holder)
        _poll_phase(ctx, holder, "Running", timeout=240.0)

        stopped = ctx.env.create_job(
            "J465-01", engine, "noop", "scenario:noop", agent=cap,
            wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=stopped: cluster.delete_job(n, ns),
                    "delete job " + stopped)
        phase = _poll_phase(ctx, stopped, "Queued", timeout=120.0)
        ctx.assert_eq("j465.stop.queued", phase, "Queued",
                      detail="the run never queued behind the holder: %r" % phase)
        cluster.restart_worker_job(stopped, ns, persist=False)
        try:
            def _ready():
                obj = cluster.get("agent", cap, ns) or {}
                return obj if (obj.get("status") or {}).get("ready") is True else None
            poll_until(_ready, timeout=240.0, interval=5.0,
                       desc="agent %s ready after the restart" % cap)
        except TimeoutError:
            ctx.fail("j465.stop.ready",
                     "the agent never came back after the restart")
            return
        phase = _phase(ctx, stopped)
        ctx.assert_eq("j465.stop.requeued", phase, "Queued",
                      detail="the run left the queue over the restart: %r" % phase)
        ctx.observe("job", "agent-restart", "Queued", "Queued",
                    key="job/" + stopped, observed=phase)
        code, status = _post_action(ctx, stopped, "/stop", {}, "stop")
        ctx.assert_eq("j465.stop.post", code, 200,
                      detail="the stop was refused: %s" % str(status)[:200])
        phase = _poll_phase(ctx, stopped, "Completed")
        ctx.assert_eq("j465.stop.done", phase, "Completed",
                      detail="the stopped run ended as %r" % phase)
        ctx.observe("job", "stop", "Queued", "Completed", key="job/" + stopped,
                    observed=phase)

        started = ctx.env.create_job(
            "J465-01", engine, "noop", "scenario:noop", agent=cap,
            wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=started: cluster.delete_job(n, ns),
                    "delete job " + started)
        phase = _poll_phase(ctx, started, "Queued", timeout=120.0)
        ctx.assert_eq("j465.start.queued", phase, "Queued",
                      detail="the run never queued behind the holder: %r" % phase)
        cluster.restart_worker_job(started, ns, persist=False)
        try:
            def _ready2():
                obj = cluster.get("agent", cap, ns) or {}
                return obj if (obj.get("status") or {}).get("ready") is True else None
            poll_until(_ready2, timeout=240.0, interval=5.0,
                       desc="agent %s ready after the second restart" % cap)
        except TimeoutError:
            ctx.fail("j465.start.ready",
                     "the agent never came back after the restart")
            return
        phase = _phase(ctx, started)
        ctx.assert_eq("j465.start.requeued", phase, "Queued",
                      detail="the run left the queue over the restart: %r" % phase)
        ctx.observe("job", "agent-restart", "Queued", "Queued",
                    key="job/" + started, observed=phase)
        # Free the holder slot: the queued run starts by itself.
        cluster.free_job(holder, ns)
        _poll_phase(ctx, holder, "Completed", timeout=180.0)
        phase = _poll_phase(ctx, started, "Running", timeout=240.0)
        ctx.assert_eq("j465.start.running", phase, "Running",
                      detail="the requeued run never started: %r" % phase)
        ctx.observe("job", "worker-start", "Queued", "Running",
                    key="job/" + started, observed=phase)
        code, status = _post_action(ctx, started, "/kill", {}, "kill")
        ctx.assert_eq("j465.start.kill", code, 200,
                      detail="the cleanup kill was refused: %s" % str(status)[:200])
        _poll_phase(ctx, started, "Completed", timeout=120.0)


def _make_capped_agent(ctx, engine, case_tag, cleanup):
    """Create a dedicated maxConcurrentJobs=1 agent so retried runs stay
    Queued behind a j5_stall holder until released."""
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


def _release_slot(ctx, cap, holder):
    """Free the j5_stall holder slot and wait for the controller to dequeue."""
    ns = ctx.env.namespace
    ctx.env.cluster.free_job(holder, ns)
    _poll_phase(ctx, holder, "Completed", timeout=180.0)
    ctx.env.cluster.dequeue(ns, cap)


def run_queued_end_retry(ctx, engine):
    """A run killed or stopped while it waits in the queue retries."""
    with CleanupStack() as cleanup:
        cap = _make_capped_agent(ctx, engine, "j465-02", cleanup)
        killed = _make_failed(ctx, engine, "J465-02", "j5_model_error", cleanup,
                              agent=cap)
        _st = (ctx.env.cluster.get("job", killed, ctx.env.namespace) or {}).get("status") or {}
        ctx.assert_eq("j465.kill.failed", _phase(ctx, killed), "Failed",
                      detail="the fault run did not fail (phase=%r worker.status=%r; truth.py:1383-1391)"
                             % (_st.get("phase"), (_st.get("worker") or {}).get("status")))
        stopped = _make_failed(ctx, engine, "J465-02", "j5_model_error", cleanup,
                               agent=cap)
        ctx.assert_eq("j465.stop.failed", _phase(ctx, stopped), "Failed",
                      detail="the fault run did not fail")
        _hold_slot(ctx, engine, "J465-02", cap, cleanup)

        _retry_queued(ctx, killed, "Failed", "kill")
        code, status = _post_action(ctx, killed, "/kill", {}, "kill")
        ctx.assert_eq("j465.kill.post", code, 200,
                      detail="the kill was refused: %s" % str(status)[:200])
        phase = _poll_phase(ctx, killed, "Completed")
        ctx.assert_eq("j465.kill.done", phase, "Completed",
                      detail="the killed run ended as %r" % phase)
        ctx.observe("job", "kill", "Queued", "Completed", key="job/" + killed,
                    observed=phase)
        _retry_queued(ctx, killed, "Completed", "kill2")

        _retry_queued(ctx, stopped, "Failed", "stop")
        code, status = _post_action(ctx, stopped, "/stop", {}, "stop")
        ctx.assert_eq("j465.stop.post", code, 200,
                      detail="the stop was refused: %s" % str(status)[:200])
        phase = _poll_phase(ctx, stopped, "Completed")
        ctx.assert_eq("j465.stop.done", phase, "Completed",
                      detail="the stopped run ended as %r" % phase)
        ctx.observe("job", "stop", "Queued", "Completed", key="job/" + stopped,
                    observed=phase)
        _retry_queued(ctx, stopped, "Completed", "stop2")


def run_queued_start_user(ctx, engine):
    """A kill, a stop and a pause each follow the start from the queue."""
    with CleanupStack() as cleanup:
        cap = _make_capped_agent(ctx, engine, "j465-03", cleanup)
        jobs = {}
        for tag in ("kill", "stop", "pause"):
            job = _make_failed(ctx, engine, "J465-03", "j5_model_error", cleanup,
                               agent=cap)
            ctx.assert_eq("j465.%s.failed" % tag, _phase(ctx, job), "Failed",
                          detail="the fault run did not fail")
            jobs[tag] = job

        for tag, path, action in (("kill", "/kill", "kill"),
                                  ("stop", "/stop", "stop")):
            job = jobs[tag]
            holder = _hold_slot(ctx, engine, "J465-03", cap, cleanup)
            _retry_queued(ctx, job, "Failed", tag, scenario="j5_stall")
            _release_slot(ctx, cap, holder)
            _observe_running(ctx, job)
            code, status = _post_action(ctx, job, path, {}, action)
            ctx.assert_eq("j465.%s.post" % tag, code, 200,
                          detail="the %s was refused: %s" % (action, str(status)[:200]))
            _finish_observed(ctx, job, tag, "Completed", action)

        job = jobs["pause"]
        holder = _hold_slot(ctx, engine, "J465-03", cap, cleanup)
        _retry_queued(ctx, job, "Failed", "pause", scenario="j5_stall")
        _release_slot(ctx, cap, holder)
        _observe_running(ctx, job)
        code, status = _post_action(ctx, job, "/pause", {}, "pause")
        ctx.assert_eq("j465.pause.post", code, 200,
                      detail="the pause was refused: %s" % str(status)[:200])
        pphase = _poll_phase(ctx, job, "Paused")
        ctx.assert_eq("j465.pause.paused", pphase, "Paused",
                      detail="the run never paused: %r" % pphase)
        ctx.observe("job", "pause", "Running", "Paused", key="job/" + job,
                    observed=pphase)
        # Let the run go again and end it, so nothing is left running.
        _post_action(ctx, job, "/resume", {}, "resume")
        _poll_phase(ctx, job, "Running")
        _post_action(ctx, job, "/kill", {}, "kill")
        _poll_phase(ctx, job, "Completed", timeout=120.0)


def run_queued_start_fork_lost(ctx, engine):
    """A fork and the purged worker record each follow the start from the
    queue."""
    with CleanupStack() as cleanup:
        cap = _make_capped_agent(ctx, engine, "j465-04", cleanup)
        forked = _make_failed(ctx, engine, "J465-04", "j5_model_error", cleanup,
                              agent=cap)
        _st = (ctx.env.cluster.get("job", forked, ctx.env.namespace) or {}).get("status") or {}
        ctx.assert_eq("j465.fork.failed", _phase(ctx, forked), "Failed",
                      detail="the fault run did not fail (phase=%r worker.status=%r; truth.py:1383-1391)"
                             % (_st.get("phase"), (_st.get("worker") or {}).get("status")))
        lost = _make_failed(ctx, engine, "J465-04", "j5_model_error", cleanup,
                            agent=cap)
        ctx.assert_eq("j465.lost.failed", _phase(ctx, lost), "Failed",
                      detail="the fault run did not fail")

        holder = _hold_slot(ctx, engine, "J465-04", cap, cleanup)
        _retry_queued(ctx, forked, "Failed", "fork", scenario="j5_stall")
        _release_slot(ctx, cap, holder)
        _observe_running(ctx, forked)
        code, body = ctx.env.rest.post_json(
            _BASE % (ctx.env.namespace, forked) + "/fork", {})
        ctx.assert_eq("j465.fork.post", code, 200,
                      detail="the fork was refused: %s" % str(body)[:200])
        child = ""
        try:
            def _child():
                kids = ctx.env.cluster.list_labeled(
                    "job", ctx.env.namespace, "kubeadp.io/forked-from", forked)
                kids = [k for k in kids
                        if (k.get("metadata") or {}).get("name", "")]
                return kids if kids else None
            kids = poll_until(_child, timeout=120.0, interval=2.0,
                              desc="fork child of %s" % forked)
            child = (kids[0].get("metadata") or {}).get("name", "")
        except TimeoutError:
            child = ""
        ctx.assert_eq("j465.fork.child", child != "", True,
                      detail="no forked child appeared")
        if child:
            cleanup.add(lambda n=child: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                        "delete child " + child)
        ctx.observe("job", "fork", "Running", "Running", key="job/" + forked,
                    observed=_phase(ctx, forked))
        for n in (forked, child):
            if n:
                _post_action(ctx, n, "/kill", {}, "kill")
                _poll_phase(ctx, n, "Completed", timeout=120.0)

        holder = _hold_slot(ctx, engine, "J465-04", cap, cleanup)
        _retry_queued(ctx, lost, "Failed", "lost", scenario="j5_stall")
        _release_slot(ctx, cap, holder)
        _observe_running(ctx, lost)
        ctx.env.cluster.purge_job_row(lost, ctx.env.namespace)
        _finish_observed(ctx, lost, "lost", "Failed", "agent-lost")


def run_queued_start_engine(ctx, engine):
    """The engine finishes a slow run, fails a slow failing one and the
    run's own timeout fires, each after the start from the queue."""
    with CleanupStack() as cleanup:
        cap = _make_capped_agent(ctx, engine, "j465-05", cleanup)
        slow = _make_failed(ctx, engine, "J465-05", "j17_slow", cleanup,
                            agent=cap)
        ctx.assert_eq("j465.finish.done", _phase(ctx, slow), "Completed",
                      detail="the slow run did not finish")
        failing = _make_failed(ctx, engine, "J465-05", "j461_slow_fail", cleanup,
                               agent=cap)
        ctx.assert_eq("j465.fail.done", _phase(ctx, failing), "Failed",
                      detail="the fault run did not fail")
        timed = _make_failed(ctx, engine, "J465-05", "j4_timeout", cleanup,
                             spec={"timeout": "20s"}, agent=cap)
        ctx.assert_eq("j465.timeout.done", _phase(ctx, timed), "Completed",
                      detail="the timed run did not finish")

        holder = _hold_slot(ctx, engine, "J465-05", cap, cleanup)
        _retry_queued(ctx, slow, "Completed", "finish", scenario="j17_slow")
        _release_slot(ctx, cap, holder)
        _observe_running(ctx, slow)
        _finish_observed(ctx, slow, "finish", "Completed", "worker-finish")

        holder = _hold_slot(ctx, engine, "J465-05", cap, cleanup)
        _retry_queued(ctx, failing, "Failed", "fail", scenario="j461_slow_fail")
        _release_slot(ctx, cap, holder)
        _observe_running(ctx, failing)
        _finish_observed(ctx, failing, "fail", "Failed", "worker-fail")

        holder = _hold_slot(ctx, engine, "J465-05", cap, cleanup)
        _retry_queued(ctx, timed, "Completed", "timeout", scenario="j4_timeout")
        _release_slot(ctx, cap, holder)
        _observe_running(ctx, timed)
        _finish_observed(ctx, timed, "timeout", "Completed", "timeout")


def run_queued_start_faults(ctx, engine):
    """The silent stall and the stall abort each follow the start from the
    queue."""
    with CleanupStack() as cleanup:
        cap = _make_capped_agent(ctx, engine, "j465-06", cleanup)
        for tag in ("stall", "abort"):
            # A stalled run never ends by itself: abort the original so the
            # retry has a finished run to start from.
            job = ctx.env.create_job(
                "J465-06", engine, "j5_stall", "scenario:j5_stall", agent=cap,
                spec=dict(_STALL_SPEC), wait_terminal=False)["metadata"]["name"]
            cleanup.add(lambda n=job: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                        "delete job " + job)
            _poll_phase(ctx, job, "Running", timeout=240.0)
            ctx.env.cluster.stall_abort(job, ctx.env.namespace, attempts=1)
            ctx.assert_eq("j465.%s.failed" % tag, _phase(ctx, job), "Failed",
                          detail="the aborted run did not fail")
            holder = _hold_slot(ctx, engine, "J465-06", cap, cleanup)
            _retry_queued(ctx, job, "Failed", tag, scenario="j5_stall")
            _release_slot(ctx, cap, holder)
            _observe_running(ctx, job)
            if tag == "stall":
                phase = _phase(ctx, job)
                ctx.assert_eq("j465.stall.running", phase, "Running",
                              detail="the retried run is not running: %r" % phase)
                ctx.observe("job", "stall", "Running", "Running",
                            key="job/" + job, observed=phase)
                ctx.env.cluster.stall_abort(job, ctx.env.namespace, attempts=1)
                _finish_observed(ctx, job, "stall-abort", "Failed", "stall-abort")
            else:
                ctx.env.cluster.stall_abort(job, ctx.env.namespace, attempts=1)
                _finish_observed(ctx, job, "abort", "Failed", "stall-abort")


def run_queued_start_unreachable(ctx, engine):
    """The agent's daemon freezes after the start from the queue."""
    ns = ctx.env.namespace
    agent = "sys-j465-unreach-%s" % engine
    cluster = ctx.env.cluster
    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cluster.create_agent(agent, ns, {"engine": engine,
                                         "workspaceDir": "/workspace",
                                         "maxConcurrentJobs": 1})
        stored_a = ((cluster.get("agent", agent, ns) or {}).get("spec") or {})
        ctx.assert_eq("j465.agent.stored", stored_a.get("engine", ""), engine,
                      detail="the agent did not store its engine")
        job = _make_failed(ctx, engine, "J465-07", "j5_model_error", cleanup,
                           agent=agent)
        _st = (ctx.env.cluster.get("job", job, ctx.env.namespace) or {}).get("status") or {}
        ctx.assert_eq("j465.unreach.failed", _phase(ctx, job), "Failed",
                      detail="the fault run did not fail (phase=%r worker.status=%r; truth.py:1383-1391)"
                             % (_st.get("phase"), (_st.get("worker") or {}).get("status")))
        holder = _hold_slot(ctx, engine, "J465-07", agent, cleanup)
        _retry_queued(ctx, job, "Failed", "unreach", scenario="j5_stall")
        _release_slot(ctx, agent, holder)
        _observe_running(ctx, job)

        pods = cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent)
        pod = ((pods[0].get("metadata") or {}).get("name", "") if pods else "")
        ctx.assert_eq("j465.pod.found", pod != "", True,
                      detail="no server pod for %s" % agent)
        cluster.cut_off(pod, ns)
        try:
            def _unreachable():
                obj = cluster.get("job", job, ns) or {}
                for c in ((obj.get("status") or {}).get("conditions") or []):
                    if c.get("reason") == "WorkerUnreachable":
                        return obj
                return None
            try:
                poll_until(_unreachable, timeout=240.0, interval=5.0,
                           desc="run sees the unreachable worker")
            except TimeoutError:
                ctx.fail("j465.unreachable.condition",
                         "the run never saw the unreachable worker")
                return
            ctx.observe("job", "worker-unreachable", "Running", "Running",
                        key="job/" + job, observed=_phase(ctx, job))
        finally:
            cluster.reconnect(pod, ns)
        _post_action(ctx, job, "/kill", {}, "kill")
        _poll_phase(ctx, job, "Completed", timeout=180.0)


def run_ended_retry(ctx, engine):
    """A run lost with its record, a killed run and a stalled run each
    retry back into the queue."""
    with CleanupStack() as cleanup:
        lost = _observe_start_j465(ctx, engine, "lost-%s" % engine, "j5_stall")
        cleanup.add(lambda n=lost: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + lost)
        ctx.env.cluster.purge_job_row(lost, ctx.env.namespace)
        _finish_observed(ctx, lost, "lost", "Failed", "agent-lost")
        # SPEC.md:214 & job_actions.go:546-554: a lost job whose worker record
        # is gone cannot be retried in place (404 job_not_found).
        lcode, lbody = ctx.env.rest.post_json(
            _BASE % (ctx.env.namespace, lost) + "/retry",
            {"prompt": "scenario:noop j465 retry of %s" % lost})
        ctx.assert_eq("j465.lost.retry.post", lcode, 404,
                      detail="expected 404 job_not_found for lost job: %s" % str(lbody)[:200])
        ctx.assert_in("j465.lost.retry.reason", "job_not_found", str(lbody))

        killed = _observe_start_j465(ctx, engine, "killed-%s" % engine, "j5_stall")
        cleanup.add(lambda n=killed: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + killed)
        code, status = _post_action(ctx, killed, "/kill", {}, "kill")
        ctx.assert_eq("j465.killed.post", code, 200,
                      detail="the kill was refused: %s" % str(status)[:200])
        _finish_observed(ctx, killed, "killed", "Completed", "kill")
        _retry_queued(ctx, killed, "Completed", "killed")

        stalled = _observe_start_j465(ctx, engine, "stalled-%s" % engine,
                                      "j5_stall", spec=dict(_STALL_SPEC))
        cleanup.add(lambda n=stalled: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + stalled)
        phase = _phase(ctx, stalled)
        ctx.assert_eq("j465.stalled.running", phase, "Running",
                      detail="the silent run is not running: %r" % phase)
        ctx.observe("job", "stall", "Running", "Running", key="job/" + stalled,
                    observed=phase)
        ctx.env.cluster.purge_job_row(stalled, ctx.env.namespace)
        _finish_observed(ctx, stalled, "stalled", "Failed", "agent-lost")


def _observe_start_j465(ctx, engine, tag, scenario, spec=None):
    """Run a scenario, wait for Running, observe the worker-start."""
    job = ctx.env.create_job("J465-08", ctx.engine, scenario,
                             "scenario:%s" % scenario, spec=spec or {},
                             wait_terminal=False)["metadata"]["name"]
    phase = _poll_phase(ctx, name=job, want="Running")
    ctx.assert_eq("j465.%s.running" % tag, phase, "Running",
                  detail="the run never started: %r" % phase)
    ctx.observe("job", "worker-start", "Pending", "Running", key="job/" + job,
                observed=phase)
    return job


CASES = [
    CaseSpec("J465-01", "the requeued run is stopped, another one starts",
             "corrections", "the queue over a worker restart",
             run=run_restarted_queue_ends),
    CaseSpec("J465-02", "the queued run that the user ends retries",
             "corrections", "kill and stop while queued, then a retry",
             run=run_queued_end_retry),
    CaseSpec("J465-03", "the user's actions follow the start from the queue",
             "corrections", "kill, stop and pause after the queued start",
             run=run_queued_start_user),
    CaseSpec("J465-04", "the fork and the lost record follow the queued start",
             "corrections", "a fork child appears, the record is purged",
             run=run_queued_start_fork_lost),
    CaseSpec("J465-05", "the engine ends the run that started from the queue",
             "corrections", "finish, failure and timeout after the queue",
             run=run_queued_start_engine),
    CaseSpec("J465-06", "the stall policy follows the queued start",
             "corrections", "the silent stall and the abort after the queue",
             run=run_queued_start_faults),
    CaseSpec("J465-07", "the frozen daemon follows the queued start",
             "corrections", "the started run sees the worker go silent",
             run=run_queued_start_unreachable),
    CaseSpec("J465-08", "the ended runs retry",
             "corrections", "lost, killed and stalled runs go back to the queue",
             run=run_ended_retry),
]
