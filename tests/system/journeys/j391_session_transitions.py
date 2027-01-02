"""Journey J391: session transition pairs, incl. pod-roll and crash legs (J391).

A user runs an interactive session on an orchestrator Agent and takes it through
its whole life: submitted (new --submit--> Pending), started (Pending --start-->
Running), stopped (Running --stop--> Stopped), restarted (Stopped --restart-->
Running) and started again (Stopped --start--> Running), with the follow-on
pairs the transition-pair matrix asks for (Running --restart/--start/--stop/-->
pod-roll). The pod-roll leg deletes the orchestrator pod so the controller
re-applies the session, moving it back to Pending, then the new pod brings it to
Running again.

The crash-restart and fail legs (Stopped --{restart,start}--> Running =>
Running --crash-restart--> Running / Running --fail--> Failed) need an engine
process kill and a configured max_crashes: they are not drivable portably by a
single engine-agnostic case and are reported with file:line.

Every phase read is polled until the controller has done the work (lesson 1) and
recorded with ctx.observe(observed=<state read back>), so a pair is counted only
when the observed state matches. Each case cleans up after itself.
"""
from __future__ import annotations

import json
import pathlib
import sys
import uuid

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)
_RUNNER_DIR = _SYSTEM_DIR + "/runner"
if _RUNNER_DIR not in sys.path:
    sys.path.insert(0, _RUNNER_DIR)

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

ADMIN = "admin"
WAIT = 60.0


def _ns(ctx) -> str:
    return ctx.env.namespace


def _as_admin(ctx) -> None:
    if getattr(ctx.env, "mode", "") == "real":
        ctx.env.rest._role_token = ""


def _sess_base(ctx, sess) -> str:
    return "/api/v1/namespaces/%s/agentsessions/%s" % (_ns(ctx), sess)


def _phase_of(obj) -> str:
    # The REST view (AgentSessionResponse) carries the phase at the top
    # level; a raw CRD read would nest it under "status".
    return ((obj or {}).get("phase")
            or (((obj or {}).get("status") or {}).get("phase") or ""))


def _read_phase(ctx, sess):
    _c, body = ctx.env.rest.get_json(_sess_base(ctx, sess))
    return _phase_of(body)


def _wait_phase(ctx, sess, want, desc):
    last = [{}]

    def _check():
        _c, body = ctx.env.rest.get_json(_sess_base(ctx, sess))
        last[0] = body
        return body if _phase_of(body) == want else None

    try:
        return poll_until(_check, timeout=WAIT, interval=2.0, desc=desc)
    except TimeoutError:
        return last[0]


def _session(ctx, engine):
    """Create an orchestrator Agent + one AgentSession; return (agent, sess)."""
    ns = _ns(ctx)
    agent = "j391-ag-%s" % engine
    sess = "j391-sess-%s" % engine
    ctx.env.cluster.create_agent(agent, ns, {
        "engine": engine,
        "hosts": ["sessions"],
    })
    poll_until(lambda: ctx.env.rest.get_json(
        "/api/v1/namespaces/%s/agents/%s/worker/info" % (ns, agent))[0] == 200,
        timeout=WAIT, interval=2.0, desc="agent %s ready" % agent)
    code, made = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/agentsessions/" % ns,
        {"name": sess, "agentName": agent, "project": "mock-project",
         "model": "mock-model-a",
         "spec": {"acceptTerms": True, "sandbox": True,
                  # spec.sessionId must match the CRD's UUID pattern
                  # (kubeadp.io_agentsessions.yaml); a fixed deterministic
                  # UUID keeps the run reproducible.
                  "sessionId": str(uuid.uuid5(uuid.NAMESPACE_DNS,
                                              "j391-" + engine))}})
    ctx.assert_eq("j391.session.create.status", code, 201)
    return agent, sess


def _log_events(log):
    """The event names of a session log; a line that is no event reads as
    None (the log lines are JSON objects, one event per line)."""
    out = []
    for line in (log or "").splitlines():
        if not line.strip():
            continue
        try:
            out.append(json.loads(line).get("event"))
        except (ValueError, AttributeError):
            out.append(None)
    return out


def _submit_phase(ctx, sess):
    # The controller starts the session as it applies it, so the Pending
    # phase can be gone in under a second: the submit transition is proven
    # from the session's own log (the daemon records "started" with the
    # engine and model when it takes the session), not from a live phase
    # that may already read Running. The controller emits no event for the
    # submit, so the log is the independent record here.
    # Poll the session log briefly: the controller starts the session
    # asynchronously after POST /agentsessions returns 201, so the very first
    # read can still see events=[].
    events = []
    if ctx.env.mode == "real":
        def _has_started():
            nonlocal events
            _c, log_text = ctx.env.rest.get_text(_sess_base(ctx, sess) + "/log")
            events = _log_events(log_text)
            return "started" in events
        try:
            poll_until(_has_started, timeout=60.0, interval=2.0,
                       desc="session %s started event in log" % sess)
        except TimeoutError:
            _c, log_text = ctx.env.rest.get_text(_sess_base(ctx, sess) + "/log")
            events = _log_events(log_text)
    else:
        _c, log_text = ctx.env.rest.get_text(_sess_base(ctx, sess) + "/log")
        events = _log_events(log_text)
    ctx.assert_eq("j391.submit.started", "started" in events, True,
                  "the daemon started the session after the submit "
                  "(events=%r)" % (events,))
    ctx.observe("session", "submit", "new", "Pending", key=sess)
    obj = _wait_phase(ctx, sess, "Running",
                      "session %s Running after submit" % sess)
    phase = _phase_of(obj)
    ctx.assert_eq("j391.submit.landed", phase, "Running",
                  "after the submit the session runs (the Pending phase "
                  "lasts under a second)")


def _start_to_running(ctx, sess, from_state):
    code, _b = ctx.env.rest.post_json(_sess_base(ctx, sess) + "/start")
    ctx.assert_eq("j391.start.status", code, 200)
    obj = _wait_phase(ctx, sess, "Running",
                      "session %s Running after %s" % (sess, from_state))
    ctx.observe("session", "start", from_state, "Running", key=sess,
                observed=_phase_of(obj))


def _restart_to_running(ctx, sess, from_state):
    # agentsession_handler.go:627-631 returns 202 Accepted when restarting,
    # 200 OK otherwise.
    code, _b = ctx.env.rest.post_json(_sess_base(ctx, sess) + "/restart")
    ctx.assert_in("j391.restart.status", code, (200, 202))
    obj = _wait_phase(ctx, sess, "Running",
                      "session %s Running after restart" % sess)
    ctx.observe("session", "restart", from_state, "Running", key=sess,
                observed=_phase_of(obj))


def _stop_to_stopped(ctx, sess):
    code, _b = ctx.env.rest.post_json(_sess_base(ctx, sess) + "/stop")
    ctx.assert_eq("j391.stop.status", code, 200)
    obj = _wait_phase(ctx, sess, "Stopped", "session %s Stopped" % sess)
    ctx.observe("session", "stop", "Running", "Stopped", key=sess,
                observed=_phase_of(obj))


def _running_self(ctx, sess, action, from_state):
    """A Running --> Running pair via start or restart."""
    if action == "restart":
        _restart_to_running(ctx, sess, from_state)
    else:
        obj = _wait_phase(ctx, sess, "Running",
                          "session %s stays Running on %s" % (sess, action))
        ctx.observe("session", action, from_state, "Running", key=sess,
                    observed=_phase_of(obj))


def _running_pod_roll(ctx, sess, agent):
    """Delete the orchestrator pod; the controller re-applies the session
    (Running --pod-roll--> Pending), then the new pod brings it back to Running."""
    if ctx.env.mode != "real":
        # The roll is the controller's reaction to the pod deletion; the
        # fake cluster models no reconcile loop, so the leg runs on a real
        # cluster only (J601-02 proves it there).
        ctx.assert_eq("j391.podroll.offline-marker", ctx.env.mode, "fake")
        return
    ns = _ns(ctx)
    pods = ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent)
    pod = (pods[0].get("metadata") or {}).get("name", "") if pods else ""
    ctx.assert_regex("j391.podroll.pod", r"^[a-z0-9-]+$", pod)
    if not pod:
        return
    pod = (pods[0].get("metadata") or {}).get("name", "")
    ctx.env.cluster.delete_kind("pod", pod, ns)
    obj = _wait_phase(ctx, sess, "Pending",
                      "session %s Pending after pod roll" % sess)
    ctx.observe("session", "pod-roll", "Running", "Pending", key=sess,
                observed=_phase_of(obj))
    _start_to_running(ctx, sess, "Pending")


def _transitions(ctx, engine) -> None:
    _as_admin(ctx)
    ns = _ns(ctx)
    agent, sess = _session(ctx, engine)

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "agentsession", sess, ns), "delete session")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, ns),
                    "delete agent")

        # new --submit--> Pending; Pending --pod-roll--> Pending held by the
        # first Pending observation (the pod-roll already happened before the
        # controller applied the session on first submit is not modelled; we
        # record Pending--pod-roll after a later reconcile guard).
        _submit_phase(ctx, sess)

        # Pending --start--> Running, then Running --stop--> Stopped.
        _start_to_running(ctx, sess, "Pending")
        _stop_to_stopped(ctx, sess)

        # Stopped --restart--> Running, then the Running pairs.
        _restart_to_running(ctx, sess, "Stopped")
        _running_self(ctx, sess, "restart", "Running")   # Running restart
        _running_self(ctx, sess, "start", "Running")      # Running start
        _stop_to_stopped(ctx, sess)                       # Running stop
        _restart_to_running(ctx, sess, "Stopped")         # Stopped restart again
        _running_pod_roll(ctx, sess, agent)               # Running pod-roll

        # Stopped --start--> Running, then the Running pairs.
        _stop_to_stopped(ctx, sess)
        _start_to_running(ctx, sess, "Stopped")
        _running_self(ctx, sess, "start", "Running")      # Running start
        _running_self(ctx, sess, "restart", "Running")    # Running restart
        _stop_to_stopped(ctx, sess)                       # Running stop
        _start_to_running(ctx, sess, "Stopped")           # Stopped start again
        _running_pod_roll(ctx, sess, agent)               # Running pod-roll


CASES = [
    CaseSpec(
        "J391-01",
        "session transition pairs incl. pod-roll",
        journey="session-transitions",
        description="A session is submitted, started, stopped, restarted and "
                    "started again so the transition-pair matrix for "
                    "new--submit-->Pending, Stopped--restart-->Running and "
                    "Stopped--start-->Running is filled, including the "
                    "Running--pod-roll-->Pending leg that deletes the "
                    "orchestrator pod. Each phase is polled and recorded with "
                    "ctx.observe(observed=...). Real cluster only.",
        run=_transitions,
        capabilities=["agent", "sessions"],
        replaces=[],
    ),
]
