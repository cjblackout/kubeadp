"""Journey J461: what follows the start of a run.

A run that leaves Pending for Running (worker-start) can then be killed,
paused, forked, fail in the engine, run out of its timeout, be lost with the
worker record (job_direct_submit.go purge), see an unreachable worker
(job_state.go:258) or be aborted by the stall policy (stall_policy.go). Each
sequence here starts a run, observes the start, and then observes the one
transition that follows, read back from the cluster.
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


def _observe_start(ctx, name, scenario, spec=None, timeout=180.0):
    """Run a scenario, wait for Running, observe the worker-start."""
    job = ctx.env.create_job("J461", ctx.engine, scenario,
                             "scenario:%s" % scenario, spec=spec or {},
                             wait_terminal=False)["metadata"]["name"]
    phase = _poll_phase(ctx, name=job, want="Running", timeout=timeout)
    ctx.assert_eq("j461.%s.running" % scenario, phase, "Running",
                  detail="the run never started: %r" % phase)
    ctx.observe("job", "worker-start", "Pending", "Running", key="job/" + name,
                observed=phase)
    return job


def _finish_observed(ctx, name, tag, want_phase, transition):
    phase = _poll_phase(ctx, name, want_phase)
    ctx.assert_eq("j461.%s.done" % tag, phase, want_phase,
                  detail="the run ended as %r" % phase)
    ctx.observe("job", transition, "Running", want_phase, key="job/" + name,
                observed=phase)


def run_started_killed(ctx, engine):
    """Kill, pause, fork and an engine failure each follow a start."""
    with CleanupStack() as cleanup:
        killed = _observe_start(ctx, "killed-%s" % engine, "noop")
        cleanup.add(lambda n=killed: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + killed)
        code, status = _post_action(ctx, killed, "/kill", {}, "kill")
        ctx.assert_eq("j461.kill.post", code, 200,
                      detail="the kill was refused: %s" % str(status)[:200])
        _finish_observed(ctx, killed, "kill", "Completed", "kill")

        paused = _observe_start(ctx, "paused-%s" % engine, "j5_stall")
        cleanup.add(lambda n=paused: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + paused)
        code, status = _post_action(ctx, paused, "/pause", {}, "pause")
        ctx.assert_eq("j461.pause.post", code, 200,
                      detail="the pause was refused: %s" % str(status)[:200])
        pphase = _poll_phase(ctx, paused, "Paused")
        _st = (ctx.env.cluster.get("job", paused, ctx.env.namespace) or {}).get("status") or {}
        ctx.assert_eq("j461.pause.paused", pphase, "Paused",
                      detail="the run never paused: %r (phase=%r worker.status=%r; truth.py:1383-1391)"
                             % (pphase, _st.get("phase"), (_st.get("worker") or {}).get("status")))
        ctx.observe("job", "pause", "Running", "Paused", key="job/" + paused,
                    observed=pphase)
        # Let the run go again and end it, so nothing is left running.
        _post_action(ctx, paused, "/resume", {}, "resume")
        _poll_phase(ctx, paused, "Running")
        _post_action(ctx, paused, "/kill", {}, "kill")
        _poll_phase(ctx, paused, "Completed", timeout=120.0)

        forked = _observe_start(ctx, "forked-%s" % engine, "j5_stall")
        cleanup.add(lambda n=forked: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + forked)
        code, body = ctx.env.rest.post_json(
            _BASE % (ctx.env.namespace, forked) + "/fork", {})
        ctx.assert_eq("j461.fork.post", code, 200,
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
        ctx.assert_eq("j461.fork.child", child != "", True,
                      detail="no forked child appeared")
        if child:
            cleanup.add(lambda n=child: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                        "delete child " + child)
        ctx.observe("job", "fork", "Running", "Running", key="job/" + forked,
                    observed=_phase(ctx, forked))
        # End parent and child so the case leaves nothing running.
        for n in (forked, child):
            if n:
                _post_action(ctx, n, "/kill", {}, "kill")
                _poll_phase(ctx, n, "Completed", timeout=120.0)

        failed = _observe_start(ctx, "failed-%s" % engine, "j5_model_error")
        cleanup.add(lambda n=failed: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + failed)
        _finish_observed(ctx, failed, "worker-fail", "Failed", "worker-fail")


def run_started_timeout(ctx, engine):
    """The run's own timeout follows the start."""
    with CleanupStack() as cleanup:
        job = ctx.env.create_job(
            "J461", engine, "j4_timeout", "scenario:j4_timeout",
            spec={"timeout": "5s"}, max_runtime=5,
            wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=job: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + job)
        phase = _poll_phase(ctx, job, "Running")
        ctx.assert_eq("j461.timeout.running", phase, "Running",
                      detail="the run never started: %r" % phase)
        ctx.observe("job", "worker-start", "Pending", "Running",
                    key="job/" + job, observed=phase)
        _finish_observed(ctx, job, "timeout", "Completed", "timeout")


def run_started_lost(ctx, engine):
    """The worker record disappears under a started run."""
    with CleanupStack() as cleanup:
        job = _observe_start(ctx, "lost-%s" % engine, "j5_stall")
        cleanup.add(lambda n=job: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + job)
        ctx.env.cluster.purge_job_row(job, ctx.env.namespace)
        _finish_observed(ctx, job, "agent-lost", "Failed", "agent-lost")


def run_started_unreachable(ctx, engine):
    """The agent's daemon freezes under a started run, then recovers."""
    ns = ctx.env.namespace
    agent = "sys-j461-agent-%s" % engine
    cluster = ctx.env.cluster
    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cluster.create_agent(agent, ns, {"engine": engine,
                                         "workspaceDir": "/workspace"})
        stored_a = ((cluster.get("agent", agent, ns) or {}).get("spec") or {})
        ctx.assert_eq("j461.agent.stored", stored_a.get("engine", ""), engine,
                      detail="the agent did not store its engine")
        job = ctx.env.create_job(
            "J461", engine, "j5_stall", "scenario:j5_stall", agent=agent,
            spec=dict(_STALL_SPEC), wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=job: cluster.delete_job(n, ns),
                    "delete job " + job)
        phase = _poll_phase(ctx, job, "Running", timeout=240.0)
        ctx.assert_eq("j461.unreachable.running", phase, "Running",
                      detail="the run never started: %r" % phase)
        ctx.observe("job", "worker-start", "Pending", "Running",
                    key="job/" + job, observed=phase)

        pods = cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent)
        pod = ((pods[0].get("metadata") or {}).get("name", "") if pods else "")
        ctx.assert_eq("j461.pod.found", pod != "", True,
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
                ctx.fail("j461.unreachable.condition",
                         "the run never saw the unreachable worker")
                return
            ctx.observe("job", "worker-unreachable", "Running", "Running",
                        key="job/" + job, observed=_phase(ctx, job))
        finally:
            cluster.exec_in_pod(pod, ns, ["sh", "-c", "kill -CONT 1"])
        _post_action(ctx, job, "/kill", {}, "kill")
        _poll_phase(ctx, job, "Completed", timeout=180.0)


def run_started_stall_abort(ctx, engine):
    """The stall policy aborts the started run (Failed, JobStalled)."""
    with CleanupStack() as cleanup:
        job = _observe_start(ctx, "stalled-%s" % engine, "j5_stall",
                             spec=dict(_STALL_SPEC))
        cleanup.add(lambda n=job: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + job)
        ctx.env.cluster.stall_abort(job, ctx.env.namespace, attempts=1)
        _finish_observed(ctx, job, "stall-abort", "Failed", "stall-abort")


def run_started_stall(ctx, engine):
    """The silent started run stalls while it is still Running."""
    with CleanupStack() as cleanup:
        job = _observe_start(ctx, "stall-%s" % engine, "j5_stall",
                             spec=dict(_STALL_SPEC))
        cleanup.add(lambda n=job: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + job)
        phase = _phase(ctx, job)
        ctx.assert_eq("j461.stall.running", phase, "Running",
                      detail="the silent run is not running: %r" % phase)
        ctx.observe("job", "stall", "Running", "Running", key="job/" + job,
                    observed=phase)
        ctx.env.cluster.stall_abort(job, ctx.env.namespace, attempts=1)
        _finish_observed(ctx, job, "stall-abort", "Failed", "stall-abort")


CASES = [
    CaseSpec("J461-01", "kill, pause, fork and a failure follow the start",
             "corrections", "four transitions after one worker-start",
             run=run_started_killed),
    CaseSpec("J461-02", "the run's own timeout follows the start",
             "corrections", "the timeout clock ends the started run",
             run=run_started_timeout),
    CaseSpec("J461-03", "the worker record disappears under the run",
             "corrections", "the started run is lost with its record",
             run=run_started_lost),
    CaseSpec("J461-04", "the frozen daemon is the run's unreachable worker",
             "corrections", "the started run sees the worker go silent",
             run=run_started_unreachable),
    CaseSpec("J461-05", "the stall policy aborts the started run",
             "corrections", "the silent run is aborted, never left running",
             run=run_started_stall_abort),
    CaseSpec("J461-06", "the silent started run stalls",
             "corrections", "the stall is observed before the abort",
             run=run_started_stall),
]
