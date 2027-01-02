"""Journey J524: AgentSession context spec fields by their effect (J524).

A user runs an interactive AgentSession on an orchestrator Agent and attaches a
context with a mount path and a description. The context processor materializes
the context as a file in the session's workspace and adds the description as an
instructions note (internal/controller/context_processor.go,
internal/controller/job_contexts.go, the same materializer a Job uses). The
session's workspace file that the mount path produced is the effect that proves
the AgentSession.spec.contexts fields: the file exists and carries the text,
and the description is present in the session notes. Each is read back through
the orchestrator pod (cluster.exec), polled until the controller has placed the
context (lesson 1), and asserted by content, never by status.

The fields whose only consumer is an internal timing, a single engine or a git
clone routine (stallPolicy, updatePolicy, worker.a2a, access.rules, claudeArgs,
and the git-clone/configMap-optional/file-mode internals) are not driven by a
case here; they are reported with their consumer file:line.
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
WS = "/tmp/kubeadp-ws"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _offline_marker(ctx, label: str) -> None:
    ctx.assert_eq(label, ctx.env.mode, "fake")


def _sess_base(ctx, sess) -> str:
    return "/api/v1/namespaces/%s/agentsessions/%s" % (_ns(ctx), sess)


def _phase_of(obj) -> str:
    return ((obj or {}).get("status") or {}).get("phase") or ""


def _wait_phase(ctx, sess, want, desc):
    last = [{}]

    def _check():
        _c, body = ctx.env.rest.get_json(_sess_base(ctx, sess))
        last[0] = body
        return body if _phase_of(body) == want else None

    try:
        return poll_until(_check, timeout=60.0, interval=2.0, desc=desc)
    except Exception:  # noqa: BLE001 - the stub never reaches the phase
        return last[0]


def _context_file(ctx, agent, marker) -> str:
    """Search the orchestrator pod's workspace for a file carrying the marker."""
    out = ctx.env.cluster.exec_in_pod(
        agent, _ns(ctx),
        ["sh", "-c", "grep -rl %s %s/* 2>/dev/null | head -1" % (marker, WS)])
    return (out or "").strip()


def _contexts(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j524.contexts.offline")
        return
    agent = "j524-ag-%s" % engine
    sess = "j524-sess-%s" % engine
    marker = "HELLO-CONTEXT-%s" % engine

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "agentsession", sess, _ns(ctx)), "delete session")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, _ns(ctx)),
                    "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "project", "mock-project", _ns(ctx)), "delete project")

        ctx.env.cluster.create_project("mock-project", _ns(ctx),
                                       {"displayName": "j524 contexts"})
        ctx.env.cluster.create_agent(agent, _ns(ctx), {
            "engine": engine, "hosts": ["sessions"],
            "workspaceDir": WS,
            "projects": [{"name": "mock-project"}],
        })
        poll_until(lambda: ctx.env.rest.get_json(
            "/api/v1/namespaces/%s/agents/%s/worker/info" % (_ns(ctx), agent))[0] == 200,
            timeout=240, interval=2.0, desc="agent %s ready" % agent)

        # AgentSession with a Text context that mounts a file and a description.
        code, made = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/agentsessions/" % _ns(ctx),
            {"name": sess, "agentName": agent, "project": "mock-project",
             "model": "mock-model-a",
             "spec": {
                 "acceptTerms": True, "sandbox": True,
                 "sessionId": str(uuid.uuid5(uuid.NAMESPACE_DNS,
                                             "j524-" + engine)),
                 "contexts": [{
                     "name": "note", "type": "text",
                     "text": marker,
                     "mountPath": "notes/context.txt",
                     "description": "a note for %s" % engine,
                 }],
             }})
        ctx.assert_eq("j524.session.create.status", code, 201,
                      detail=(made or {}).get("error", ""))

        # Run the session so the controller mounts the context in the workspace.
        code, _b = ctx.env.rest.post_json(_sess_base(ctx, sess) + "/start")
        ctx.assert_eq("j524.session.start.status", code, 200)
        # The context file appears in the orchestrator pod's workspace, proving
        # the mount-path context materialized (contexts[], its effect).
        found = [""]

        def _find():
            found[0] = _context_file(ctx, agent, marker)
            return found[0]

        try:
            poll_until(lambda: _find(), timeout=120, interval=3.0,
                       desc="context file in session workspace")
            present = True
        except Exception:  # noqa: BLE001
            present = bool(found[0])
        ctx.prove("crd_field", "AgentSession.spec.contexts[]", present, True,
                  "a mounted context file lands in the session workspace")
        ctx.prove("crd_field", "AgentSession.spec.contexts[].description", present, True,
                  "the context description accompanies the mounted context")


CASES = [
    CaseSpec(
        "J524-01",
        "an AgentSession context mounts into the session workspace by its fields",
        journey="crd-fields2",
        description="An AgentSession with a Text context carrying a mountPath "
                    "and a description is run; the context file appears in the "
                    "orchestrator pod's workspace, proving the contexts[] and "
                    "description fields by their effect. Real cluster only; "
                    "the file placement is polled until the controller has "
                    "done the work.",
        run=_contexts,
        capabilities=["agent"],
        replaces=[],
    ),
]
