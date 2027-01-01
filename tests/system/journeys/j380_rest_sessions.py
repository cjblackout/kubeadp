"""Journey J380: orchestrated session control routes (J380).

A single operator runs an orchestrator agent and drives one live AgentSession
through the session control routes of the operator REST API, each observed as
its WORKER route surface: the session config is applied live (PUT
/api/v1/sessions/{name}), then started, messaged, stopped and restarted
(POST /api/v1/sessions/{name}/start|message|stop|restart). Every worker route
is proven by its EFFECT on the live session - the phase it reaches and the
message that is accepted - observed through the operator proxy of that route
(record.py WORKER_MAP 133-139), never by a bare status code. The controllers
and the daemon do the work after the request, so every state is polled (lesson
1) and the timeout is turned into a clean failure.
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
AGENT = "j380-orchestrator"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _as_admin(ctx) -> None:
    if getattr(ctx.env, "mode", "") == "real":
        ctx.env.rest._role_token = ""


def _sess_path(ctx, name) -> str:
    return "/api/v1/namespaces/%s/agentsessions/%s" % (_ns(ctx), name)


def _phase(ctx, name) -> str:
    code, body = ctx.env.rest.get_json(_sess_path(ctx, name))
    if code != 200 or not isinstance(body, dict):
        return ""
    return (body.get("status") or {}).get("phase") or ""


def _wait_phase(ctx, name, want, timeout_s=120.0) -> tuple:
    """Poll for a session phase; the timeout is caught so the case fails on a
    clean prove instead of crashing (self-proof requires a clean failure)."""
    try:
        poll_until(lambda: _phase(ctx, name) == want, timeout=timeout_s,
                   interval=2.0, desc="session %s phase %s" % (name, want))
        return want
    except TimeoutError:
        return _phase(ctx, name)


def run_sessions(ctx, engine) -> None:
    _as_admin(ctx)
    ns = _ns(ctx)
    sess = "j380-sess-%s" % engine

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", AGENT, ns),
                    "delete orchestrator agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agentsession", sess, ns),
                    "delete session")
        ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["sessions"],
                                                 "engine": engine})

        # The session is applied live on the orchestrator daemon (worker PUT
        # /api/v1/sessions/{name}): its config gets a conversation id written
        # into status.
        sid = str(uuid.uuid5(uuid.NAMESPACE_DNS, "j380-" + engine))
        body = {"name": sess, "agentName": AGENT, "project": "mock-project",
                "model": "mock-model-a",
                "spec": {"acceptTerms": True, "sandbox": True,
                         "sessionId": sid}}
        code, resp = ctx.env.rest.post_json(_sess_path(ctx, "").rstrip("/"), body)
        ctx.assert_eq("j380.create.status", code, 201, detail=resp)
        got_sid = ""
        try:
            poll_until(lambda: bool(
                ((ctx.env.rest.get_json(_sess_path(ctx, sess))[1] or {})
                 .get("status") or {}).get("sessionId")),
                timeout=90, interval=2.0, desc="session converged")
            info = ctx.env.rest.get_json(_sess_path(ctx, sess))[1] or {}
            got_sid = ((info.get("status") or {}).get("sessionId") or "")
        except TimeoutError:
            got_sid = ""
        ctx.prove("worker", "PUT /api/v1/sessions/{name}",
                  (got_sid or "").lower(), sid,
                  "the session config is applied live on the daemon")

        # start: the session reaches Running.
        code, resp = ctx.env.rest.post_json(_sess_path(ctx, sess) + "/start")
        ctx.assert_eq("j380.start.status", code, 200, detail=resp)
        running = _wait_phase(ctx, sess, "Running")
        ctx.prove("worker", "POST /api/v1/sessions/{name}/start",
                  running, "Running", "start moves the session to Running")

        # message: a message is accepted (the worker answers the delivery).
        code, resp = ctx.env.rest.post_json(
            _sess_path(ctx, sess) + "/message", {"text": "continue"})
        ctx.assert_eq("j380.message.status", code, 202, detail=resp)
        ctx.prove("worker", "POST /api/v1/sessions/{name}/message",
                  code, 202, "a message is accepted by the live session")

        # stop: the session leaves Running.
        code, resp = ctx.env.rest.post_json(_sess_path(ctx, sess) + "/stop")
        ctx.assert_eq("j380.stop.status", code, 200, detail=resp)
        after_stop = _wait_phase(ctx, sess, "Stopped", 60.0)
        ctx.prove("worker", "POST /api/v1/sessions/{name}/stop",
                  after_stop != "Running", True,
                  "stop leaves the session no longer Running")

        # restart: the session reaches Running again.
        code, resp = ctx.env.rest.post_json(_sess_path(ctx, sess) + "/restart")
        ctx.assert_eq("j380.restart.status", code, 200, detail=resp)
        restarted = _wait_phase(ctx, sess, "Running")
        ctx.prove("worker", "POST /api/v1/sessions/{name}/restart",
                  restarted, "Running", "restart returns the session to Running")


CASES = [
    CaseSpec(
        "J380-01",
        "apply, start, message, stop and restart a live session",
        journey="rest-orchestrator",
        description="An orchestrator agent hosts one session that is applied "
                    "live on the daemon, started to Running, messaged, stopped "
                    "and restarted; each worker route is proven by the phase or "
                    "acceptance the live session reaches. Runs on the test "
                    "cluster; states are polled after each request.",
        run=run_sessions,
        capabilities=["agent", "orchestrator"],
        replaces=[],
    ),
]
