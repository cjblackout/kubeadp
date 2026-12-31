"""Journey J430: Agent.spec.suspend scales the Agent's server Deployment.

A user pauses (suspend) an Agent and later resumes it. The operator reflects
that in the Deployment `<agent>-server`: .spec.replicas 0 while suspended and
1 again after resume (agent_controller.go reconcileDeployment sets
desired.Spec.Replicas=0 when agent.Spec.Suspend). Every check reads the
controller-written Deployment replicas, never what the case wrote.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _wait_replicas(ctx, agent, want, timeout_s=240.0):
    if getattr(ctx.env, "mode", "") == "stub":
        timeout_s = min(timeout_s, 1.0)
    last = [None]

    def _check():
        d = ctx.env.cluster.get("deployment", agent + "-server", ctx.env.namespace) or {}
        reps = ((d.get("spec") or {}).get("replicas"))
        last[0] = reps
        return d if reps == want else None

    try:
        poll_until(_check, timeout=timeout_s, interval=2.0, desc="deploy %s" % agent)
    except TimeoutError:
        return last[0]
    return last[0]


def run_suspend(ctx, engine):
    ns = ctx.env.namespace
    esuf = engine.lower().replace("-", "")
    agent = "j430-susp-%s" % esuf
    ctx.env.cluster.create_agent(agent, ns, {
        "engine": engine,
        "workspaceDir": "/ws",
        "suspend": True,
    })
    try:
        # Suspend: the server Deployment is scaled to 0 replicas.
        r0 = _wait_replicas(ctx, agent, 0)
        ctx.prove("crd_field", "Agent.spec.suspend", r0, 0,
                  "field.suspend.scaled_to_zero")

        # Resume (merge-patch via a read-modify-write put, suspend is mutable).
        ag = ctx.env.cluster.get("agent", agent, ns) or {}
        ag.setdefault("spec", {})["suspend"] = False
        ctx.env.cluster.put(ag)
        r1 = _wait_replicas(ctx, agent, 1)
        ctx.prove("crd_field", "Agent.spec.suspend", r1, 1,
                  "field.suspend.resumed_to_one")
    finally:
        ctx.env.cluster.delete_agent(agent, ns)


CASES = [
    CaseSpec(case_id="J430-A", title="suspend and resume the Agent",
             journey="J430",
             description="a user pauses and resumes an Agent; the controller "
                         "scales the <agent>-server Deployment to 0 replicas "
                         "while suspended and back to 1 on resume",
             run=run_suspend,
             replaces=["case_agent_suspend"]),
]
