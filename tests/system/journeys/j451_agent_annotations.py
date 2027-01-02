"""Journey J451: the kubeadp.io agent annotations as operator workflows.

kubeadp.io/update-now applies an update the controller is holding for running
jobs (UpdatePending/JobsRunning) right now; kubeadp.io/pod-template-hash
changes when the pod template changes; kubeadp.io/last-connection-active is
what a terminal session's heartbeat writes while a user is attached
(internal/server/handlers/agent_terminal_handler.go:158); and an agent whose
worker stops answering goes Degraded (Ready=False/WorkerUnreachable,
internal/controller/agent_state.go:102-115) until the daemon answers again.

Every state is polled after the controller had time to work; annotations are
proven by their effect, never by reading them back.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)
_MODEL_DIR = str(pathlib.Path(__file__).resolve().parents[1] / "model")
if _MODEL_DIR not in sys.path:
    sys.path.insert(0, _MODEL_DIR)

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until
from rows.support import _ws_connect_retry  # noqa: E402

ENGINES = ["opencode"]
_BASE = "kubeadp.io/"
_WAIT = 60.0


def _cond(obj, ctype):
    for c in ((obj.get("status") or {}).get("conditions") or []):
        if c.get("type") == ctype:
            return c
    return {}


def _wait_cond(ctx, kind, name, ns, ctype, status, reason, timeout=_WAIT):
    last = [{}]

    def _check():
        obj = ctx.env.cluster.get(kind, name, ns) or {}
        last[0] = obj
        c = _cond(obj, ctype)
        return obj if (c.get("status") == status and c.get("reason") == reason) else None

    try:
        return poll_until(_check, timeout=timeout, interval=2.0,
                          desc="%s/%s %s=%s/%s" % (kind, name, ctype, status, reason))
    except TimeoutError:
        return last[0]


def _wait_phase(ctx, kind, name, ns, phase, timeout=_WAIT):
    last = [{}]

    def _check():
        obj = ctx.env.cluster.get(kind, name, ns) or {}
        last[0] = obj
        return obj if (obj.get("status") or {}).get("phase") == phase else None

    try:
        return poll_until(_check, timeout=timeout, interval=3.0,
                          desc="%s/%s phase %s" % (kind, name, phase))
    except TimeoutError:
        return last[0]


def _template_hash(ctx, name, ns):
    # agent_controller.go:799,873,971 writes kubeadp.io/pod-template-hash on
    # deployment.metadata.annotations, not spec.template.metadata.annotations.
    dep = ctx.env.cluster.get("deployment", "%s-server" % name, ns) or {}
    return ((dep.get("metadata") or {}).get("annotations") or {}).get(
        _BASE + "pod-template-hash", "")


def run_update_now(ctx, engine):
    """Hold an update behind running jobs, then force it with update-now."""
    ns = ctx.env.namespace
    agent = "sys-mock-agent-%s" % engine

    # Ensure the shared mock agent is present and ready (it may not exist yet
    # when J451-01 runs alone with --only).
    ready = None
    if ctx.env.mode == "real":
        if ctx.env.cluster.get("agent", agent, ns) is None:
            ctx.env.cluster.create_agent(agent, ns, {"engine": engine,
                                                     "workspaceDir": "/workspace"})
        try:
            poll_until(lambda: ((ctx.env.cluster.get("agent", agent, ns) or {})
                                .get("status") or {}).get("ready") is True,
                       timeout=120.0, interval=2.0,
                       desc="shared mock agent %s ready" % agent)
        except TimeoutError:
            ready = False
    if ready is None:
        ready = ((ctx.env.cluster.get("agent", agent, ns) or {}).get("status")
                 or {}).get("ready")
    ctx.assert_eq("j451.agent.ready", ready, True,
                  detail="the shared mock agent never became ready")

    # The holding run keeps a slot busy so the controller holds the update.
    hold = ctx.env.create_job("J451-01", engine, "j5_stall", "scenario:j5_stall",
                              agent="mock-agent", wait_terminal=False)
    hname = (hold.get("metadata") or {}).get("name", "")
    ctx.assert_eq("j451.hold.name", hname != "", True,
                  detail="the runner returned no hold job name")
    try:
        obj = _wait_phase(ctx, "job", hname, ns, "Running", timeout=180.0)
        phase = (obj.get("status") or {}).get("phase", "")
        ctx.assert_eq("j451.hold.running", phase, "Running",
                      detail="the hold job never ran (phase=%r)" % phase)

        # The operator changes the agent; the controller holds it.
        code, _h, raw = ctx.env.rest.request(
            "PATCH", "/api/v1/namespaces/%s/agents/%s" % (ns, agent),
            {"spec": {"maxConcurrentJobs": 3}})
        ctx.assert_eq("j451.spec.patch", code, 200,
                      detail="the agent patch failed: %s" % str(raw)[-200:])
        held = _wait_cond(ctx, "agent", agent, ns, "UpdatePending", "True",
                          "JobsRunning")
        ctx.prove_condition("Agent", "UpdatePending", "True", "JobsRunning",
                            _cond(held, "UpdatePending"),
                            label="j451.update.held")

        before = _template_hash(ctx, agent, ns)
        ctx.assert_eq("j451.hash.set", before != "", True,
                      detail="the deployment carries no pod-template-hash")

        # The operator forces the held update now.
        code, _h, raw = ctx.env.rest.request(
            "POST", "/api/v1/namespaces/%s/agents/%s/update-now" % (ns, agent), {})
        ctx.assert_eq("j451.update-now.code", code, 200,
                      detail="update-now refused: %s" % str(raw)[-200:])

        applied = _wait_cond(ctx, "agent", agent, ns, "UpdatePending", "False",
                             "UpdateApplied", timeout=180.0)
        ctx.prove_condition("Agent", "UpdatePending", "False", "UpdateApplied",
                            _cond(applied, "UpdatePending"),
                            label="j451.update.applied")
        after = _template_hash(ctx, agent, ns)
        ctx.assert_eq("j451.hash.changed", after != before, True,
                      detail="the pod template never changed (before=%s)" % before)
        ctx.prove('kubeadp_io', _BASE + "update-now", after != before, True,
                  label="j451.update-now.effect")
        ctx.prove('kubeadp_io', _BASE + "pod-template-hash", after != before, True,
                  label="j451.pod-template-hash.effect")
        # The controller emits UpdateApplied when the held update rolls out
        # (agent_controller.go:653).
        ev_reasons = []
        try:
            def _ev():
                nonlocal ev_reasons
                ev_reasons = ctx.env.cluster.events_for("agent", agent, ns)
                return "UpdateApplied" in ev_reasons
            poll_until(_ev, timeout=60.0, interval=2.0,
                       desc="UpdateApplied event")
        except TimeoutError:
            ev_reasons = ctx.env.cluster.events_for("agent", agent, ns)
        ctx.prove_in("event", "UpdateApplied", "UpdateApplied", ev_reasons,
                     label="j451.update.applied.event")
    finally:
        if hname:
            ctx.env.cluster.free_job(hname, ns)


def run_connection_heartbeat(ctx, engine):
    """Attach a terminal to a session; the agent records the heartbeat."""
    import ws

    ns = ctx.env.namespace
    proj = "sys-j451-p-%s" % engine
    agent = "sys-j451-a-%s" % engine
    session = "sys-j451-s-%s" % engine
    cluster = ctx.env.cluster

    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cleanup.add(lambda: cluster.delete_project(proj, ns),
                    "delete project " + proj)

        cluster.create_project(proj, ns, {"displayName": "j451 heartbeat"})
        stored_p = ((cluster.get("project", proj, ns) or {}).get("spec") or {})
        ctx.assert_eq("j451.project.stored", stored_p.get("displayName", ""),
                      "j451 heartbeat",
                      detail="the project did not store its displayName")
        cluster.create_agent(agent, ns, {"engine": engine,
                                         "projects": [{"name": proj}],
                                         "workspaceDir": "/workspace"})
        stored_a = ((cluster.get("agent", agent, ns) or {}).get("spec") or {})
        ctx.assert_eq("j451.agent.stored", stored_a.get("engine", ""), engine,
                      detail="the agent did not store its engine")

        last = [{}]

        def _ready():
            obj = cluster.get("agent", agent, ns) or {}
            last[0] = obj
            return obj if (obj.get("status") or {}).get("ready") is True else None

        try:
            poll_until(_ready, timeout=240.0, interval=5.0,
                       desc="j451 agent ready")
        except TimeoutError:
            ctx.fail("j451.agent.ready",
                     "ready=%r" % ((last[0].get("status") or {}).get("ready")))
            return

        base = "/api/v1/namespaces/%s" % ns
        code, raw = ctx.env.rest.post_json(
            "%s/agentsessions" % base,
            {"name": session, "agentName": agent, "project": proj,
             "model": "mock-model-a", "spec": {"acceptTerms": True}})
        ctx.assert_eq("j451.session.create", code, 201,
                      detail="session refused: %s" % str(raw)[-200:])
        cleanup.add(lambda: ctx.env.rest.request(
            "DELETE", "%s/agentsessions/%s" % (base, session)),
            "delete session " + session)

        def _seeded():
            obj = cluster.get("agentsession", session, ns) or {}
            last[0] = obj
            return obj if ((obj.get("status") or {}).get("sessionId") or "") else None

        try:
            poll_until(_seeded, timeout=240.0, interval=5.0,
                       desc="j451 session seeded")
        except TimeoutError:
            ctx.fail("j451.session.seeded",
                     "status=%s" % str((last[0].get("status") or {}))[-200:])
            return
        code, raw = ctx.env.rest.post_json(
            "%s/agentsessions/%s/start" % (base, session), {})
        ctx.assert_eq("j451.session.start", code, 200,
                      detail="start refused: %s" % str(raw)[-200:])

        def _running():
            obj = cluster.get("agentsession", session, ns) or {}
            last[0] = obj
            return obj if (obj.get("status") or {}).get("phase") == "Running" else None

        try:
            poll_until(_running, timeout=180.0, interval=2.0,
                       desc="j451 session running")
        except TimeoutError:
            ctx.fail("j451.session.running",
                     "phase=%r" % ((last[0].get("status") or {}).get("phase")))
            return

        # RunConnectionHeartbeat is started by the Agent terminal handler
        # (agent_terminal_handler.go:158: /agents/{agent}/terminal), not the
        # session terminal route.
        term = "%s/agents/%s/terminal" % (base, agent)
        conn = _ws_connect_retry(lambda: ws.connect(term, base=ctx.env.rest.base,
                                                    token="", timeout_s=10.0))
        try:
            beat = {}
            try:
                def _beat():
                    nonlocal beat
                    obj = cluster.get("agent", agent, ns) or {}
                    beat = ((obj.get("metadata") or {}).get("annotations") or {})
                    return beat.get(_BASE + "last-connection-active", "")
                stamp = poll_until(_beat, timeout=120.0, interval=2.0,
                                   desc="connection heartbeat annotation")
            except TimeoutError:
                stamp = beat.get(_BASE + "last-connection-active", "")
            # RFC3339: 2026-12-30T12:34:56Z
            shape = len(stamp) == 20 and stamp[4] == "-" and stamp[10] == "T" \
                and stamp[19] == "Z"
            ctx.assert_eq("j451.heartbeat.shape", shape, True,
                          detail="last-connection-active=%r" % stamp)
            ctx.prove('kubeadp_io', _BASE + "last-connection-active",
                      shape, True, label="j451.heartbeat.effect")
        finally:
            conn.close()


def run_worker_unreachable(ctx, engine):
    """Stop the daemon from answering; the agent degrades, then recovers."""
    ns = ctx.env.namespace
    proj = "sys-j451-u-%s" % engine
    agent = "sys-j451-u-%s" % engine
    cluster = ctx.env.cluster

    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cleanup.add(lambda: cluster.delete_project(proj, ns),
                    "delete project " + proj)

        cluster.create_project(proj, ns, {"displayName": "j451 unreachable"})
        stored_p = ((cluster.get("project", proj, ns) or {}).get("spec") or {})
        ctx.assert_eq("j451.unreachable.project", stored_p.get("displayName", ""),
                      "j451 unreachable",
                      detail="the project did not store its displayName")
        cluster.create_agent(agent, ns, {"engine": engine,
                                         "projects": [{"name": proj}],
                                         "workspaceDir": "/workspace"})
        stored_a = ((cluster.get("agent", agent, ns) or {}).get("spec") or {})
        ctx.assert_eq("j451.unreachable.engine", stored_a.get("engine", ""),
                      engine,
                      detail="the agent did not store its engine")

        last = [{}]

        def _ready():
            obj = cluster.get("agent", agent, ns) or {}
            last[0] = obj
            return obj if (obj.get("status") or {}).get("ready") is True else None

        try:
            poll_until(_ready, timeout=240.0, interval=5.0,
                       desc="j451 agent ready")
        except TimeoutError:
            ctx.fail("j451.agent.ready",
                     "ready=%r" % ((last[0].get("status") or {}).get("ready")))
            return

        pods = cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent)
        pod = ((pods[0].get("metadata") or {}).get("name", "") if pods else "")
        ctx.assert_eq("j451.pod.found", pod != "", True,
                      detail="no server pod for %s" % agent)

        # Freeze the daemon: the worker stops answering the controller.
        cluster.cut_off(pod, ns)
        try:
            obj = _wait_cond(ctx, "agent", agent, ns, "WorkerReachable", "False",
                             "WorkerUnreachable", timeout=120.0)
            deg = _cond(obj, "WorkerReachable").get("reason")
            ctx.assert_eq("j451.degraded", deg, "WorkerUnreachable",
                          detail="the agent never degraded: %s" % str(deg))
            ctx.observe("agent", "worker-unreachable", "Ready", "Degraded",
                        key=agent,
                        observed="Degraded" if deg == "WorkerUnreachable" else (deg or ""))
        finally:
            cluster.reconnect(pod, ns)

        obj = _wait_cond(ctx, "agent", agent, ns, "Ready", "True", "Ready",
                         timeout=180.0)
        ctx.assert_eq("j451.recovered", _cond(obj, "Ready").get("reason"),
                      "Ready",
                      detail="the agent never recovered: %s"
                             % str(_cond(obj, "Ready"))[-200:])


CASES = [
    CaseSpec("J451-01", "apply a held agent update right now",
             "annotations", "update-now rolls the pod template despite the hold",
             run=run_update_now),
    CaseSpec("J451-02", "a terminal session beats the agent's heart",
             "annotations", "the terminal heartbeat writes last-connection-active",
             run=run_connection_heartbeat),
    CaseSpec("J451-03", "the agent whose worker stops answering",
             "annotations", "a frozen daemon degrades the agent and recovers",
             run=run_worker_unreachable),
]
