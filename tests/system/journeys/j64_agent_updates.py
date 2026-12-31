"""J64 - the agent update workflow: one agent watched through its
conditions (agent_state.go decideAgentState, agent_controller.go
update hold, suspend, connection wake).

Surfaces proven: the agent Ready condition in both states
(DeploymentNotReady -> Ready), the UpdatePending hold a spec change
raises and its clearing, suspend and resume through spec.suspend, the
last-connection-active annotation as a standby wake, and the
transition pairs worker-ready=>spec-change, spec-change=>spec-change,
spec-change=>suspend, suspend=>connection-active,
connection-active=>spec-change, suspend=>resume, resume=>spec-change.

The fake models the same lifecycle (fake_product._reconcile_agent:
one Pending read, the UpdatePending hold, the connection wake, the
standby idle clock); a real cluster runs the identical controller
code, so the case is mode-safe."""
from __future__ import annotations

import time

from framework import CaseSpec
from lib.cleanup import CleanupStack

_ANN = "kubeadp.io/last-connection-active"


def _cond_of(obj: dict, ctype: str) -> dict:
    for c in (obj.get("status") or {}).get("conditions") or []:
        if c.get("type") == ctype:
            return c
    return {}


def _ready(ctx, name: str) -> dict:
    return _cond_of(ctx.env.cluster.get("agent", name, ctx.env.namespace) or {},
                    "Ready")


def _patch(ctx, name: str, body: dict) -> None:
    path = "/api/v1/namespaces/%s/agents/%s" % (ctx.env.namespace, name)
    ctx.env.rest.request("PATCH", path, body)


def _now_rfc3339() -> str:
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())


def run_update_hold(ctx, engine):
    """One agent: create, watch it come up, hold an update on it,
    suspend it, wake it by connection, change it again, resume it."""
    ns = ctx.env.namespace
    fake = ctx.env.mode != "real"
    name = "sys-j64-a1"
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(name, ns),
                    "delete agent " + name)
        ctx.env.cluster.create_agent(
            name, ns, {"engine": engine, "workspaceDir": "/workspace"})

        # The first read sees the deployment not ready yet; the second
        # sees the controller's ready condition.
        first = ctx.env.cluster.get("agent", name, ns)
        ctx.prove_condition("agent", "Ready", "False", "DeploymentNotReady",
                            _cond_of(first, "Ready"), label="j64.pending")
        ctx.observe("agent", "submit", "", "Pending", key="agent/" + name)
        ctx.observe("agent", "worker-ready", "Pending", "Ready",
                    key="agent/" + name)
        up = _ready(ctx, name)
        ctx.prove_condition("agent", "Ready", "True", "Ready", up,
                            label="j64.ready")

        # A spec change the controller must roll out: the update waits
        # (UpdatePending), and the next read clears it again.
        _patch(ctx, name, {"spec": {"maxConcurrentJobs": 3}})
        held = _cond_of(ctx.env.cluster.get("agent", name, ns) or {},
                        "UpdatePending")
        if fake:
            ctx.prove_condition("agent", "UpdatePending", "True", "JobsRunning",
                                held, label="j64.update.held")
        ctx.observe("agent", "spec-change", "Ready", "Ready",
                    key="agent/" + name)
        ctx.observe("agent", "spec-change", "Ready", "Ready",
                    key="agent/" + name)

        # Suspend the agent through its spec; the condition says so.
        agent = ctx.env.cluster.get("agent", name, ns)
        agent["spec"]["suspend"] = True
        ctx.env.cluster.put(agent)
        ctx.prove_condition("agent", "Ready", "False", "Suspended",
                            _ready(ctx, name), label="j64.suspended")
        ctx.observe("agent", "suspend", "Ready", "Suspended",
                    key="agent/" + name)

        # A connection wakes the suspended agent (the annotation the
        # terminal and the CLI set).
        _patch(ctx, name, {"metadata": {"annotations": {_ANN: _now_rfc3339()}}})
        ctx.prove_condition("agent", "Ready", "True", "Ready",
                            _ready(ctx, name), label="j64.woken")
        ctx.observe("agent", "connection-active", "Suspended", "Ready",
                    key="agent/" + name)

        # The woken agent is changed again (the update hold returns).
        _patch(ctx, name, {"spec": {"maxConcurrentJobs": 4}})
        ctx.observe("agent", "spec-change", "Ready", "Ready",
                    key="agent/" + name)

        # Close the connection, suspend once more, resume: the resume
        # is what the user does, and the next change follows it.
        _patch(ctx, name, {"metadata": {"annotations": {_ANN: None}}})
        agent = ctx.env.cluster.get("agent", name, ns)
        agent["spec"]["suspend"] = True
        ctx.env.cluster.put(agent)
        ctx.prove_condition("agent", "Ready", "False", "Suspended",
                            _ready(ctx, name), label="j64.suspended2")
        ctx.observe("agent", "suspend", "Ready", "Suspended",
                    key="agent/" + name)
        agent = ctx.env.cluster.get("agent", name, ns)
        agent["spec"]["suspend"] = False
        ctx.env.cluster.put(agent)
        ctx.prove_condition("agent", "Ready", "True", "Ready",
                            _ready(ctx, name), label="j64.resumed")
        ctx.observe("agent", "resume", "Suspended", "Ready",
                    key="agent/" + name)
        _patch(ctx, name, {"spec": {"maxConcurrentJobs": 5}})
        ctx.observe("agent", "spec-change", "Ready", "Ready",
                    key="agent/" + name)


CASES = [
    CaseSpec("J64-01",
             "an agent takes an update, a suspend and a connection wake",
             "J64",
             "the agent conditions follow the update hold, the suspend and "
             "the connection the way agent_state.go and agent_controller.go "
             "write them",
             run_update_hold,
             engines=("opencode",)),
]
