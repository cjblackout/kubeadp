"""Journey J572: a healthy Agent reaches its positive condition states.

An Agent that comes up on the test cluster (project, worker daemon, server
deployment) converges, after the controllers reconcile, onto the condition
states that describe a working agent (worker_sync.go mirrors the worker's
/api/v1/info view; agent_controller.go drives the server deployment
conditions):
- ServerReady=True/DeploymentReady, ServerHealthy=True/DeploymentHealthy
  (agent_controller.go:535-1106)
- WorkerReachable=True/WorkerReachable (worker_sync.go:127-132)
- SandboxReady=True/ProbePassed (worker_sync.go:781-804, the sandbox probe
  reports no error)
- A2AReady=True/MeshReady (worker_sync.go:215-221, the daemon advertises
  a2a.mesh)
- MemoryReady=True/Ready (worker_sync.go:609-635, no failing save)
- StorageBounded=True/Bounded (worker_sync.go:542-551, volumes within request)

Each state is reached by the running product, polled through the Agent CR, and
proved with the exact "<Kind>:<Type>=<Status>/<Reason>" condition surface.

The self-proof stub does not run a controller, so this journey only runs on
the real test cluster.
"""
from __future__ import annotations

import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _offline_marker(ctx) -> None:
    ctx.assert_eq("agent-conditions.carryable", ctx.env.mode, "fake")


def _cond_of(agent: dict, ctype: str) -> dict:
    for c in (agent.get("status") or {}).get("conditions") or []:
        if (c.get("type") or "") == ctype:
            return c
    return {}


def _wait_condition(ctx, name, ctype, want, reason, timeout_s=150.0):
    """Poll the Agent CR until the named condition shows the wanted
    status+reason; return the condition or the last state seen."""
    last = [None]

    def _check():
        a = ctx.env.cluster.get("agent", name, ctx.env.namespace) or {}
        c = _cond_of(a, ctype)
        last[0] = c or None
        if c and (c.get("status") or "") == want and (c.get("reason") or "") == reason:
            return c
        return None

    try:
        return poll_until(_check, timeout=timeout_s, interval=3.0,
                          desc="agent %s condition %s=%s/%s" % (name, ctype, want, reason))
    except TimeoutError:
        return last[0]


def run_agent_conditions(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    ns = ctx.env.namespace
    name = "j572-ag-%s" % engine
    # create_agent makes the Agent (and its Project/Team) and starts the
    # deployment; the worker daemon and server come up on the test cluster.
    ctx.env.cluster.create_agent(name, ns,
                                 {"engine": engine, "workspaceDir": "/workspace"})
    try:
        # Server deployment conditions (agent_controller.go).
        ctx.prove_condition(
            "agent", "ServerReady", "True", "DeploymentReady",
            _wait_condition(ctx, name, "ServerReady", "True", "DeploymentReady"),
            label="j572.serverready")
        ctx.prove_condition(
            "agent", "ServerHealthy", "True", "DeploymentHealthy",
            _wait_condition(ctx, name, "ServerHealthy", "True", "DeploymentHealthy"),
            label="j572.serverhealthy")
        # Worker state mirrored from /api/v1/info (worker_sync.go).
        ctx.prove_condition(
            "agent", "WorkerReachable", "True", "WorkerReachable",
            _wait_condition(ctx, name, "WorkerReachable", "True", "WorkerReachable"),
            label="j572.workerreachable")
        ctx.prove_condition(
            "agent", "A2AReady", "True", "MeshReady",
            _wait_condition(ctx, name, "A2AReady", "True", "MeshReady"),
            label="j572.a2aready")
        ctx.prove_condition(
            "agent", "MemoryReady", "True", "Ready",
            _wait_condition(ctx, name, "MemoryReady", "True", "Ready"),
            label="j572.memoryready")
        ctx.prove_condition(
            "agent", "StorageBounded", "True", "Bounded",
            _wait_condition(ctx, name, "StorageBounded", "True", "Bounded"),
            label="j572.storagebounded")
        # The sandbox probe reports no error on the working agent.
        ctx.prove_condition(
            "agent", "SandboxReady", "True", "ProbePassed",
            _wait_condition(ctx, name, "SandboxReady", "True", "ProbePassed"),
            label="j572.sandboxready")
    finally:
        ctx.env.cluster.delete_agent(name, ns)


CASES: list[CaseSpec] = [
    CaseSpec(
        case_id="J572-01",
        title="a healthy Agent reaches its positive condition states",
        journey="J572",
        description=(
            "an Agent that comes up on the test cluster converges to the "
            "positive condition states of a working agent: ServerReady/"
            "DeploymentReady, ServerHealthy/DeploymentHealthy, "
            "WorkerReachable/WorkerReachable, A2AReady/MeshReady, "
            "MemoryReady/Ready, StorageBounded/Bounded and "
            "SandboxReady/ProbePassed, each polled and proved from the live "
            "Agent CR after the controllers reconcile"),
        run=run_agent_conditions,
    ),
]
