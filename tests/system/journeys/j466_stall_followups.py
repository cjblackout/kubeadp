"""Journey J466: what follows a stalled run.

The stall policy flags a run whose process is alive without recent
activity (job_state.go decideStalledJobState): the run stays Running
with the JobStalled verdict and status.stall.message names the attempt.
From that state the user forks, kills, pauses, stops and retries the
run, the engine ends it (finish, failure, timeout), a second stall
episode follows the policy's retry, the policy aborts the run after its
last retry, and a frozen agent daemon makes the stalled run
unreachable. Each sequence observes both of its transitions on the same
run, read back from the cluster.
"""

from __future__ import annotations

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until
from truth import job_state

ENGINES = ["opencode"]
_BASE = "/api/v1/namespaces/%s/jobs/%s"
# Long backoff: the policy waits instead of retrying while the user acts.
_HOLD_SPEC = {"stallPolicy": {"enabled": True, "maxRetries": 1,
                              "threshold": "20s", "backoff": "600s"}}
# Short threshold: the engine ends the run inside the stall window.
_END_SPEC = {"stallPolicy": {"enabled": True, "maxRetries": 1,
                             "threshold": "5s", "backoff": "600s"}}
# Two retries so the second stall emits "stalled again", then abort.
_DBL_SPEC = {"stallPolicy": {"enabled": True, "maxRetries": 2,
                             "threshold": "15s", "backoff": "10s"}}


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


def _stall_message(ctx, name):
    obj = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
    return ((obj.get("status") or {}).get("stall") or {}).get("message") or ""


def _observe_stalled(ctx, name, tag, again=False, timeout=240.0):
    """Wait for the stall verdict and observe it (the run stays Running)."""
    want = "stalled again" if again else "stalled (attempt"
    last = [""]
    try:
        def _hit():
            last[0] = _stall_message(ctx, name)
            return last[0] if want in last[0] else None
        poll_until(_hit, timeout=timeout, interval=2.0,
                   desc="job %s stall verdict" % name)
    except TimeoutError:
        ctx.fail("j466.%s.stall" % tag,
                 "the run never showed the stall verdict (%r): %s"
                 % (want, last[0]))
        return
    ctx.observe("job", "stall", "Running", "Running", key="job/" + name,
                observed=_phase(ctx, name))


def _stalled_run(ctx, engine, case_id, scenario, cleanup, spec,
                 agent="mock-agent", timeout=300.0):
    """Start a run that will stall and wait for it to be Running."""
    job = ctx.env.create_job(case_id, engine, scenario, "scenario:%s" % scenario,
                             agent=agent, spec=spec,
                             wait_terminal=False)["metadata"]["name"]
    cleanup.add(lambda n=job: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                "delete job " + job)
    phase = _poll_phase(ctx, job, "Running", timeout=timeout)
    ctx.assert_eq("j466.%s.running" % scenario, phase, "Running",
                  detail="the run never started: %r" % phase)
    return job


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
    """Retry a finished run and observe it land back in Queued."""
    code, body = ctx.env.rest.post_json(
        _BASE % (ctx.env.namespace, name) + "/retry",
        {"prompt": "scenario:%s j466 retry of %s" % (scenario, name)})
    ctx.assert_eq("j466.%s.retry.post" % tag, code, 200,
                  detail="the retry was refused: %s" % str(body)[:200])
    ctx.prove("rest", "POST " + _BASE % (ctx.env.namespace, name) + "/retry",
              (body or {}).get("status"), "retried",
              label="j466.%s.retry.rest" % tag)
    phase = _poll_phase(ctx, name, "Queued", timeout=120.0)
    ctx.assert_eq("j466.%s.queued" % tag, phase, "Queued",
                  detail="the retried run never queued: %r" % phase)
    ctx.observe("job", "retry", from_state, "Queued", key="job/" + name,
                observed=phase)


def _finish_observed(ctx, name, tag, want_phase, transition):
    phase = _poll_phase(ctx, name, want_phase)
    ctx.assert_eq("j466.%s.done" % tag, phase, want_phase,
                  detail="the run ended as %r" % phase)
    ctx.observe("job", transition, "Running", want_phase, key="job/" + name,
                observed=phase)


def _fork_observed(ctx, name, tag, known=()):
    """Fork the stalled run, observe the fork, return the new child."""
    code, body = ctx.env.rest.post_json(
        _BASE % (ctx.env.namespace, name) + "/fork", {})
    ctx.assert_eq("j466.%s.fork.post" % tag, code, 200,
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
    ctx.assert_eq("j466.%s.fork.child" % tag, child != "", True,
                  detail="no forked child appeared")
    ctx.observe("job", "fork", "Running", "Running", key="job/" + name,
                observed=_phase(ctx, name))
    return child


def run_stalled_user_ends(ctx, engine):
    """The user forks, kills and stops the stalled run; the stop retries."""
    ns = ctx.env.namespace
    cluster = ctx.env.cluster
    with CleanupStack() as cleanup:
        forked = _stalled_run(ctx, engine, "J466-01-fork", "j5_stall",
                              cleanup, _HOLD_SPEC)
        _observe_stalled(ctx, forked, "fork")
        child = _fork_observed(ctx, forked, "fork")
        cleanup.add(lambda n=child: cluster.delete_job(n, ns),
                    "delete fork child " + child)

        killed = _stalled_run(ctx, engine, "J466-01-kill", "j5_stall",
                              cleanup, _HOLD_SPEC)
        _observe_stalled(ctx, killed, "kill")
        _post_action(ctx, killed, "/kill", {}, "kill")
        phase = _poll_phase(ctx, killed, "Completed", timeout=120.0)
        ctx.assert_eq("j466.kill.done", phase, "Completed",
                      detail="the killed run did not complete: %r" % phase)
        ctx.observe("job", "kill", "Running", "Completed",
                    key="job/" + killed, observed=phase)

        stopped = _stalled_run(ctx, engine, "J466-01-stop", "j5_stall",
                               cleanup, _HOLD_SPEC)
        _observe_stalled(ctx, stopped, "stop")
        _post_action(ctx, stopped, "/stop", {}, "stop")
        phase = _poll_phase(ctx, stopped, "Completed", timeout=120.0)
        ctx.assert_eq("j466.stop.done", phase, "Completed",
                      detail="the stopped run did not complete: %r" % phase)
        ctx.observe("job", "stop", "Running", "Completed",
                    key="job/" + stopped, observed=phase)
        # Retrying a stopped Job is intentionally refused with 409
        # ("cancelled: the Job is stopped", internal/controller/job_actions.go:197).
        rc, rbody = ctx.env.rest.post_json(
            _BASE % (ctx.env.namespace, stopped) + "/retry",
            {"prompt": "scenario:noop j466 retry of stopped %s" % stopped})
        ctx.assert_eq("j466.stop.retry.post", rc, 409,
                      detail="expected stopped-job retry refusal: %s" % str(rbody)[:200])
        ctx.assert_in("j466.stop.retry.msg", "cancelled: the Job is stopped",
                      str((rbody or {}).get("message") or ""))


def run_stalled_pause_unreachable(ctx, engine):
    """The user pauses the stalled run; the frozen daemon is unreachable."""
    ns = ctx.env.namespace
    cluster = ctx.env.cluster
    with CleanupStack() as cleanup:
        paused = _stalled_run(ctx, engine, "J466-02-pause", "j5_stall",
                              cleanup, _HOLD_SPEC)
        _observe_stalled(ctx, paused, "pause")
        _post_action(ctx, paused, "/pause", {}, "pause")
        phase = _poll_phase(ctx, paused, "Paused", timeout=120.0)
        ctx.assert_eq("j466.pause.paused", phase, "Paused",
                      detail="the paused run is not Paused: %r" % phase)
        ctx.observe("job", "pause", "Running", "Paused",
                    key="job/" + paused, observed=phase)
        _post_action(ctx, paused, "/resume", {}, "resume")

        agent = "sys-j466-unreach-%s" % engine
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cluster.create_agent(agent, ns, {"engine": engine,
                                         "workspaceDir": "/workspace"})
        lost = _stalled_run(ctx, engine, "J466-02-unreach", "j5_stall",
                            cleanup, _HOLD_SPEC, agent=agent, timeout=300.0)
        _observe_stalled(ctx, lost, "unreach")
        pods = cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent)
        pod = ((pods[0].get("metadata") or {}).get("name", "") if pods else "")
        ctx.assert_eq("j466.unreach.pod", pod != "", True,
                      detail="no server pod for %s" % agent)
        cluster.exec_in_pod(pod, ns, ["sh", "-c", "kill -STOP 1"])
        try:
            def _unreachable():
                obj = cluster.get("job", lost, ns) or {}
                for c in ((obj.get("status") or {}).get("conditions") or []):
                    if c.get("reason") == "WorkerUnreachable":
                        return obj
                return None
            try:
                poll_until(_unreachable, timeout=240.0, interval=5.0,
                           desc="stalled run sees the unreachable worker")
            except TimeoutError:
                ctx.fail("j466.unreach.condition",
                         "the stalled run never saw the unreachable worker")
                return
            ctx.observe("job", "worker-unreachable", "Running", "Running",
                        key="job/" + lost, observed=_phase(ctx, lost))
        finally:
            cluster.exec_in_pod(pod, ns, ["sh", "-c", "kill -CONT 1"])


def run_stalled_engine_ends(ctx, engine):
    """The engine finishes, fails and times the stalled run out; each end
    goes back to the queue when the user retries it."""
    with CleanupStack() as cleanup:
        spec = dict(_END_SPEC)
        spec["timeout"] = "20s"
        fin = ctx.env.create_job(
            "J466-03-finish", engine, "j17_slow", "scenario:j17_slow",
            spec=dict(_END_SPEC), wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=fin: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + fin)
        _observe_stalled(ctx, fin, "finish")
        _finish_observed(ctx, fin, "finish", "Completed", "worker-finish")
        _retry_queued(ctx, fin, "Completed", "finish")

        fail = ctx.env.create_job(
            "J466-03-fail", engine, "j461_slow_fail", "scenario:j461_slow_fail",
            spec=dict(_END_SPEC), wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=fail: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + fail)
        _observe_stalled(ctx, fail, "fail")
        _finish_observed(ctx, fail, "fail", "Failed", "worker-fail")
        _retry_queued(ctx, fail, "Failed", "fail")

        tout = ctx.env.create_job(
            "J466-03-timeout", engine, "j4_timeout", "scenario:j4_timeout",
            spec=spec, wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda n=tout: ctx.env.cluster.delete_job(n, ctx.env.namespace),
                    "delete job " + tout)
        _observe_stalled(ctx, tout, "timeout")
        _finish_observed(ctx, tout, "timeout", "Completed", "timeout")
        _retry_queued(ctx, tout, "Completed", "timeout")


def run_stalled_twice(ctx, engine):
    """The retried run stalls again and the policy aborts it; the aborted
    run goes back to the queue when the user retries it."""
    ns = ctx.env.namespace
    with CleanupStack() as cleanup:
        job = _stalled_run(ctx, engine, "J466-04", "j5_stall", cleanup,
                           _DBL_SPEC)
        _observe_stalled(ctx, job, "first")
        _observe_stalled(ctx, job, "second", again=True, timeout=300.0)
        ended = ctx.env.cluster.stall_abort(job, ns, attempts=1)
        phase = (ended.get("status") or {}).get("phase") or ""
        ctx.assert_eq("j466.aborted", phase, "Failed",
                      detail="the stalled run was not aborted: %r" % phase)
        ctx.observe("job", "stall-abort", "Running", "Failed",
                    key="job/" + job, observed=phase)
        _retry_queued(ctx, job, "Failed", "abort")


CASES = [
    CaseSpec("J466-01", "the user ends the stalled run",
             "corrections", "fork, kill and stop follow the stall verdict",
             run=run_stalled_user_ends),
    CaseSpec("J466-02", "the stalled run is paused and cut off",
             "corrections", "pause and the unreachable worker after the stall",
             run=run_stalled_pause_unreachable),
    CaseSpec("J466-03", "the engine ends the stalled run",
             "corrections", "finish, failure and timeout inside the stall window",
             run=run_stalled_engine_ends),
    CaseSpec("J466-04", "the stalled run stalls again and is aborted",
             "corrections", "the second stall episode, the abort, the retry",
             run=run_stalled_twice),
]
