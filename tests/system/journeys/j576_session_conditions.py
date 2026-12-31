# Copyright Contributors to the kubeadp project
"""J576 - an Agent and its live AgentSession converge to the healthy
condition states of a working deployment.

A user provisions a session-hosting Agent with an orchestrator engine and
creates a session on it. Two of the #61 condition states are guaranteed for a
healthy deployment: the Agent's worker sync is fresh (WorkerSyncStale
False/WorkerSyncFresh, worker_sync.go) because the worker is reachable, and
the session's spec is applied live to the daemon (Applied True/Applied,
agentsession_apply.go). Every check reads the recorded status conditions the
controllers wrote, never what the case posted.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from runner.truth import DEFAULT_MODEL, DEFAULT_PROJECT  # noqa: E402
from lib.wait import poll_until  # noqa: E402

AGENT = "j576-orchestrator"
NAME = ""


def _session(ctx, name):
    return ctx.env.cluster.get("agentsession", name, ctx.env.namespace) or {}


def _agent(ctx):
    return ctx.env.cluster.get("agent", AGENT, ctx.env.namespace) or {}


def _cond(obj, ctype):
    for c in (((obj or {}).get("status") or {}).get("conditions") or []):
        if c.get("type") == ctype:
            return c
    return None


def _wait_cond(ctx, obj_getter, ctype, want_status, want_reason,
               timeout_s=180.0):
    """Poll until a condition carries the wanted status+reason."""
    if getattr(ctx.env, "mode", "") == "stub":
        timeout_s = min(timeout_s, 1.0)
    last = [None]

    def _check():
        c = _cond(obj_getter(), ctype)
        last[0] = c
        if c and c.get("status") == want_status and c.get("reason") == want_reason:
            return c
        return None

    try:
        return poll_until(_check, timeout=timeout_s, interval=2.0,
                          desc="%s=%s/%s" % (ctype, want_status, want_reason))
    except TimeoutError:
        return last[0]


def run_session_conditions(ctx, engine) -> None:
    ns = ctx.env.namespace
    esuf = engine.lower().replace("-", "")
    session = "j576-sess-%s" % esuf
    global NAME
    NAME = session

    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["sessions"],
                                             "engine": engine})

    body = {
        "name": session,
        "agentName": AGENT,
        "project": DEFAULT_PROJECT,
        "model": DEFAULT_MODEL,
        "spec": {"acceptTerms": True, "sandbox": True},
    }
    code, resp = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/agentsessions" % ns, body)
    ctx.assert_eq("j576.create.code", code, 201,
                  detail=(resp or {}).get("detail"))
    ctx.prove("rest", "POST /agentsessions", (resp or {}).get("agentName"),
              AGENT, "j576.echo.agent")

    try:
        # The Agent's worker sync is fresh for a reachable, healthy worker.
        agent_cond = _wait_cond(ctx, _agent, "WorkerSyncStale",
                                "False", "WorkerSyncFresh")
        ctx.prove_condition("agent", "WorkerSyncStale",
                            (agent_cond or {}).get("status"),
                            (agent_cond or {}).get("reason"),
                            agent_cond, "agent.worker_sync_fresh")

        # The session's spec is applied live to the orchestrator daemon.
        sess_cond = _wait_cond(ctx, lambda: _session(ctx, session),
                               "Applied", "True", "Applied")
        ctx.prove_condition("agentsession", "Applied",
                            (sess_cond or {}).get("status"),
                            (sess_cond or {}).get("reason"),
                            sess_cond, "session.applied_true")
    finally:
        try:
            ctx.env.cluster.delete_kind("agentsession", session, ns)
        finally:
            ctx.env.cluster.delete_agent(AGENT, ns)


CASES = [
    CaseSpec(case_id="J576-A",
             title="healthy Agent and live-applied AgentSession conditions",
             journey="J576",
             description="a session-hosting Agent whose worker is reachable "
                         "reports a fresh worker sync (WorkerSyncStale "
                         "False/WorkerSyncFresh) and the session is applied "
                         "live to the orchestrator daemon (Applied "
                         "True/Applied)",
             run=run_session_conditions,
             replaces=["case_agent_worker_sync_fresh",
                       "case_session_applied_true"]),
]
