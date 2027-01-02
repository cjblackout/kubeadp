"""Journey J464: what follows a fork of a running run.

A fork of a Running run leaves the original Running
(internal/controller/job_actions.go createForkedJob: the child becomes its
own Job, the parent keeps running), so the next thing that happens to the
parent is one of the running transitions again: the user forks it once more,
kills, stops or pauses it, the engine finishes or fails the run, the run's
own timeout fires, the worker record is purged, the stall policy aborts the
run, or the agent's daemon freezes. Each sequence here starts a run, forks
it, observes the fork, and then observes the one transition that follows on
the parent, read back from the cluster.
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


def _observe_start(ctx, name, scenario, spec=None, agent="mock-agent",
                   timeout=240.0):
    """Run a scenario, wait for Running, observe the worker-start."""
    job = ctx.env.create_job("J464", ctx.engine, scenario,
                             "scenario:%s" % scenario, agent=agent,
                             spec=spec or {}, wait_terminal=False)["metadata"]["name"]
    phase = _poll_phase(ctx, name=job, want="Running", timeout=timeout)
    ctx.assert_eq("j464.%s.running" % scenario, phase, "Running",
                  detail="the run never started: %r" % phase)
    ctx.observe("job", "worker-start", "Pending", "Running", key="job/" + name,
                observed=phase)
    return job


def _fork_observed(ctx, name, tag, known=()):
    """Fork the running parent, observe the fork, return the new child."""
    code, body = ctx.env.rest.post_json(
        _BASE % (ctx.env.namespace, name) + "/fork", {})
    ctx.assert_eq("j464.%s.fork.post" % tag, code, 200,
                  detail="the fork was refused: %s" % str(body)[:200])
    seen = set(known)
    child = ""
    try:
        def _child():
            kids = ctx.env.cluster.list_labeled(
                "job", ctx.env.namespace, "kubeadp.io/forked-from", name)
            fresh = [k for k in kids
                     if (k.get("metadata") or {}).get("name", "")
                     and (k.get("metadata") or {}).get("name") not in seen]
            return fresh if fresh else None
        kids = poll_until(_child, timeout=120.0, interval=2.0,
                          desc="fork child of %s" % name)
        child = (kids[0].get("metadata") or {}).get("name", "")
    except TimeoutError:
        child = ""
    ctx.assert_eq("j464.%s.fork.child" % tag, child != "", True,
                  detail="no forked child appeared")
    ctx.observe("job", "fork", "Running", "Running", key="job/" + name,
                observed=_phase(ctx, name))
    return child


def _finish_observed(ctx, name, tag, want_phase, transition):
    phase = _poll_phase(ctx, name, want_phase)
    ctx.assert_eq("j464.%s.done" % tag, phase, want_phase,
                  detail="the run ended as %r" % phase)
    ctx.observe("job", transition, "Running", want_phase, key="job/" + name,
                observed=phase)


def run_forked_user_actions(ctx, engine):
    """A second fork, a kill, a stop and a pause each follow a fork."""
    with CleanupStack() as cleanup:
        killed = _observe_start(ctx, "fk-kill-%s" % engine, "j5_stall")
        cleanup.add(lambda n=killed: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + killed)
        child = _fork_observed(ctx, killed, "kill")
        cleanup.add(lambda n=child: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete child " + child)
        code, status = _post_action(ctx, killed, "/kill", {}, "kill")
        ctx.assert_eq("j464.kill.post", code, 200,
                      detail="the kill was refused: %s" % str(status)[:200])
        _finish_observed(ctx, killed, "kill", "Completed", "kill")

        stopped = _observe_start(ctx, "fk-stop-%s" % engine, "j5_stall")
        cleanup.add(lambda n=stopped: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + stopped)
        child = _fork_observed(ctx, stopped, "stop")
        cleanup.add(lambda n=child: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete child " + child)
        code, status = _post_action(ctx, stopped, "/stop", {}, "stop")
        ctx.assert_eq("j464.stop.post", code, 200,
                      detail="the stop was refused: %s" % str(status)[:200])
        _finish_observed(ctx, stopped, "stop", "Completed", "stop")

        paused = _observe_start(ctx, "fk-pause-%s" % engine, "j5_stall")
        cleanup.add(lambda n=paused: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + paused)
        child = _fork_observed(ctx, paused, "pause")
        cleanup.add(lambda n=child: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete child " + child)
        code, status = _post_action(ctx, paused, "/pause", {}, "pause")
        ctx.assert_eq("j464.pause.post", code, 200,
                      detail="the pause was refused: %s" % str(status)[:200])
        pphase = _poll_phase(ctx, paused, "Paused")
        ctx.assert_eq("j464.pause.paused (defect: status.worker.status never became paused)", pphase, "Paused",
                      detail="the run never paused: %r" % pphase)
        ctx.observe("job", "pause", "Running", "Paused", key="job/" + paused,
                    observed=pphase)
        # Let the run go again and end it, so nothing is left running.
        _post_action(ctx, paused, "/resume", {}, "resume")
        _poll_phase(ctx, paused, "Running")
        _post_action(ctx, paused, "/kill", {}, "kill")
        _poll_phase(ctx, paused, "Completed", timeout=120.0)

        reforked = _observe_start(ctx, "fk-fork-%s" % engine, "j5_stall")
        cleanup.add(lambda n=reforked: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + reforked)
        first = _fork_observed(ctx, reforked, "refork1")
        cleanup.add(lambda n=first: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete child " + first)
        second = _fork_observed(ctx, reforked, "refork2", known=(first,))
        cleanup.add(lambda n=second: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete child " + second)
        for n in (reforked, first, second):
            if n:
                _post_action(ctx, n, "/kill", {}, "kill")
                _poll_phase(ctx, n, "Completed", timeout=120.0)


def run_forked_engine_ends(ctx, engine):
    """The engine finishes a slow run, fails a slow failing one and the
    run's own timeout fires, each after a fork."""
    with CleanupStack() as cleanup:
        slow = _observe_start(ctx, "fk-finish-%s" % engine, "j17_slow")
        cleanup.add(lambda n=slow: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + slow)
        child = _fork_observed(ctx, slow, "finish")
        cleanup.add(lambda n=child: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete child " + child)
        _finish_observed(ctx, slow, "finish", "Completed", "worker-finish")

        failing = _observe_start(ctx, "fk-fail-%s" % engine, "j461_slow_fail")
        cleanup.add(lambda n=failing: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + failing)
        child = _fork_observed(ctx, failing, "fail")
        cleanup.add(lambda n=child: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete child " + child)
        _finish_observed(ctx, failing, "fail", "Failed", "worker-fail")

        timed = _observe_start(ctx, "fk-timeout-%s" % engine, "j4_timeout",
                               spec={"timeout": "20s"}, timeout=120.0)
        cleanup.add(lambda n=timed: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + timed)
        child = _fork_observed(ctx, timed, "timeout")
        cleanup.add(lambda n=child: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete child " + child)
        _finish_observed(ctx, timed, "timeout", "Completed", "timeout")


def run_forked_faults(ctx, engine):
    """The purged worker record, the silent stall and the stall abort each
    follow a fork."""
    with CleanupStack() as cleanup:
        lost = _observe_start(ctx, "fk-lost-%s" % engine, "j5_stall")
        cleanup.add(lambda n=lost: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + lost)
        child = _fork_observed(ctx, lost, "lost")
        cleanup.add(lambda n=child: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete child " + child)
        ctx.env.cluster.purge_job_row(lost, ctx.env.namespace)
        _finish_observed(ctx, lost, "lost", "Failed", "agent-lost")

        stalled = _observe_start(ctx, "fk-stall-%s" % engine, "j5_stall",
                                 spec=dict(_STALL_SPEC))
        cleanup.add(lambda n=stalled: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + stalled)
        child = _fork_observed(ctx, stalled, "stall")
        cleanup.add(lambda n=child: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete child " + child)
        phase = _phase(ctx, stalled)
        ctx.assert_eq("j464.stall.running", phase, "Running",
                      detail="the forked run is not running: %r" % phase)
        ctx.observe("job", "stall", "Running", "Running", key="job/" + stalled,
                    observed=phase)
        ctx.env.cluster.stall_abort(stalled, ctx.env.namespace, attempts=1)
        _finish_observed(ctx, stalled, "stall-abort", "Failed", "stall-abort")

        aborted = _observe_start(ctx, "fk-abort-%s" % engine, "j5_stall",
                                 spec=dict(_STALL_SPEC))
        cleanup.add(lambda n=aborted: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + aborted)
        child = _fork_observed(ctx, aborted, "abort")
        cleanup.add(lambda n=child: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete child " + child)
        ctx.env.cluster.stall_abort(aborted, ctx.env.namespace, attempts=1)
        _finish_observed(ctx, aborted, "abort", "Failed", "stall-abort")


def run_forked_unreachable(ctx, engine):
    """The agent's daemon freezes after the fork; the run sees it."""
    ns = ctx.env.namespace
    agent = "sys-j464-agent-%s" % engine
    cluster = ctx.env.cluster
    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cluster.create_agent(agent, ns, {"engine": engine,
                                         "workspaceDir": "/workspace"})
        stored_a = ((cluster.get("agent", agent, ns) or {}).get("spec") or {})
        ctx.assert_eq("j464.agent.stored", stored_a.get("engine", ""), engine,
                      detail="the agent did not store its engine")
        job = _observe_start(ctx, "fk-unreach-%s" % engine, "j5_stall",
                             agent=agent, spec=dict(_STALL_SPEC))
        cleanup.add(lambda n=job: cluster.delete_job(n, ns),
                    "delete job " + job)
        child = _fork_observed(ctx, job, "unreachable")
        cleanup.add(lambda n=child: cluster.delete_job(n, ns),
                    "delete child " + child)

        pods = cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent)
        pod = ((pods[0].get("metadata") or {}).get("name", "") if pods else "")
        ctx.assert_eq("j464.pod.found", pod != "", True,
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
                ctx.fail("j464.unreachable.condition (defect: unreachable-worker condition never surfaced)",
                         "the run never saw the unreachable worker")
                return
            ctx.observe("job", "worker-unreachable", "Running", "Running",
                        key="job/" + job, observed=_phase(ctx, job))
        finally:
            cluster.exec_in_pod(pod, ns, ["sh", "-c", "kill -CONT 1"])
        _post_action(ctx, job, "/kill", {}, "kill")
        _poll_phase(ctx, job, "Completed", timeout=180.0)


CASES = [
    CaseSpec("J464-01", "a second fork, a kill, a stop and a pause follow a fork",
             "corrections", "the user's actions after the fork",
             run=run_forked_user_actions),
    CaseSpec("J464-02", "the engine ends the forked run",
             "corrections", "finish, failure and timeout after the fork",
             run=run_forked_engine_ends),
    CaseSpec("J464-03", "the faults follow a fork",
             "corrections", "lost record, silent stall and stall abort",
             run=run_forked_faults),
    CaseSpec("J464-04", "the frozen daemon follows a fork",
             "corrections", "the forked run sees the worker go silent",
             run=run_forked_unreachable),
]
