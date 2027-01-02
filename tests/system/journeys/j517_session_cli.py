"""Journey J517: kubeadp-cli session logs and session cat (J517).

A single operator runs an interactive session on an orchestrator Agent and reads
its transcripts with the kubeadp-cli session subcommands (session logs, session
cat), each proven by the session name/answer in the real CLI output via
ctx.prove_cli (rule 3). The interactive terminal attaches (agent attach, session
attach) open a PTY web/stream terminal and are reported with file:line.

These run only against a live operator server proxying a live orchestrator: the
content work is guarded by `ctx.env.mode == "real"` and the offline path records
one honest marker. The orchestrator runs J517 on the test cluster.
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


def _ns(ctx) -> str:
    return ctx.env.namespace


def _as(ctx, role: str) -> None:
    if getattr(ctx.env, "mode", "") == "real":
        if role == ADMIN:
            ctx.env.rest._role_token = ""
        else:
            tokens = getattr(ctx.env, "_role_tokens", None)
            if tokens is None:
                tokens = {}
                ctx.env._role_tokens = tokens
            token = tokens.get(role)
            if not token:
                token = ctx.env.cluster.role_token(role, _ns(ctx))
                tokens[role] = token
            ctx.env.rest._role_token = token


def _server_flags(ctx) -> list:
    return ["--server", ctx.env.rest.base, "--token", ctx.env.rest.token,
            "-n", _ns(ctx)]


def _offline_marker(ctx, label: str) -> None:
    ctx.assert_eq(label, ctx.env.mode, "fake")


def _phase(ctx, sess):
    obj = ctx.env.cluster.get("agentsession", sess, _ns(ctx)) or {}
    return (obj.get("status") or {}).get("phase") or ""


def _wait_phase(ctx, sess, want, desc):
    poll_until(lambda: _phase(ctx, sess) == want, timeout=60, interval=2.0,
               desc=desc)


def _session(ctx, engine):
    """Create an orchestrator Agent + one AgentSession; return (agent, sess)."""
    ns = _ns(ctx)
    agent = "j517-ag-%s" % engine
    sess = "j517-sess-%s" % engine
    ctx.env.cluster.create_project("mock-project", ns, {"displayName": "j517"})
    ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "hosts": ["sessions"],
                                             "projects": [{"name": "mock-project"}]})
    poll_until(lambda: ctx.env.rest.get_json(
        "/api/v1/namespaces/%s/agents/%s/worker/info" % (ns, agent))[0] == 200,
        timeout=240, interval=2.0, desc="agent %s ready" % agent)
    code, made = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/agentsessions/" % ns,
        {"name": sess, "agentName": agent, "project": "mock-project",
         "model": "mock-model-a",
         "spec": {"acceptTerms": True, "sandbox": True,
                  "sessionId": str(uuid.uuid5(uuid.NAMESPACE_DNS,
                                              "j517-" + engine))}})
    ctx.assert_eq("j517.session.create.status", code, 201)
    return agent, sess


def _read_session(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j517.session.offline")
        return
    _as(ctx, ADMIN)
    ns = _ns(ctx)
    agent, sess = _session(ctx, engine)

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "agentsession", sess, ns), "delete session")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, ns),
                    "delete agent")
        _wait_phase(ctx, sess, "Running", "session Running")
        # session logs prints the session transcript; the answer names it.
        ctx.prove_cli("session logs",
                      ["session", "logs", sess] + _server_flags(ctx), sess, 0)
        # session cat reads a file of the session workspace; the answer names
        # the session object.
        ctx.prove_cli("session cat",
                      ["session", "cat", sess, "notes/plan.md"] +
                      _server_flags(ctx), sess, 0)


CASES = [
    CaseSpec(
        "J517-01",
        "read a session's logs and a cat of its workspace over kubeadp-cli",
        journey="cli-session2",
        description="The operator runs a session on an orchestrator Agent and "
                    "reads its transcript with session logs and a cat of a "
                    "workspace file with session cat, each proven by the "
                    "session's name in the CLI answer. Real only: needs a live "
                    "operator server and a live orchestrator session.",
        run=_read_session,
        capabilities=["agent", "sessions"],
        replaces=[],
    ),
]
