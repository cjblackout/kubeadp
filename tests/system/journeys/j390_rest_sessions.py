"""Journey J390: session state transitions (J390).

A single operator drives one live AgentSession through the session state
transitions the orchestrator daemon performs: started to Running, stopped to
Stopped, restarted back to Running, and started again. Each transition is
recorded with ctx.observe next to the assertion that read the new phase back
from the product (framework.observe: observed must equal the state read back),
so the transition AND the pair with the previous transition on the same session
are counted. The controllers and the daemon do the work after the request, so
every state is polled (lesson 1) and a poll timeout becomes a clean failure.
"""
from __future__ import annotations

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
AGENT = "j390-orchestrator"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _as_admin(ctx) -> None:
    if getattr(ctx.env, "mode", "") == "real":
        ctx.env.rest._role_token = ""


def _path(ctx, name) -> str:
    return "/api/v1/namespaces/%s/agentsessions/%s" % (_ns(ctx), name)


def _phase(ctx, name) -> str:
    code, body = ctx.env.rest.get_json(_path(ctx, name))
    if code != 200 or not isinstance(body, dict):
        return ""
    # types.AgentSessionResponse exposes phase at the top level (types.go:32).
    return body.get("phase") or (body.get("status") or {}).get("phase") or ""


def _wait_phase(ctx, name, want, timeout_s=120.0) -> str:
    try:
        poll_until(lambda: _phase(ctx, name) == want, timeout=timeout_s,
                   interval=2.0, desc="session %s phase %s" % (name, want))
        return want
    except TimeoutError:
        return _phase(ctx, name)


def run_transitions(ctx, engine) -> None:
    _as_admin(ctx)
    ns = _ns(ctx)
    sess = "j390-sess-%s" % engine

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", AGENT, ns),
                    "delete orchestrator agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agentsession", sess, ns),
                    "delete session")
        ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["sessions"],
                                                 "engine": engine})

        code, resp = ctx.env.rest.post_json(
            _path(ctx, "").rstrip("/"),
            {"name": sess, "agentName": AGENT, "project": "mock-project",
             "model": "mock-model-a",
             "spec": {"acceptTerms": True, "sandbox": True,
                      "sessionId": str(uuid.uuid5(uuid.NAMESPACE_DNS,
                                                  "j390-" + engine))}})
        ctx.assert_eq("j390.create.status", code, 201, detail=resp)

        # Pending --start--> Running
        code, resp = ctx.env.rest.post_json(_path(ctx, sess) + "/start")
        ctx.assert_eq("j390.start.status", code, 200, detail=resp)
        running = _wait_phase(ctx, sess, "Running")
        ctx.assert_eq("j390.start.phase", running, "Running")
        ctx.observe("session", "start", "Pending", "Running",
                    key=sess, observed=running)

        # Running --stop--> Stopped
        code, resp = ctx.env.rest.post_json(_path(ctx, sess) + "/stop")
        ctx.assert_eq("j390.stop.status", code, 200, detail=resp)
        stopped = _wait_phase(ctx, sess, "Stopped", 60.0)
        ctx.assert_eq("j390.stop.phase", stopped, "Stopped")
        ctx.observe("session", "stop", "Running", "Stopped",
                    key=sess, observed=stopped)

        # Stopped --restart--> Running
        code, resp = ctx.env.rest.post_json(_path(ctx, sess) + "/restart")
        ctx.assert_eq("j390.restart.status", code, 200, detail=resp)
        running2 = _wait_phase(ctx, sess, "Running")
        ctx.assert_eq("j390.restart.phase", running2, "Running")
        ctx.observe("session", "restart", "Stopped", "Running",
                    key=sess, observed=running2)

        # Running --start--> Running (start on an already-running session)
        code, resp = ctx.env.rest.post_json(_path(ctx, sess) + "/start")
        ctx.assert_eq("j390.start2.status", code, 200, detail=resp)
        running3 = _wait_phase(ctx, sess, "Running")
        ctx.assert_eq("j390.start2.phase", running3, "Running")
        ctx.observe("session", "start", "Running", "Running",
                    key=sess, observed=running3)

        # Running --stop--> Stopped once more (closes the case).
        code, resp = ctx.env.rest.post_json(_path(ctx, sess) + "/stop")
        ctx.assert_eq("j390.stop2.status", code, 200, detail=resp)
        stopped2 = _wait_phase(ctx, sess, "Stopped", 60.0)
        ctx.assert_eq("j390.stop2.phase", stopped2, "Stopped")
        ctx.observe("session", "stop", "Running", "Stopped",
                    key=sess, observed=stopped2)


CASES = [
    CaseSpec(
        "J390-01",
        "the session state transitions around start, stop and restart",
        journey="session-transitions",
        description="One orchestrator-hosted session is started, stopped, "
                    "restarted and started again; every transition is observed "
                    "with its phase read back from the product, recording the "
                    "transitions and their pairs. Real cluster; states polled.",
        run=run_transitions,
        capabilities=["agent", "orchestrator"],
        replaces=[],
    ),
]
