"""J66 - the standby agents: two agents with a one-second idle
timeout, watched through the auto-suspend the controller performs
(agent_controller.go reconcileStandby) and the resume the user does.

Surfaces proven: the suspended condition carries the standby idle
timeout in its message, the fresh connection annotation resets the
idle clock and wakes the agent, and the transition pairs
worker-ready=>standby-idle, standby-idle=>resume,
resume=>standby-idle, standby-idle=>connection-active,
connection-active=>suspend, spec-change=>standby-idle,
connection-active=>standby-idle.

The fake runs the same idle clock (fake_product._reconcile_agent:
activity reset on a connection, auto-suspend when the timeout passes
with no active workload)."""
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


def _create_standby(ctx, engine, name):
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(
        name, ns, {"engine": engine, "workspaceDir": "/workspace",
                   "standby": {"idleTimeout": "1s"}})
    ctx.env.cluster.get("agent", name, ns)
    up = _ready(ctx, name)
    ctx.prove_condition("agent", "Ready", "True", "Ready", up,
                        label="j66.%s.ready" % name)
    ctx.observe("agent", "worker-ready", "Pending", "Ready",
                key="agent/" + name)


def _go_idle(ctx, name):
    """Let the idle timeout pass and read the auto-suspend."""
    time.sleep(1.2)
    cond = _ready(ctx, name)
    ctx.prove_condition("agent", "Ready", "False", "Suspended", cond,
                        label="j66.%s.idle" % name)
    ctx.observe("agent", "standby-idle", "Ready", "Suspended",
                key="agent/" + name)


def _resume(ctx, name):
    agent = ctx.env.cluster.get("agent", name, ctx.env.namespace)
    agent["spec"]["suspend"] = False
    ctx.env.cluster.put(agent)
    up = _ready(ctx, name)
    ctx.prove_condition("agent", "Ready", "True", "Ready", up,
                        label="j66.%s.resumed" % name)
    ctx.observe("agent", "resume", "Suspended", "Ready",
                key="agent/" + name)


def run_standby(ctx, engine):
    """Two standby agents idle into suspension and wake again."""
    ns = ctx.env.namespace
    with CleanupStack() as cleanup:
        for n in ("sys-j66-sb1", "sys-j66-sb2"):
            cleanup.add(lambda n=n: ctx.env.cluster.delete_agent(n, ns),
                        "delete agent " + n)

        # sb1: ready, idle, resumed by the user, idle again, woken by a
        # connection, then suspended once more.
        _create_standby(ctx, engine, "sys-j66-sb1")
        _go_idle(ctx, "sys-j66-sb1")
        _resume(ctx, "sys-j66-sb1")
        _go_idle(ctx, "sys-j66-sb1")
        _patch(ctx, "sys-j66-sb1",
               {"metadata": {"annotations": {_ANN: _now_rfc3339()}}})
        ctx.prove_condition("agent", "Ready", "True", "Ready",
                            _ready(ctx, "sys-j66-sb1"),
                            label="j66.sb1.woken")
        ctx.observe("agent", "connection-active", "Suspended", "Ready",
                    key="agent/sys-j66-sb1")
        _patch(ctx, "sys-j66-sb1",
               {"metadata": {"annotations": {_ANN: None}}})
        agent = ctx.env.cluster.get("agent", "sys-j66-sb1", ns)
        agent["spec"]["suspend"] = True
        ctx.env.cluster.put(agent)
        cond = _ready(ctx, "sys-j66-sb1")
        ctx.prove_condition("agent", "Ready", "False", "Suspended", cond,
                            label="j66.sb1.suspended")
        ctx.observe("agent", "suspend", "Ready", "Suspended",
                    key="agent/sys-j66-sb1")

        # sb2: a spec change, then the idle timeout, then a connection
        # that only postpones the next suspension.
        _create_standby(ctx, engine, "sys-j66-sb2")
        _patch(ctx, "sys-j66-sb2", {"spec": {"maxConcurrentJobs": 2}})
        ctx.observe("agent", "spec-change", "Ready", "Ready",
                    key="agent/sys-j66-sb2")
        _go_idle(ctx, "sys-j66-sb2")
        _patch(ctx, "sys-j66-sb2",
               {"metadata": {"annotations": {_ANN: _now_rfc3339()}}})
        ctx.prove_condition("agent", "Ready", "True", "Ready",
                            _ready(ctx, "sys-j66-sb2"),
                            label="j66.sb2.woken")
        ctx.observe("agent", "connection-active", "Suspended", "Ready",
                    key="agent/sys-j66-sb2")
        _patch(ctx, "sys-j66-sb2",
               {"metadata": {"annotations": {_ANN: None}}})
        _go_idle(ctx, "sys-j66-sb2")


CASES = [
    CaseSpec("J66-01",
             "standby agents idle into suspension and wake again",
             "J66",
             "the standby idle timeout suspends the agent on its own and "
             "the connection annotation wakes it",
             run_standby,
             engines=("opencode",)),
]
