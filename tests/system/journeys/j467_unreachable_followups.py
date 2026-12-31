"""Journey J467: what follows an unreachable worker.

When the agent's daemon freezes (kill -STOP on its server pod), the
controller keeps the run in phase Running and marks the worker
unreachable (job_state.go decideUnreachableJobState). From that state
the user forks, kills, pauses and stops the run, the engine ends it
(finish, failure, timeout), a purge of the worker record loses the run,
the stall policy takes over once the worker answers again, and a second
freeze makes the run unreachable twice. Each sequence observes both of
its transitions on the same run, read back from the cluster.
"""

from __future__ import annotations

import time

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

ENGINES = ["opencode"]
_BASE = "/api/v1/namespaces/%s/jobs/%s"
# The stall policy takes over after the frozen worker answers again.
_STALL_SPEC = {"stallPolicy": {"enabled": True, "maxRetries": 1,
                               "threshold": "20s", "backoff": "10s"}}


def _phase(ctx, name):
    obj = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
    return (obj.get("status") or {}).get("phase") or ""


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


def _stall_message(ctx, name):
    obj = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
    return ((obj.get("status") or {}).get("stall") or {}).get("message") or ""


def _post_action(ctx, name, path, payload, action_type, timeout=60.0):
    code, body = ctx.env.rest.post_json(_BASE % (ctx.env.namespace, name) + path,
                                        payload or {})
    if code == 202:
        action_id = (body or {}).get("actionId")
        rec = ctx.env.cluster.wait_recorded_action(
            name, ctx.env.namespace, action_type, action_id, timeout)
        return 202, (rec or {}).get("result") or ""
    return code, (body or {}).get("status") or ""


def _agent_pod(ctx, cluster, ns, agent, tag):
    pods = cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent)
    pod = ((pods[0].get("metadata") or {}).get("name", "") if pods else "")
    ctx.assert_eq("j467.%s.pod" % tag, pod != "", True,
                  detail="no server pod for %s" % agent)
    return pod


def _observe_unreachable(ctx, cluster, ns, name, tag):
    """Freeze the daemon of the run's agent and observe the unreachable
    worker on the run (the run stays Running)."""
    job = cluster.get("job", name, ns) or {}
    agent = ((job.get("spec") or {}).get("agentRef") or {}).get("name", "")
    pod = _agent_pod(ctx, cluster, ns, agent, tag)
    cluster.exec_in_pod(pod, ns, ["sh", "-c", "kill -STOP 1"])
    try:
        def _unreachable():
            obj = cluster.get("job", name, ns) or {}
            for c in ((obj.get("status") or {}).get("conditions") or []):
                if c.get("reason") == "WorkerUnreachable":
                    return obj
            return None
        try:
            poll_until(_unreachable, timeout=240.0, interval=5.0,
                       desc="run %s sees the unreachable worker" % name)
        except TimeoutError:
            ctx.fail("j467.%s.unreachable" % tag,
                     "the run never saw the unreachable worker")
            return
        ctx.observe("job", "worker-unreachable", "Running", "Running",
                    key="job/" + name, observed=_phase(ctx, name))
    finally:
        cluster.exec_in_pod(pod, ns, ["sh", "-c", "kill -CONT 1"])


def _wait_reachable(ctx, cluster, ns, name):
    """Wait until the run no longer reports the worker unreachable."""

    def _gone():
        obj = cluster.get("job", name, ns) or {}
        for c in ((obj.get("status") or {}).get("conditions") or []):
            if c.get("reason") == "WorkerUnreachable":
                return None
        return obj
    try:
        poll_until(_gone, timeout=240.0, interval=5.0,
                   desc="worker of %s reachable again" % name)
    except TimeoutError:
        ctx.fail("j467.reachable",
                 "the worker never became reachable again for %s" % name)


def _run_on_agent(ctx, engine, case_id, scenario, cleanup, agent,
                  spec=None, timeout=300.0):
    """Start a run on the dedicated agent and wait for it to be Running."""
    job = ctx.env.create_job(case_id, engine, scenario, "scenario:%s" % scenario,
                             agent=agent, spec=spec or {},
                             wait_terminal=False)["metadata"]["name"]
    cleanup.add(lambda n=job: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                "delete job " + job)
    phase = _poll_phase(ctx, job, "Running", timeout=timeout)
    ctx.assert_eq("j467.%s.running" % scenario, phase, "Running",
                  detail="the run never started: %r" % phase)
    return job


def _dedicated_agent(ctx, engine, name, cleanup):
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(name, ns, {"engine": engine,
                                            "workspaceDir": "/workspace"})
    cleanup.add(lambda: ctx.env.cluster.delete_agent(name, ns),
                "delete agent " + name)


def run_unreachable_user_ends(ctx, engine):
    """The fork happens while the worker is frozen; the killed run ends
    once it answers again."""
    ns = ctx.env.namespace
    cluster = ctx.env.cluster
    with CleanupStack() as cleanup:
        agent = "sys-j467-user-%s" % engine
        _dedicated_agent(ctx, engine, agent, cleanup)
        forked = _run_on_agent(ctx, engine, "J467-01-fork", "j5_stall",
                               cleanup, agent)
        killed = _run_on_agent(ctx, engine, "J467-01-kill", "j5_stall",
                               cleanup, agent)
        _observe_unreachable(ctx, cluster, ns, forked, "fork")
        code, body = ctx.env.rest.post_json(
            _BASE % (ns, forked) + "/fork", {})
        ctx.assert_eq("j467.fork.fork.post", code, 200,
                      detail="the fork was refused: %s" % str(body)[:200])
        try:
            def _child():
                kids = cluster.list_labeled(
                    "job", ns, "kubeadp.io/forked-from", forked)
                return kids or None
            kids = poll_until(_child, timeout=120.0, interval=2.0,
                              desc="fork child of %s" % forked)
            child = (kids[0].get("metadata") or {}).get("name", "")
        except TimeoutError:
            child = ""
        ctx.assert_eq("j467.fork.fork.child", child != "", True,
                      detail="no forked child appeared")
        cleanup.add(lambda n=child: cluster.delete_job(n, ns),
                    "delete fork child " + child)
        ctx.observe("job", "fork", "Running", "Running",
                    key="job/" + forked, observed=_phase(ctx, forked))

        _observe_unreachable(ctx, cluster, ns, killed, "kill")
        _post_action(ctx, killed, "/kill", {}, "kill")
        phase = _poll_phase(ctx, killed, "Completed", timeout=120.0)
        ctx.assert_eq("j467.kill.done", phase, "Completed",
                      detail="the killed run did not complete: %r" % phase)
        ctx.observe("job", "kill", "Running", "Completed",
                    key="job/" + killed, observed=phase)


def run_unreachable_pause_stop(ctx, engine):
    """The user pauses and stops the run after the frozen worker answers."""
    ns = ctx.env.namespace
    cluster = ctx.env.cluster
    with CleanupStack() as cleanup:
        agent = "sys-j467-act-%s" % engine
        _dedicated_agent(ctx, engine, agent, cleanup)
        paused = _run_on_agent(ctx, engine, "J467-02-pause", "j5_stall",
                               cleanup, agent)
        stopped = _run_on_agent(ctx, engine, "J467-02-stop", "j5_stall",
                                cleanup, agent)
        _observe_unreachable(ctx, cluster, ns, paused, "pause")
        _observe_unreachable(ctx, cluster, ns, stopped, "stop")

        _post_action(ctx, paused, "/pause", {}, "pause")
        phase = _poll_phase(ctx, paused, "Paused", timeout=120.0)
        ctx.assert_eq("j467.pause.paused", phase, "Paused",
                      detail="the paused run is not Paused: %r" % phase)
        ctx.observe("job", "pause", "Running", "Paused",
                    key="job/" + paused, observed=phase)
        _post_action(ctx, paused, "/resume", {}, "resume")

        _post_action(ctx, stopped, "/stop", {}, "stop")
        phase = _poll_phase(ctx, stopped, "Completed", timeout=120.0)
        ctx.assert_eq("j467.stop.done", phase, "Completed",
                      detail="the stopped run did not complete: %r" % phase)
        ctx.observe("job", "stop", "Running", "Completed",
                    key="job/" + stopped, observed=phase)


def run_unreachable_engine_ends(ctx, engine):
    """The engine fails the run and the timeout ends it while the worker
    is frozen; both recover their verdict without the worker."""
    ns = ctx.env.namespace
    cluster = ctx.env.cluster
    with CleanupStack() as cleanup:
        agent = "sys-j467-engine-%s" % engine
        _dedicated_agent(ctx, engine, agent, cleanup)
        spec = {"timeout": "20s"}
        failed = _run_on_agent(ctx, engine, "J467-03-fail", "j461_slow_fail",
                               cleanup, agent)
        timeout = _run_on_agent(ctx, engine, "J467-03-timeout", "j4_timeout",
                                cleanup, agent, spec=spec)
        _observe_unreachable(ctx, cluster, ns, failed, "fail")
        _observe_unreachable(ctx, cluster, ns, timeout, "timeout")

        phase = _poll_phase(ctx, failed, "Failed", timeout=240.0)
        ctx.assert_eq("j467.fail.done", phase, "Failed",
                      detail="the failing run did not fail: %r" % phase)
        ctx.observe("job", "worker-fail", "Running", "Failed",
                    key="job/" + failed, observed=phase)

        phase = _poll_phase(ctx, timeout, "Completed", timeout=240.0)
        ctx.assert_eq("j467.timeout.done", phase, "Completed",
                      detail="the timed out run did not complete: %r" % phase)
        ctx.observe("job", "timeout", "Running", "Completed",
                    key="job/" + timeout, observed=phase)


def run_unreachable_finish(ctx, engine):
    """The engine finishes the run after the frozen worker answers."""
    ns = ctx.env.namespace
    cluster = ctx.env.cluster
    with CleanupStack() as cleanup:
        agent = "sys-j467-finish-%s" % engine
        _dedicated_agent(ctx, engine, agent, cleanup)
        fin = _run_on_agent(ctx, engine, "J467-04-finish", "j17_slow",
                            cleanup, agent)
        _observe_unreachable(ctx, cluster, ns, fin, "finish")
        phase = _poll_phase(ctx, fin, "Completed", timeout=240.0)
        ctx.assert_eq("j467.finish.done", phase, "Completed",
                      detail="the slow run did not complete: %r" % phase)
        ctx.observe("job", "worker-finish", "Running", "Completed",
                    key="job/" + fin, observed=phase)


def run_unreachable_lost_and_again(ctx, engine):
    """The purged worker record loses the run; a second freeze makes the
    run unreachable twice."""
    ns = ctx.env.namespace
    cluster = ctx.env.cluster
    with CleanupStack() as cleanup:
        agent = "sys-j467-lost-%s" % engine
        _dedicated_agent(ctx, engine, agent, cleanup)
        lost = _run_on_agent(ctx, engine, "J467-05-lost", "j5_stall",
                             cleanup, agent)
        again = _run_on_agent(ctx, engine, "J467-05-again", "j5_stall",
                              cleanup, agent)
        _observe_unreachable(ctx, cluster, ns, lost, "lost")
        _observe_unreachable(ctx, cluster, ns, again, "again")

        cluster.purge_job_row(lost, ns)
        phase = _poll_phase(ctx, lost, "Failed", timeout=240.0)
        ctx.assert_eq("j467.lost.done", phase, "Failed",
                      detail="the purged run did not fail: %r" % phase)
        ctx.observe("job", "agent-lost", "Running", "Failed",
                    key="job/" + lost, observed=phase)

        _wait_reachable(ctx, cluster, ns, again)
        _observe_unreachable(ctx, cluster, ns, again, "second")


def run_unreachable_stall_abort(ctx, engine):
    """After the frozen worker answers, the silent run stalls and the
    policy aborts it after its retry."""
    ns = ctx.env.namespace
    cluster = ctx.env.cluster
    with CleanupStack() as cleanup:
        agent = "sys-j467-stall-%s" % engine
        _dedicated_agent(ctx, engine, agent, cleanup)
        job = _run_on_agent(ctx, engine, "J467-06", "j5_stall", cleanup,
                            agent, spec=dict(_STALL_SPEC))
        job_obj = cluster.get("job", job, ns) or {}
        stall_pod = _agent_pod(ctx, cluster, ns, agent, "stall")
        cluster.exec_in_pod(stall_pod, ns, ["sh", "-c", "kill -STOP 1"])
        try:
            def _unreachable():
                obj = cluster.get("job", job, ns) or {}
                for c in ((obj.get("status") or {}).get("conditions") or []):
                    if c.get("reason") == "WorkerUnreachable":
                        return obj
                return None
            try:
                poll_until(_unreachable, timeout=240.0, interval=5.0,
                           desc="run %s sees the unreachable worker" % job)
            except TimeoutError:
                ctx.fail("j467.stall.unreachable",
                         "the run never saw the unreachable worker")
                return
            ctx.observe("job", "worker-unreachable", "Running", "Running",
                        key="job/" + job, observed=_phase(ctx, job))
            # Hold the freeze past the stall threshold so the run is
            # silent for longer than the policy allows once it answers.
            time.sleep(35.0)
        finally:
            cluster.exec_in_pod(stall_pod, ns, ["sh", "-c", "kill -CONT 1"])

        last = [""]
        try:
            def _stalled():
                last[0] = _stall_message(ctx, job)
                return last[0] if "stalled (attempt" in last[0] else None
            poll_until(_stalled, timeout=240.0, interval=2.0,
                       desc="run %s stall verdict" % job)
        except TimeoutError:
            ctx.fail("j467.stall.verdict",
                     "the run never showed the stall verdict: %s" % last[0])
            return
        ctx.observe("job", "stall", "Running", "Running",
                    key="job/" + job, observed=_phase(ctx, job))
        ended = cluster.stall_abort(job, ns, attempts=1)
        phase = (ended.get("status") or {}).get("phase") or ""
        ctx.assert_eq("j467.stall.aborted", phase, "Failed",
                      detail="the stalled run was not aborted: %r" % phase)
        ctx.observe("job", "stall-abort", "Running", "Failed",
                    key="job/" + job, observed=phase)


CASES = [
    CaseSpec("J467-01", "the fork and the kill follow the frozen worker",
             "corrections", "the user forks and kills from the unreachable run",
             run=run_unreachable_user_ends),
    CaseSpec("J467-02", "the pause and the stop follow the frozen worker",
             "corrections", "the user pauses and stops after the silence",
             run=run_unreachable_pause_stop),
    CaseSpec("J467-03", "the failure and the timeout follow the silence",
             "corrections", "the engine ends and the timeout need no worker",
             run=run_unreachable_engine_ends),
    CaseSpec("J467-04", "the finish follows the frozen worker",
             "corrections", "the slow run completes after the silence",
             run=run_unreachable_finish),
    CaseSpec("J467-05", "the lost record and the second freeze",
             "corrections", "the purge loses the run, the silence repeats",
             run=run_unreachable_lost_and_again),
    CaseSpec("J467-06", "the stall policy follows the frozen worker",
             "corrections", "the silent run stalls and is aborted",
             run=run_unreachable_stall_abort),
]
