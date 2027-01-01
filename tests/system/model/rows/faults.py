# Copyright Contributors to the kubeadp project
"""The fault-of-a-part group: kill one part of the product while a witness
runs, and prove that no run is lost, doubled or stuck, that every object
reaches its right state again, that a memory kill reports its cause, and that
two controller copies during an update do not work against each other.

A part is one of 'controller', 'server', 'agent pod', 'repo-sync'. The moment
is the state the witness (a real run on the cluster) is in when the part is
killed: 'idle', 'a run starts' (the Job is admitted but the worker has no
process yet), 'a run works' (the mock holds a tool call), 'a run ends' (the
answer is given, the result is not yet stored), 'an object is deleted'
(the Job's deletionTimestamp is set).

Every case makes the fault for real with world.fault: make() kills the part,
in_effect() asks the cluster whether the kill is there (a pod that is gone or
replaced, a container that restarted, a process that is not running), undo()
runs in every case (also after a failed assertion) and the fault must be over
after it. A line of this area makes no fault unless a kill was really seen.
"""
from __future__ import annotations

import time

import contract as c

# ---- helpers ----------------------------------------------------------------

def _truth():
    import importlib
    return importlib.import_module("runner.truth")


def _ns(ctx):
    return ctx.env.namespace


def _cl(ctx):
    return ctx.env.cluster


def _wait():
    import sys
    from pathlib import Path
    system = str(Path(__file__).resolve().parents[2])
    if system not in sys.path:
        sys.path.insert(0, system)
    from lib import wait
    return wait


def _agent(ctx, engine, runtime=""):
    """A fresh agent for this case (killed pods must come back on their own)."""
    agent = "fault-%s" % int(time.time())
    _cl(ctx).create_agent(agent, _ns(ctx), {"engine": engine,
                                            "hosts": ["jobs", "sessions"]})
    return agent


def _run_witness(ctx, engine, agent, scenario):
    """Create a witness run and return (job, jobname)."""
    job = ctx.env.create_job("fault-wit-%d" % int(time.time()), engine, scenario,
                             "scenario:%s" % scenario, agent=agent,
                             wait_terminal=False)
    return job, job["metadata"]["name"]


def _pod_uid(cl, ns, podname):
    obj = cl.get("pod", podname, ns) or {}
    return (obj.get("metadata") or {}).get("uid") or ""


def _collect_part(cl, ns, part, agent):
    """Locate the (namespace, pod name) of the part to kill.

    'agent pod' and 'repo-sync' live in the case namespace; 'controller' and
    'server' are the operator's Deployments in the release namespace."""
    if part in ("agent pod", "repo-sync"):
        pod, _c = cl.agent_server_pod(agent, ns)
        return ns, pod, ""
    ns_op, dep = cl.controller_ref()
    pod = cl.deployment_pod(ns_op, dep)
    if part == "controller":
        return ns_op, pod, ""
    # 'server': the operator server Deployment (component=server) in the
    # release namespace; agent server pods live in the case namespace.
    for item in cl.list("pod", ns_op):
        if _matches(item, "app.kubernetes.io/component=server"):
            return ns_op, (item.get("metadata") or {}).get("name") or "", ""
    return ns_op, "", ""


def _container_restarts(cl, ns, podname, container):
    obj = cl.get("pod", podname, ns) or {}
    for st in (obj.get("status") or {}).get("containerStatuses", []) or []:
        if st.get("name") == container:
            return (st.get("restartCount") or 0)
    return 0


def _ready_pod(cl, ns, selector):
    """The name of a Ready (non-terminating) pod matching selector, or ''."""
    for item in cl.list("pod", ns):
        if not _matches(item, selector):
            continue
        md = item.get("metadata") or {}
        st = item.get("status") or {}
        if md.get("deletionTimestamp"):
            continue
        if st.get("phase") != "Running":
            continue
        conds = st.get("conditions") or []
        if any((c or {}).get("type") == "Ready"
               and (c or {}).get("status") == "True" for c in conds):
            return md.get("name") or ""
    return ""


def _selectors(part, agent, ns_op):
    if part in ("controller", "server"):
        return "app.kubernetes.io/component=%s" % part
    return ("app.kubernetes.io/component=server,"
            "app.kubernetes.io/instance=%s,kubeadp.io/agent=%s"
            % (agent, agent))


def _part_fault(ctx, part, agent):
    """Returns world.fault(name, make, undo, in_effect) for killing `part`.

    make() deletes the part's pod (or stops the repo-sync process inside the
    agent pod); in_effect() asks the cluster whether the part is NOT ready
    right now (True right after the kill, False again once the controller /
    Deployment has replaced it); undo() waits for a Ready pod again."""
    cl = _cl(ctx)
    ns = _ns(ctx)
    ns_op, _dep = cl.controller_ref()
    selector = _selectors(part, agent, ns_op)
    if part == "agent pod":
        pod, _c = cl.agent_server_pod(agent, ns)
        if not pod:
            ctx.assert_true("fault.part.pod", False,
                            "no ready agent pod to kill (%s/%s)"
                            % (ns, agent))
        pns = ns
    elif part == "repo-sync":
        pod, _c = cl.agent_server_pod(agent, ns)
        pns = ns
    else:
        pns = ns_op
        pod = _ready_pod(cl, ns_op, selector)
        if not pod:
            ctx.assert_true("fault.part.pod", False,
                            "no ready %s pod to kill (%s/%s)"
                            % (part, ns_op, selector))
    started_restarts = _container_restarts(cl, pns, pod, "kubeadp-agent")

    def in_effect():
        if part == "repo-sync":
            # the repo-sync process was killed inside the pod and the
            # container restarted since we started watching it.
            return (_container_restarts(cl, pns, pod, "kubeadp-agent")
                    > started_restarts)
        return not _ready_pod(cl, pns, selector)

    def make():
        if part == "repo-sync":
            cl.exec_in_pod(pod, pns, ["pkill", "-9", "-f", "repo-sync"])
        else:
            cl.delete_pod(pod, pns)

    def undo():
        wait = _wait()
        _wait_undo(ctx, wait,
                   lambda: bool(_ready_pod(cl, pns, selector)), 90.0,
                   "%s pod ready again (%s)" % (part, pns))

    name = "kill-%s" % part.replace(" ", "-")
    return name, make, undo, in_effect


def _force_pick_moment(ctx, job, moment):
    """Return (ready_poll, worker_status_reader, note) so the caller waits for
    the witness to reach `moment`, then kills the part and asserts the
    witness was really in that state when broken.

    Reading the worker status again AFTER the kill (not before) proves the
    state - the moment is made, then broken, then asserted."""
    cl = _cl(ctx)
    ns = _ns(ctx)
    t = _truth()
    name = job["metadata"]["name"]

    def wstat():
        j = cl.get("job", name, ns) or {}
        return (j.get("status") or {}).get("worker") or {}

    def poll_idle():
        return True  # nothing admitted yet - the true 'idle' before a run

    def poll_start():
        st = wstat()
        admitted = st.get("jobId")
        proc = st.get("processId")
        return bool(admitted) and not proc

    def poll_works():
        st = wstat()
        return bool(st.get("processId"))

    def poll_end():
        st = wstat()
        return st.get("status") == "done"

    def poll_deleted():
        j = cl.get("job", name, ns) or {}
        md = j.get("metadata") or {}
        return bool(md.get("deletionTimestamp"))

    polls = {
        "idle": poll_idle,
        "a run starts": poll_start,
        "a run works": poll_works,
        "a run ends": poll_end,
        "an object is deleted": poll_deleted,
    }
    return polls[moment], wstat, t


def _marker_scenario():
    """A scenario that appends one line (pid + count) per real execution, so a
    doubled or lost run shows up as 2 / 0 lines in the worktree file."""
    return ("run:cat >> .fault-marker.txt <<'EOF'\n"
            "$$ $(wc -l < .fault-marker.txt)\n"
            "EOF")


def _count_marker(ctx, job):
    raw = ctx.env.pod_fs(job).read(".fault-marker.txt") or ""
    return len([ln for ln in raw.splitlines() if ln.strip()])


def _cleanup(cl, ns, agent, jobname):
    """Delete the case's job and agent, keeping a failure in the cleanup from
    hiding the case's own verdict (the verdict is already decided)."""
    try:
        cl.delete_job(jobname, ns)
    except Exception:
        pass
    try:
        cl.delete_agent(agent, ns)
    except Exception:
        pass


@c.scenario("fault of a part: after a kill no run is lost, doubled or stuck")
def fault_part_none_lost(w, part, moment, engine="opencode"):
    """Kill `part` at `moment` of a witness run; afterwards the run reaches
    terminal exactly once - not lost (0), doubled (2) or stuck (never)."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    agent = _agent(ctx, engine)
    job, jn = _run_witness(ctx, engine, agent, _marker_scenario())
    wait = _wait()
    try:
        name, make, undo, in_effect = _part_fault(ctx, part, agent)
        poll, wstat, t = _force_pick_moment(ctx, job, moment)
        _wait_or_fail(ctx, wait, poll, 40.0, "witness reached %r" % moment)
        with w.fault(name, make, undo, in_effect):
            pass
        # The moment was really that one: read the worker state after break.
        st = wstat()
        if moment == "idle":
            ctx.assert_true("fault.part.frozen", not st.get("jobId"),
                            "idle moment broke while a run was admitted")
        elif moment == "an object is deleted":
            j = cl.get("job", jn, ns) or {}
            ctx.assert_true(
                "fault.part.frozen", bool((j.get("metadata") or {}).get(
                    "deletionTimestamp")), "deleted moment was not deleting")
        else:
            ctx.assert_eq("fault.part.frozen", st.get("status") or "running",
                          "running", detail="worker=%r" % st)
        # the run still completes exactly once
        _wait_terminal(cl, ctx, jn, ns)
        lines = _count_marker(ctx, job)
        ctx.assert_eq("fault.part.never.lost", lines, 1,
                      "marker lines=%d (lost=0, doubled>=2)" % lines)
        ctx.assert_eq("fault.part.done", t.job_state(cl.get("job", jn, ns)),
                      "Completed", detail="after kill")
    finally:
        _cleanup(cl, ns, agent, jn)


def _wait_or_fail(ctx, wait, poll, timeout, desc):
    """Wait for the witness to reach a moment; a timeout is a failed
    assertion (a case error) so the self-proof stub verdict is a 'fail', not
    an uncaught crash ('error')."""
    try:
        wait.poll_until(poll, timeout=timeout, interval=2.0, desc=desc)
    except Exception as e:
        ctx.assert_true("fault.part.moment", False,
                        "the witness never reached %r (%s: %s)"
                        % (desc, type(e).__name__, e))


def _wait_undo(ctx, wait, poll, timeout, desc):
    """Wait for the fault to be undone; a timeout is a recorded failure so the
    self-proof stub verdict is a 'fail', not an uncaught crash ('error')."""
    try:
        wait.poll_until(poll, timeout=timeout, interval=2.0, desc=desc)
    except Exception as e:
        ctx.assert_true("fault.part.undo", False,
                        "the fault is still there (%s: %s)" % (desc, e))


def _wait_terminal(cl, ctx, name, ns):
    t = _truth()
    wait = _wait()
    def done():
        st = t.job_state(cl.get("job", name, ns) or {})
        return st in ("Completed", "Failed")
    _wait_or_fail(ctx, wait, done, 90.0, "job %s terminal" % name)
    st = t.job_state(cl.get("job", name, ns) or {})
    ctx.assert_true("fault.part.terminal", st in ("Completed", "Failed"),
                    "job %s ended in %r, not terminal" % (name, st))
    return True


def _agent_ready(cl, ns, agent):
    obj = cl.get("agent", agent, ns) or {}
    return bool(((obj.get("status") or {}).get("ready")))


@c.scenario("fault of a part: after a kill every object reaches its right "
            "state again")
def fault_part_back_to_state(w, part, moment, engine="opencode"):
    """Kill `part` at `moment`; afterwards the Agent and its run return to
    their right states: the Agent is Ready again and the run still ends."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    agent = _agent(ctx, engine)
    job, jn = _run_witness(ctx, engine, agent, _marker_scenario())
    wait = _wait()
    try:
        name, make, undo, in_effect = _part_fault(ctx, part, agent)
        poll, wstat, t = _force_pick_moment(ctx, job, moment)
        _wait_or_fail(ctx, wait, poll, 40.0, "witness reached %r" % moment)
        with w.fault(name, make, undo, in_effect):
            pass
        ctx.assert_true("fault.part.agent_ready", _agent_ready(cl, ns, agent),
                        "the Agent did not come back Ready after the kill")
        _wait_terminal(cl, ctx, jn, ns)
        ctx.assert_eq("fault.part.state", t.job_state(cl.get("job", jn, ns)),
                      "Completed", detail="after kill, agent back")
    finally:
        _cleanup(cl, ns, agent, jn)


@c.scenario("fault of a part: after a kill for memory the cause is reported")
def fault_part_memory_cause(w, part, moment, engine="opencode"):
    """A run is killed because its process runs out of memory (the container
    dies with OOMKilled); the agent reports the cause. in_effect asks the
    cluster: the agent pod's container lastState.terminated.reason is
    OOMKilled and its restart count grew."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    agent = _agent(ctx, engine)
    # a small memory limit so a filling run genuinely dies of OOM.
    cl.apply({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
        "metadata": {"name": agent, "namespace": ns},
        "spec": {
            "engine": engine, "hosts": ["jobs", "sessions"],
            "podSpec": {"resources": {
                "limits": {"memory": "96Mi"}, "requests": {"memory": "64Mi"}}},
        },
    })
    job, jn = _run_witness(
        ctx, engine, agent,
        "run:dd if=/dev/zero of=/dev/shm/fill bs=1M count=4096 2>/dev/null")
    wait = _wait()
    try:
        pod, _c = cl.agent_server_pod(agent, ns)

        def in_effect():
            p = _ready_pod(cl, ns, _selectors("agent pod", agent, ns))
            obj = cl.get("pod", p, ns) if p else {}
            st = (obj.get("status") or {})
            for cst in (st.get("containerStatuses") or []):
                last = (cst.get("lastState") or {}).get("terminated") or {}
                if last.get("reason") == "OOMKilled":
                    return True
            return False

        def make():
            cl.exec_in_pod(pod, ns, ["sh", "-c",
                                     "cat /dev/zero > /dev/shm/fill2 2>/dev/null"])

        def undo():
            _wait_undo(ctx, wait, lambda: bool(_ready_pod(
                cl, ns, _selectors("agent pod", agent, ns))), 90.0,
                "agent back after OOM")

        with w.fault("kill-memory", make, undo, in_effect):
            pass
        p = _ready_pod(cl, ns, _selectors("agent pod", agent, ns))
        obj = cl.get("pod", p, ns) if p else {}
        st = (obj.get("status") or {})
        reported = []
        for cst in (st.get("containerStatuses") or []):
            last = (cst.get("lastState") or {}).get("terminated") or {}
            if last.get("reason"):
                reported.append("%s restarts=%s" % (last.get("reason"),
                                                    cst.get("restartCount")))
        ctx.assert_true("fault.part.oom", "OOMKilled" in " || ".join(reported),
                        "agent pod lastState never OOMKilled (%s)"
                        % "; ".join(reported))
    finally:
        _cleanup(cl, ns, agent, jn)


@c.scenario("fault of a part: two copies during an update do not work against "
            "each other")
def fault_part_two_copies(w, part, moment, engine="opencode"):
    """During a controller update two copies may be briefly alive; they must
    not work against each other: while the old leader is killed at `moment`,
    the run is still picked up exactly once by the surviving/new controller and
    reaches terminal exactly once."""
    ctx = w.ctx
    cl = _cl(ctx)
    ns = _ns(ctx)
    agent = _agent(ctx, engine)
    job, jn = _run_witness(ctx, engine, agent, _marker_scenario())
    wait = _wait()
    try:
        ns_op, dep = cl.controller_ref()
        before = _pod_uid(cl, ns_op, cl.deployment_pod(ns_op, dep))
        poll, wstat, t = _force_pick_moment(ctx, job, moment)
        _wait_or_fail(ctx, wait, poll, 40.0, "witness reached %r" % moment)
        selector = "app.kubernetes.io/component=controller"

        def in_effect():
            return _pod_uid(cl, ns_op, _ready_pod(cl, ns_op, selector)) != before

        def make():
            cl.restart_controller()

        def undo():
            _wait_undo(ctx, wait, lambda: bool(_ready_pod(cl, ns_op, selector)),
                       90.0, "controller ready after update")

        with w.fault("kill-controller-update", make, undo, in_effect):
            pass
        _wait_terminal(cl, ctx, jn, ns)
        lines = _count_marker(ctx, job)
        ctx.assert_eq("fault.part.two_copies.never.doubled", lines, 1,
                      "run ran %d times during the controller update" % lines)
    finally:
        _cleanup(cl, ns, agent, jn)
