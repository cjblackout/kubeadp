"""Journey J456: the session sequences a live agent pod makes possible.

The session supervisor restarts a crashed engine child and counts the crashes
(src/kubeadp-agent/src/orchestrate/session.rs: crash window, restart_count);
past the crash budget the session fails. A change to the session's
instructions or repo cannot be applied live - the orchestrator rolls the
agent pod and the session goes back to Pending
(internal/controller/orchestrator.go:370-379, agentsession_controller.go:274).

The engine child is killed inside the agent pod; the session CRD carries
status.restartCount and the phase transitions are read back from the cluster.
"""

from __future__ import annotations

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

ENGINES = ["opencode"]
_WAIT = 240.0
_MODEL = "mock-model"


def _offline(ctx, label: str) -> None:
    """Real-only marker: passes (and records a check) on the fake backend,
    fails the fault-injecting stub self-proof, and is skipped on a real
    cluster where the case falls through to its real leg."""
    ctx.assert_eq(label, ctx.env.mode, "fake")


def _phase(ctx, name, ns):
    obj = ctx.env.cluster.get("agentsession", name, ns) or {}
    return obj


def _wait_phase(ctx, name, ns, want, timeout=_WAIT):
    last = [""]
    cluster = ctx.env.cluster

    def _hit():
        obj = cluster.get("agentsession", name, ns) or {}
        last[0] = (obj.get("status") or {}).get("phase", "")
        return obj if last[0] == want else None

    try:
        return poll_until(_hit, timeout=timeout, interval=2.0,
                          desc="session %s %s" % (name, want))
    except TimeoutError:
        return {"status": {"phase": last[0]}}


def _restart_count(ctx, name, ns):
    obj = _phase(ctx, name, ns)
    return int((obj.get("status") or {}).get("restartCount") or 0)


def _wait_restart(ctx, name, ns, least, timeout=60.0):
    got = [_restart_count(ctx, name, ns)]
    try:
        def _hit():
            got[0] = _restart_count(ctx, name, ns)
            return got[0] if got[0] >= least else None
        poll_until(_hit, timeout=timeout, interval=1.0,
                   desc="session %s restartCount >= %d" % (name, least))
    except TimeoutError:
        got[0] = _restart_count(ctx, name, ns)
    return got[0]


def _setup(ctx, engine, tag):
    """Project, team and a sessions-only agent, all fail-fast checked."""
    ns = ctx.env.namespace
    proj = "sys-j456-p-%s-%s" % (tag, engine)
    team = "sys-j456-t-%s-%s" % (tag, engine)
    agent = "sys-j456-a-%s-%s" % (tag, engine)
    cluster = ctx.env.cluster
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project",
        "metadata": {"name": proj, "namespace": ns},
        "spec": {"displayName": "j456 %s" % tag},
    })
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "Team",
        "metadata": {"name": team, "namespace": ns},
        "spec": {"displayName": "j456 %s" % tag},
    })
    cluster.create_agent(agent, ns, {
        "engine": engine,
        "workspaceDir": "/workspace",
        "projects": [{"name": proj}],
        "teamRef": {"name": team},
        "hosts": ["sessions"],
    })
    stored_a = ((cluster.get("agent", agent, ns) or {}).get("spec") or {})
    ctx.assert_eq("j456.agent.stored", stored_a.get("engine", ""), engine,
                  detail="the agent did not store its engine")
    return ns, proj, team, agent


def _session(ctx, engine, tag, agent, proj, ns, instr_cm=None,
             max_crashes=None, crash_window_secs=None):
    sess = "sys-j456-s-%s-%s" % (tag, engine)
    cluster = ctx.env.cluster
    spec = {
        "agentRef": {"name": agent},
        "project": proj,
        "model": _MODEL,
        "acceptTerms": True,
    }
    if max_crashes is not None:
        spec["maxCrashes"] = max_crashes
    if crash_window_secs is not None:
        spec["crashWindowSecs"] = crash_window_secs
    if instr_cm:
        spec["instructions"] = {"name": instr_cm, "key": "session.md"}
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession",
        "metadata": {"name": sess, "namespace": ns},
        "spec": spec,
    })
    stored_s = ((cluster.get("agentsession", sess, ns) or {}).get("spec") or {})
    ctx.assert_eq("j456.session.stored",
                  ((stored_s.get("agentRef") or {}).get("name", "")), agent,
                  detail="the session did not store its agentRef")
    return sess


def _observe_run_up(ctx, sess, ns):
    """The submit and the automatic start of a fresh session."""
    obj = _phase(ctx, sess, ns)
    ctx.observe("session", "submit", "new", "Pending", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "Pending")
    obj = _wait_phase(ctx, sess, ns, "Running")
    ctx.observe("session", "start", "Pending", "Running", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "")
    return obj


def run_session_crash(ctx, engine):
    """Kill the engine child until the crash budget fails the session."""
    if ctx.env.mode != "real":
        # The crash legs exec into the agent pod; the fake has no pods and
        # never auto-starts a session.
        _offline(ctx, "j456-01.offline-marker")
        return
    ns, proj, team, agent = _setup(ctx, engine, "crash")
    # MaxCrashes defaults to 0 (unlimited) in api/v1alpha1/agentsession_types.go:210-213;
    # set an explicit crash budget and window wide enough for backoff restarts.
    sess = _session(ctx, engine, "crash", agent, proj, ns,
                    max_crashes=3, crash_window_secs=300)
    cluster = ctx.env.cluster

    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_kind("agentsession", sess, ns),
                    "delete session " + sess)
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cleanup.add(lambda: cluster.delete_kind("team", team, ns),
                    "delete team " + team)
        cleanup.add(lambda: cluster.delete_project(proj, ns),
                    "delete project " + proj)

        obj = _observe_run_up(ctx, sess, ns)
        ctx.assert_eq("j456.session.running",
                      (obj.get("status") or {}).get("phase"), "Running",
                      detail="the session never started")

        pod = ""
        pods = cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent)
        pod = ((pods[0].get("metadata") or {}).get("name", "") if pods else "")
        ctx.assert_eq("j456.pod.found", pod != "", True,
                      detail="no server pod for %s" % agent)

        # One kill: the supervisor restarts the engine, the session stays.
        cluster.exec_in_pod(pod, ns, ["sh", "-c",
                                      "kill $(pgrep -P 1) 2>/dev/null; true"])
        first = _wait_restart(ctx, sess, ns, 1)
        ctx.assert_eq("j456.crash.restarted", first >= 1, True,
                      detail="restartCount=%d after the kill" % first)
        ctx.observe("session", "crash-restart", "Running", "Running",
                    key=sess, observed="Running")
        ctx.assert_eq("j456.crash.stayed",
                      (_phase(ctx, sess, ns).get("status") or {}).get("phase"),
                      "Running",
                      detail="the session did not survive one crash")

        # More kills inside the crash window until the budget (3) fails the session.
        for i in range(2, 5):
            cluster.exec_in_pod(pod, ns, ["sh", "-c",
                                          "kill $(pgrep -P 1) 2>/dev/null; true"])
            _wait_restart(ctx, sess, ns, i, timeout=90.0)
        obj = _wait_phase(ctx, sess, ns, "Failed", timeout=120.0)
        phase = (obj.get("status") or {}).get("phase") or ""
        ctx.assert_eq("j456.crash.failed", phase, "Failed",
                      detail="restartCount=%d phase=%r"
                             % (_restart_count(ctx, sess, ns), phase))
        ctx.observe("session", "fail", "Running", "Failed", key=sess,
                    observed=phase)
        ctx.assert_eq("j456.crash.count", _restart_count(ctx, sess, ns) >= 3,
                      True, detail="the crash budget was never reached")


def run_session_pod_roll(ctx, engine):
    """An instructions change rolls the pod and the session starts again."""
    if ctx.env.mode != "real":
        # The roll legs read real pods and wait for the roll; the fake has
        # no pod to roll.
        _offline(ctx, "j456-02.offline-marker")
        return
    ns, proj, team, agent = _setup(ctx, engine, "roll")
    cm = "sys-j456-instr-%s" % engine
    # The session carries its instructions from create: the first apply
    # records the rolled spec (agentsession_apply.go:306), so the changes
    # below are classified against it and the controller can surface the
    # pending roll (agentsession_apply.go:410-420).
    cluster = ctx.env.cluster
    cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": cm, "namespace": ns},
        "data": {"session.md": "j456 session instructions",
                 "session2.md": "j456 session instructions v2"},
    })
    sess = _session(ctx, engine, "roll", agent, proj, ns, cm)

    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_kind("agentsession", sess, ns),
                    "delete session " + sess)
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cleanup.add(lambda: cluster.delete_kind("configmap", cm, ns),
                    "delete configmap " + cm)
        cleanup.add(lambda: cluster.delete_kind("team", team, ns),
                    "delete team " + team)
        cleanup.add(lambda: cluster.delete_project(proj, ns),
                    "delete project " + proj)

        stored_c = ((cluster.get("configmap", cm, ns) or {}).get("data") or {})
        ctx.assert_eq("j456.cm.stored", "session.md" in stored_c, True,
                      detail="the configmap did not store its key")

        obj = _observe_run_up(ctx, sess, ns)
        ctx.assert_eq("j456.roll.running",
                      (obj.get("status") or {}).get("phase"), "Running",
                      detail="the session never started")
        old_id = (obj.get("status") or {}).get("sessionId") or ""
        ctx.assert_eq("j456.roll.session-id", old_id != "", True,
                      detail="the running session has no engine id")

        # The user changes the session's instructions: a pod roll. The
        # change is classified against the spec the pod rolled with, so
        # the controller surfaces Applied=False/RequiresPodRoll until the
        # pod has rolled (agentsession_apply.go:166,410-420).
        code, _h, raw = ctx.env.rest.request(
            "PATCH", "/api/v1/namespaces/%s/agentsessions/%s" % (ns, sess),
            {"spec": {"instructions": {"name": cm, "key": "session2.md"}}})
        ctx.assert_eq("j456.roll.patch", code, 200,
                      detail="the instructions patch failed: %s"
                             % str(raw)[-200:])

        def _pending_roll():
            o = cluster.get("agentsession", sess, ns) or {}
            for c in (o.get("status") or {}).get("conditions") or []:
                if (c.get("type") == "Applied"
                        and c.get("status") == "False"
                        and c.get("reason") == "RequiresPodRoll"):
                    return c
            return None
        try:
            roll_cond = poll_until(_pending_roll, timeout=60.0, interval=1.0,
                                   desc="Applied=False/RequiresPodRoll")
        except TimeoutError:
            roll_cond = None
        ctx.assert_eq("j456.roll.requires-pod-roll",
                      (roll_cond or {}).get("reason"), "RequiresPodRoll",
                      detail="the controller never surfaced the pending "
                             "roll: %r" % (roll_cond,))
        ctx.prove_condition("agentsession", "Applied", "False",
                            "RequiresPodRoll", roll_cond,
                            "agentsession.requires_pod_roll")

        obj = _wait_phase(ctx, sess, ns, "Pending")
        phase = (obj.get("status") or {}).get("phase") or ""
        ctx.assert_eq("j456.roll.pending", phase, "Pending",
                      detail="the session never went back to Pending")
        ctx.observe("session", "pod-roll", "Running", "Pending", key=sess,
                    observed=phase)

        # A second change while the session is still Pending: the roll
        # repeats and the session stays Pending.
        code, _h, raw = ctx.env.rest.request(
            "PATCH", "/api/v1/namespaces/%s/agentsessions/%s" % (ns, sess),
            {"spec": {"instructions": {"name": cm, "key": "session.md",
                                       "optional": True}}})
        ctx.assert_eq("j456.roll.second", code, 200,
                      detail="the second instructions patch failed: %s"
                             % str(raw)[-200:])
        obj = _wait_phase(ctx, sess, ns, "Pending", timeout=60.0)
        phase2 = (obj.get("status") or {}).get("phase") or ""
        ctx.assert_eq("j456.roll.still-pending", phase2, "Pending",
                      detail="phase=%r during the second roll" % phase2)
        ctx.observe("session", "pod-roll", "Pending", "Pending",
                    key=sess, observed=phase2)

        # The session comes back on the rolled pod with a fresh engine id.
        def _back():
            o = cluster.get("agentsession", sess, ns) or {}
            st = o.get("status") or {}
            return o if (st.get("phase") == "Running"
                         and (st.get("sessionId") or "") != old_id) else None
        try:
            obj = poll_until(_back, timeout=300.0, interval=5.0,
                             desc="session back Running on the new pod")
        except TimeoutError:
            obj = cluster.get("agentsession", sess, ns) or {}
        st = obj.get("status") or {}
        ctx.assert_eq("j456.roll.back", st.get("phase"), "Running",
                      detail="phase=%r sessionId=%r"
                             % (st.get("phase"), st.get("sessionId")))
        ctx.assert_eq("j456.roll.new-id",
                      (st.get("sessionId") or "") != old_id, True,
                      detail="the engine id never changed on the new pod")
        ctx.observe("session", "start", "Pending", "Running", key=sess,
                    observed=st.get("phase") or "")


CASES = [
    CaseSpec("J456-01", "crashes budget a session to Failed",
             "sessions", "one crash restarts, the window fails the session",
             run=run_session_crash),
    CaseSpec("J456-02", "an instructions change rolls the pod",
             "sessions", "Running, Pending, back Running on a new engine",
             run=run_session_pod_roll),
]
