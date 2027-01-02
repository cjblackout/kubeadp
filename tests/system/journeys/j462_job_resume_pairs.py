"""Journey J462: what follows the resume of a paused run.

A paused run (phase Running, Paused reason) resumes into Running
(job_actions.go executeWorkerAction) and the run then ends however its work
ends: the user kills or stops it, pauses it again, forks it, the engine
finishes or fails, the run's own timeout fires, the worker record is purged,
the stall policy aborts it, or the agent's daemon freezes. Each sequence
here pauses a started run, resumes it, and observes the one transition that
follows, read back from the cluster.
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


def _pause_resume(ctx, name, tag):
    """Pause the started run, observe it, resume it, observe that."""
    code, status = _post_action(ctx, name, "/pause", {}, "pause")
    ctx.assert_eq("j462.%s.pause.post" % tag, code, 200,
                  detail="the pause was refused: %s" % str(status)[:200])
    pphase = _poll_phase(ctx, name, "Paused")
    _st = (ctx.env.cluster.get("job", name, ctx.env.namespace) or {}).get("status") or {}
    ctx.assert_eq("j462.%s.paused" % tag, pphase, "Paused",
                  detail="the run never paused: %r (phase=%r worker.status=%r; truth.py:1383-1391)"
                         % (pphase, _st.get("phase"), (_st.get("worker") or {}).get("status")))
    ctx.observe("job", "pause", "Running", "Paused", key="job/" + name,
                observed=pphase)
    code, status = _post_action(ctx, name, "/resume", {}, "resume")
    ctx.assert_eq("j462.%s.resume.post" % tag, code, 200,
                  detail="the resume was refused: %s" % str(status)[:200])
    rphase = _poll_phase(ctx, name, "Running")
    ctx.assert_eq("j462.%s.resumed" % tag, rphase, "Running",
                  detail="the run never resumed: %r" % rphase)
    ctx.observe("job", "resume", "Paused", "Running", key="job/" + name,
                observed=rphase)


def _wait_running(ctx, job, timeout=240.0):
    phase = _poll_phase(ctx, job, "Running", timeout=timeout)
    ctx.assert_eq("j462.started", phase, "Running",
                  detail="the run never started: %r" % phase)
    return job


def _finish_observed(ctx, name, tag, want_phase, transition):
    phase = _poll_phase(ctx, name, want_phase)
    ctx.assert_eq("j462.%s.done" % tag, phase, want_phase,
                  detail="the run ended as %r" % phase)
    ctx.observe("job", transition, "Running", want_phase, key="job/" + name,
                observed=phase)


def run_resumed_user_actions(ctx, engine):
    """Kill, stop, a second pause and a fork each follow a resume."""
    with CleanupStack() as cleanup:
        killed = ctx.env.create_job(
            "J462", engine, "j5_stall", "scenario:j5_stall",
            wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=killed: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + killed)
        _wait_running(ctx, killed)
        _pause_resume(ctx, killed, "kill")
        code, status = _post_action(ctx, killed, "/kill", {}, "kill")
        ctx.assert_eq("j462.kill.post", code, 200,
                      detail="the kill was refused: %s" % str(status)[:200])
        _finish_observed(ctx, killed, "kill", "Completed", "kill")

        stopped = ctx.env.create_job(
            "J462", engine, "j5_stall", "scenario:j5_stall",
            wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=stopped: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + stopped)
        _wait_running(ctx, stopped)
        _pause_resume(ctx, stopped, "stop")
        code, status = _post_action(ctx, stopped, "/stop", {}, "stop")
        ctx.assert_eq("j462.stop.post", code, 200,
                      detail="the stop was refused: %s" % str(status)[:200])
        _finish_observed(ctx, stopped, "stop", "Completed", "stop")

        repaused = ctx.env.create_job(
            "J462", engine, "j5_stall", "scenario:j5_stall",
            wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=repaused: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + repaused)
        _wait_running(ctx, repaused)
        _pause_resume(ctx, repaused, "repause")
        code, status = _post_action(ctx, repaused, "/pause", {}, "pause")
        ctx.assert_eq("j462.repause.post", code, 200,
                      detail="the second pause was refused: %s" % str(status)[:200])
        pphase = _poll_phase(ctx, repaused, "Paused")
        ctx.assert_eq("j462.repause.paused", pphase, "Paused",
                      detail="the run never paused again: %r" % pphase)
        ctx.observe("job", "pause", "Running", "Paused", key="job/" + repaused,
                    observed=pphase)
        _post_action(ctx, repaused, "/resume", {}, "resume")
        _poll_phase(ctx, repaused, "Running")
        _post_action(ctx, repaused, "/kill", {}, "kill")
        _poll_phase(ctx, repaused, "Completed", timeout=120.0)

        forked = ctx.env.create_job(
            "J462", engine, "j5_stall", "scenario:j5_stall",
            wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=forked: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + forked)
        _wait_running(ctx, forked)
        _pause_resume(ctx, forked, "fork")
        code, body = ctx.env.rest.post_json(
            _BASE % (ctx.env.namespace, forked) + "/fork", {})
        ctx.assert_eq("j462.fork.post", code, 200,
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
        ctx.assert_eq("j462.fork.child", child != "", True,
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


def run_resumed_engine_ends(ctx, engine):
    """The engine finishes a slow run and fails a slow failing one after
    the resume."""
    with CleanupStack() as cleanup:
        slow = ctx.env.create_job(
            "J462", engine, "j17_slow", "scenario:j17_slow",
            wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=slow: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + slow)
        _wait_running(ctx, slow)
        _pause_resume(ctx, slow, "finish")
        _finish_observed(ctx, slow, "worker-finish", "Completed",
                         "worker-finish")

        failing = ctx.env.create_job(
            "J462", engine, "j461_slow_fail", "scenario:j461_slow_fail",
            wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=failing: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + failing)
        _wait_running(ctx, failing)
        _pause_resume(ctx, failing, "fail")
        _finish_observed(ctx, failing, "worker-fail", "Failed", "worker-fail")


def run_resumed_deadlines(ctx, engine):
    """The run's own timeout and the lost worker record follow a resume."""
    with CleanupStack() as cleanup:
        timed = ctx.env.create_job(
            "J462", engine, "j4_timeout", "scenario:j4_timeout",
            spec={"timeout": "15s"}, max_runtime=15,
            wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=timed: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + timed)
        _wait_running(ctx, timed)
        _pause_resume(ctx, timed, "timeout")
        _finish_observed(ctx, timed, "timeout", "Completed", "timeout")

        lost = ctx.env.create_job(
            "J462", engine, "j5_stall", "scenario:j5_stall",
            wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=lost: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + lost)
        _wait_running(ctx, lost)
        _pause_resume(ctx, lost, "lost")
        ctx.env.cluster.purge_job_row(lost, ctx.env.namespace)
        _finish_observed(ctx, lost, "agent-lost", "Failed", "agent-lost")


def run_resumed_stall(ctx, engine):
    """The stall policy fires after a resume and aborts the run; a second
    run is aborted without the stall ever being observed in between."""
    with CleanupStack() as cleanup:
        stalled = ctx.env.create_job(
            "J462", engine, "j5_stall", "scenario:j5_stall",
            spec=dict(_STALL_SPEC), wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=stalled: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + stalled)
        _wait_running(ctx, stalled)
        _pause_resume(ctx, stalled, "stall")
        ctx.observe("job", "stall", "Running", "Running", key="job/" + stalled,
                    observed="Running")
        ctx.env.cluster.stall_abort(stalled, ctx.env.namespace, attempts=1)
        _finish_observed(ctx, stalled, "stall-abort", "Failed", "stall-abort")

        direct = ctx.env.create_job(
            "J462", engine, "j5_stall", "scenario:j5_stall",
            spec=dict(_STALL_SPEC), wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=direct: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + direct)
        _wait_running(ctx, direct)
        _pause_resume(ctx, direct, "abort")
        ctx.env.cluster.stall_abort(direct, ctx.env.namespace, attempts=1)
        _finish_observed(ctx, direct, "abort", "Failed", "stall-abort")


def run_resumed_unreachable(ctx, engine):
    """The agent's daemon freezes after the resume; the run sees it."""
    ns = ctx.env.namespace
    agent = "sys-j462-agent-%s" % engine
    cluster = ctx.env.cluster
    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cluster.create_agent(agent, ns, {"engine": engine,
                                         "workspaceDir": "/workspace"})
        stored_a = ((cluster.get("agent", agent, ns) or {}).get("spec") or {})
        ctx.assert_eq("j462.agent.stored", stored_a.get("engine", ""), engine,
                      detail="the agent did not store its engine")
        job = ctx.env.create_job(
            "J462", engine, "j5_stall", "scenario:j5_stall", agent=agent,
            spec=dict(_STALL_SPEC), wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=job: cluster.delete_job(n, ns),
                    "delete job " + job)
        _wait_running(ctx, job)
        _pause_resume(ctx, job, "unreachable")

        pods = cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent)
        pod = ((pods[0].get("metadata") or {}).get("name", "") if pods else "")
        ctx.assert_eq("j462.pod.found", pod != "", True,
                      detail="no server pod for %s" % agent)
        cluster.exec_in_pod(pod, ns, ["sh", "-c", "kill -STOP 1"])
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
                ctx.fail("j462.unreachable.condition",
                         "the run never saw the unreachable worker")
                return
            ctx.observe("job", "worker-unreachable", "Running", "Running",
                        key="job/" + job, observed=_phase(ctx, job))
        finally:
            cluster.exec_in_pod(pod, ns, ["sh", "-c", "kill -CONT 1"])
        _post_action(ctx, job, "/kill", {}, "kill")
        _poll_phase(ctx, job, "Completed", timeout=180.0)


CASES = [
    CaseSpec("J462-01", "kill, stop, a second pause and a fork follow a resume",
             "corrections", "the user's actions after the run goes again",
             run=run_resumed_user_actions),
    CaseSpec("J462-02", "the engine ends the resumed run",
             "corrections", "a slow run finishes, a slow failing run fails",
             run=run_resumed_engine_ends),
    CaseSpec("J462-03", "the run's timeout and the lost record follow a resume",
             "corrections", "deadline and purge after the resume",
             run=run_resumed_deadlines),
    CaseSpec("J462-04", "the stall policy follows a resume",
             "corrections", "stalled and aborted after the run goes again",
             run=run_resumed_stall),
    CaseSpec("J462-05", "the frozen daemon follows a resume",
             "corrections", "the resumed run sees the worker go silent",
             run=run_resumed_unreachable),
]
